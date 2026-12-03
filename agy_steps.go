package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// agy's command permission (round 04, G2; spike: docs/iterations/
// iter-20261120-p3-lab/round-04/g2-spike.md). agy asks before it runs a
// command without any hook event: PreToolUse fires before the permission
// check for every command, asked or not, and a denial fires no hook at all.
// The one record that is true exactly while agy asks is its own conversation
// db, <data dir>/conversations/<conversationId>.db: table steps, row
// idx = the payload's stepIdx, status 9 (CortexStepStatus WAITING). A command
// that runs long is RUNNING (2), never WAITING.
//
// So the daemon watches each open agy tool step (from its PreToolUse until its
// PostToolUse, a newer PreInvocation, a final Stop or the session's end) and
// reads that one row, read only:
//
//   - status 9 -> approval, once per (conversation, step);
//   - leaving 9 -> the silent answer: "Allowed <tool>", or, for CANCELED,
//     a silent task_complete "Denied: <command>" (agy ended the turn);
//   - anything it cannot prove (no db, another schema, a status value it does
//     not know) -> no event, a trace reason. Never a guess.
//
// No time limit decides anything: a step that stays RUNNING for an hour is
// watched for an hour and is never "Needs you". The watch reads the row only
// when the db or its -wal changed (one stat of each, at most 4 times a
// second). Watches live in memory: a daemon restart drops them.

const (
	agyStatusWaiting = 9
	agyMaxWatches    = 16
	agyWatchEvery    = 250 * time.Millisecond
)

// agyStepPhase classifies a CortexStepStatus (agy 1.5.13, decoded from its
// proto descriptor): 0 UNSPECIFIED, 1 PENDING, 2 RUNNING, 3 DONE, 4 INVALID,
// 5 CLEARED, 6 CANCELED, 7 ERROR, 8 GENERATING, 9 WAITING, 11 QUEUED,
// 12 INTERRUPTED. "" is a value this Hook does not know.
func agyStepPhase(status int64) string {
	switch status {
	case agyStatusWaiting:
		return "waiting"
	case 0, 1, 2, 8, 11:
		return "open"
	case 3, 7:
		return "finished"
	case 6, 12:
		return "canceled"
	case 4, 5:
		return "gone"
	}
	return ""
}

// agyConversationRE: a conversation id that may name a file (agy's are UUIDs).
var agyConversationRE = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{0,127}$`)

// agyStepDBPath finds the conversation db from the payload's
// artifactDirectoryPath (<data dir>/brain/<conversationId>), or "" when the
// path is not agy's layout for this conversation.
func agyStepDBPath(artifacts, conversation string) string {
	if !agyConversationRE.MatchString(conversation) || !filepath.IsAbs(artifacts) {
		return ""
	}
	clean := filepath.Clean(artifacts)
	if filepath.Base(clean) != conversation || filepath.Base(filepath.Dir(clean)) != "brain" {
		return ""
	}
	return filepath.Join(filepath.Dir(filepath.Dir(clean)), "conversations", conversation+".db")
}

// agyFileOwned is fileOwnedByCurrentUser; a test replaces it.
var agyFileOwned = fileOwnedByCurrentUser

// agyStepDB is one conversation db, opened read only.
type agyStepDB struct{ db *sql.DB }

// openAgyStepDB opens path read only (SQLite mode=ro: it never writes the db
// or its -wal and never creates a file) and checks the schema: a steps table
// with idx and status columns. The answer's reason is "" or why it refused.
func openAgyStepDB(path string) (*agyStepDB, string) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, "no_db"
	}
	if !st.Mode().IsRegular() {
		return nil, "not_a_file"
	}
	// Only the user's own file (review of PR #16): a db someone else owns is
	// not agy's record of this user's session.
	if !agyFileOwned(path, st) {
		return nil, "not_owned"
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro"}
	if filepath.VolumeName(path) != "" {
		u.Path = "/" + u.Path
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, "open_failed"
	}
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, "SELECT name FROM pragma_table_info('steps')")
	if err != nil {
		db.Close()
		return nil, "open_failed"
	}
	cols := map[string]bool{}
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			cols[name] = true
		}
	}
	rows.Close()
	if !cols["idx"] || !cols["status"] {
		db.Close()
		return nil, "unknown_schema"
	}
	return &agyStepDB{db: db}, ""
}

func (d *agyStepDB) Close() { d.db.Close() }

// status reads one step's status; found is false while agy has not written
// the row yet.
func (d *agyStepDB) status(step int) (status int64, found bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err = d.db.QueryRowContext(ctx, "SELECT status FROM steps WHERE idx = ?", step).Scan(&status)
	if err == sql.ErrNoRows {
		return 0, false, nil
	}
	return status, err == nil, err
}

// agyStepWatcher holds the open watches. Its emit runs the derived event
// through the same decide/route/queue path as a hook's (process).
type agyStepWatcher struct {
	ctx   context.Context
	every time.Duration
	mu    sync.Mutex
	open  map[string]*agyWatch
}

type agyWatch struct {
	base agentEvent // the tool_start: session, route facts, tool and command
	step int
	path string
	end  chan string // why the watch ends (buffered: never blocks the sender)
}

func newAgyStepWatcher(ctx context.Context) *agyStepWatcher {
	return &agyStepWatcher{ctx: ctx, every: agyWatchEvery, open: map[string]*agyWatch{}}
}

func agyWatchKey(session string, step int) string { return session + "#" + fmt.Sprint(step) }

// follow sees every decided agy event: a tool_start opens a watch, and what
// closes a step ends its watches.
func (w *agyStepWatcher) follow(h agentEventsHandler, e agentEvent) {
	if w == nil || e.Agent != "agy" {
		return
	}
	switch e.Kind {
	case "tool_start":
		w.start(h, e)
	case "tool_end":
		if e.Step != nil {
			w.stop(e.Session, e.Step, "post_tool_use")
		}
	case "invocation":
		// A newer model call: every step before it is past its permission.
		w.stop(e.Session, nil, "invocation")
	case "stop", "failure", "session_end", "denied":
		w.stop(e.Session, nil, e.Kind)
	}
}

func (w *agyStepWatcher) start(h agentEventsHandler, e agentEvent) {
	if e.Step == nil || e.Source == nil {
		return
	}
	at := h.now()
	path := agyStepDBPath(e.Artifacts, e.Source.Thread)
	if path == "" {
		w.trace(h, e.Session, at, "skip", "watch.agy_db_unknown", map[string]any{"step": *e.Step, "why": "not_agy_layout"})
		return
	}
	key := agyWatchKey(e.Session, *e.Step)
	w.mu.Lock()
	if _, dup := w.open[key]; dup {
		w.mu.Unlock()
		return
	}
	if len(w.open) >= agyMaxWatches {
		w.mu.Unlock()
		w.trace(h, e.Session, at, "skip", "watch.limit", map[string]any{"step": *e.Step, "open": agyMaxWatches})
		return
	}
	wt := &agyWatch{base: e, step: *e.Step, path: path, end: make(chan string, 1)}
	w.open[key] = wt
	w.mu.Unlock()
	go w.run(h, key, wt)
}

// stop ends the session's watch for step (every one of the session's when
// step is nil).
func (w *agyStepWatcher) stop(session string, step *int, why string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, wt := range w.open {
		if wt.base.Session == session && (step == nil || wt.step == *step) {
			select {
			case wt.end <- why:
			default:
			}
		}
	}
}

func (w *agyStepWatcher) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.open)
}

func (w *agyStepWatcher) run(h agentEventsHandler, key string, wt *agyWatch) {
	defer func() {
		w.mu.Lock()
		delete(w.open, key)
		w.mu.Unlock()
	}()
	db, why := openAgyStepDB(wt.path)
	if why != "" {
		w.trace(h, wt.base.Session, h.now(), "skip", "watch.agy_db_unknown", map[string]any{"step": wt.step, "why": why})
		return
	}
	defer db.Close()
	asked := false
	// look reads the row on every tick (one indexed SELECT while a step is
	// open), emits what changed, and answers whether the watch is over. It does
	// not gate on the files' size and mtime: a stamp taken while agy's commit
	// was still in flight matched the committed files, so the change was never
	// read (a denial missed, the watch open forever).
	look := func() bool {
		status, found, err := db.status(wt.step)
		if err != nil {
			w.trace(h, wt.base.Session, h.now(), "skip", "watch.agy_db_unknown", map[string]any{"step": wt.step, "why": "read_failed"})
			return true
		}
		if !found {
			return false
		}
		switch agyStepPhase(status) {
		case "waiting":
			if !asked {
				asked = true
				w.emit(h, wt, "approval", status)
			}
			return false
		case "open":
			if asked {
				// Approved: the command runs (or is queued).
				w.emit(h, wt, "resume", status)
				return true
			}
			return false
		case "finished":
			if asked {
				w.emit(h, wt, "resume", status)
			}
			return true
		case "canceled":
			if asked {
				w.emit(h, wt, "denied", status)
			}
			return true
		case "gone":
			return true
		}
		w.trace(h, wt.base.Session, h.now(), "skip", "watch.agy_status_unknown", map[string]any{"step": wt.step, "status": status})
		return true
	}
	tick := time.NewTicker(w.every)
	defer tick.Stop()
	for {
		if look() {
			return
		}
		select {
		case <-w.ctx.Done():
			return
		case why := <-wt.end:
			// One last look: the answer may be written just before the step
			// closes. A PostToolUse proves the tool ran: an ask still open in
			// the last look was allowed.
			if !look() && asked && why == "post_tool_use" {
				w.emit(h, wt, "resume", agyStatusWaiting)
			}
			return
		case <-tick.C:
		}
	}
}

// emit runs the event the step's status proves through process, traced like a
// hook's input (data.from = "agy_step", with the status read).
func (w *agyStepWatcher) emit(h agentEventsHandler, wt *agyWatch, kind string, status int64) {
	b := wt.base
	step := wt.step
	e := agentEvent{Source: b.Source, Agent: "agy", Kind: kind, Session: b.Session, Mux: b.Mux, Project: b.Project, Step: &step}
	tool := b.Title
	if tool == "" {
		tool = "a tool"
	}
	switch kind {
	case "approval":
		e.Title, e.Body = excerpt("Allow "+tool+"?", 80, false), b.Body
	case "resume":
		e.Title = excerpt("Allowed "+tool, 80, false)
	case "denied":
		what := b.Body
		if what == "" {
			what = tool
		}
		e.Title = excerpt("Denied: "+what, 80, false)
	}
	at := h.now()
	tr := &eventTrace{store: h.q.trace, session: e.Session}
	raw, _ := json.Marshal(e)
	tr.add(at, "input", "ok", "", map[string]any{"event": traceData(e), "from": "agy_step", "status": status})
	if !e.valid() {
		tr.add(at, "input", "fail", "input.invalid_event", nil)
		tr.flush("", raw, at)
		return
	}
	h.wakeInventory()
	ctx, cancel := context.WithTimeout(w.ctx, 5*time.Second)
	defer cancel()
	h.process(ctx, tr, e, at)
	tr.flush(tr.event, raw, at)
}

// trace records what a watch could not prove (step "watch").
func (w *agyStepWatcher) trace(h agentEventsHandler, session string, at time.Time, outcome, reason string, data map[string]any) {
	if h.q == nil {
		return
	}
	tr := &eventTrace{store: h.q.trace, session: session}
	tr.add(at, "watch", outcome, reason, data)
	raw, _ := json.Marshal(data)
	tr.flush("", append([]byte(reason), raw...), at)
}

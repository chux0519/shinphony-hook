package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"net.potafree/shinphony/hook/internal/notifier"
)

// agyStepsWorld is one agy conversation: a WAL db with agy's steps columns,
// held open by a writer the way agy holds it, and a handler whose watcher
// reads it.
type agyStepsWorld struct {
	t       *testing.T
	data    string // agy's data dir
	conv    string
	db      string
	writer  *sql.DB
	h       agentEventsHandler
	trace   *traceStore
	session string
	cancel  context.CancelFunc
}

const agyTestConversation = "8cf0cc4f-9f8a-47c1-9bb8-dc905b6304a1"

func newAgyStepsWorld(t *testing.T, schema string) *agyStepsWorld {
	t.Helper()
	dir := privateTemp(t)
	w := &agyStepsWorld{t: t, data: filepath.Join(dir, "antigravity-cli"), conv: agyTestConversation}
	w.db = filepath.Join(w.data, "conversations", w.conv+".db")
	for _, d := range []string{filepath.Join(w.data, "conversations"), filepath.Join(w.data, "brain", w.conv), filepath.Join(dir, "state")} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if w.writer, err = sql.Open("sqlite", w.db); err != nil {
		t.Fatal(err)
	}
	w.writer.SetMaxOpenConns(1)
	if schema == "" {
		// agy 1.5.13's steps table (the columns before the blobs).
		schema = "CREATE TABLE steps (idx integer, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, has_subtrajectory numeric NOT NULL DEFAULT false, metadata blob, permissions blob, step_payload blob, PRIMARY KEY (idx))"
	}
	for _, q := range []string{"PRAGMA journal_mode=WAL", schema} {
		if _, err := w.writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	q, err := openQueue(filepath.Join(dir, "state", "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	w.trace = newMemoryTrace()
	q.trace = w.trace
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	watcher := newAgyStepWatcher(ctx)
	watcher.every = 10 * time.Millisecond
	w.h = agentEventsHandler{dir: filepath.Join(dir, "state"), q: q, turns: newTracker(), profiles: func() ([]string, error) { return []string{"phone"}, nil },
		now: time.Now, wake: func() {}, wakeInventory: func() {}, steps: watcher}
	w.session = sessionKey("agy", w.conv)
	t.Cleanup(func() {
		cancel()
		w.writer.Close()
		q.db.Close()
	})
	return w
}

func (w *agyStepsWorld) set(step int, status int64) {
	w.t.Helper()
	if _, err := w.writer.Exec("INSERT INTO steps (idx, step_type, status) VALUES (?, 132, ?) ON CONFLICT(idx) DO UPDATE SET status = excluded.status", step, status); err != nil {
		w.t.Fatal(err)
	}
}

// post sends an agy event as the hook would.
func (w *agyStepsWorld) post(kind string, step int, mutate ...func(*agentEvent)) {
	w.t.Helper()
	e := agentEvent{Agent: "agy", Kind: kind, Session: w.session, Project: "repo",
		Source: &hookSource{Agent: "agy", Thread: w.conv, ParentPID: os.Getpid()}}
	if step >= 0 {
		e.Step = &step
	}
	if kind == "tool_start" {
		e.Title, e.Body, e.Artifacts = "run_command", "touch approved.txt", filepath.Join(w.data, "brain", w.conv)
	}
	for _, m := range mutate {
		m(&e)
	}
	tr := &eventTrace{store: w.trace, session: e.Session}
	if !e.valid() {
		w.t.Fatalf("invalid event %+v", e)
	}
	if code, body := w.h.process(context.Background(), tr, e, time.Now()); code != 200 {
		w.t.Fatalf("%s: %d %v", kind, code, body)
	}
	tr.flush(tr.event, []byte(kind), time.Now())
}

// pushes are the queued events: category, visibility and title.
func (w *agyStepsWorld) pushes() []string {
	w.t.Helper()
	rows, err := w.h.q.db.Query("SELECT payload FROM outbox ORDER BY rowid")
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		rows.Scan(&raw)
		var d eventDetails
		json.Unmarshal([]byte(raw), &d)
		out = append(out, d.Category+"/"+d.Visibility+"/"+d.Title)
	}
	return out
}

func (w *agyStepsWorld) reasons(step string) []string {
	var out []string
	for _, r := range w.trace.records() {
		if r.Step == step && r.Reason != "" {
			out = append(out, r.Reason)
		}
	}
	return out
}

// settle waits until the watcher has looked a few times since now.
func (w *agyStepsWorld) settle() { time.Sleep(120 * time.Millisecond) }

func (w *agyStepsWorld) waitWatches(n int) {
	w.t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if w.h.steps.count() == n {
			return
		}
	}
	w.t.Fatalf("open watches: %d, want %d", w.h.steps.count(), n)
}

func wantPushes(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Fatalf("pushes:\n got %q\nwant %q", got, want)
	}
}

// The spike's approve run: the command step is WAITING (9) while agy asks,
// then DONE (3). One approval (a banner), then the silent answer.
func TestAgyStepWaitingIsAnApproval(t *testing.T) {
	w := newAgyStepsWorld(t, "")
	w.post("invocation", -1, func(e *agentEvent) { one := 1; e.Invocation = &one })
	w.post("tool_start", 4)
	w.set(4, 9)
	w.settle()
	w.set(4, 9) // agy writes the row again: still the same ask
	w.settle()
	wantPushes(t, w.pushes(), "task_started/silent/", "approval_required/banner/Allow run_command?")
	w.set(4, 3)
	w.waitWatches(0)
	wantPushes(t, w.pushes(), "task_started/silent/", "approval_required/banner/Allow run_command?", "task_started/silent/Allowed run_command")
	// The PostToolUse that follows closes nothing more.
	w.post("tool_end", 4)
	if n := len(w.pushes()); n != 3 {
		t.Fatalf("pushes after PostToolUse: %d", n)
	}
}

// Approved, and the command then runs long: RUNNING (2) after WAITING is the
// answer.
func TestAgyStepRunningAfterWaitingIsTheAnswer(t *testing.T) {
	w := newAgyStepsWorld(t, "")
	w.post("tool_start", 2)
	w.set(2, 9)
	w.settle()
	w.set(2, 2)
	w.waitWatches(0)
	wantPushes(t, w.pushes(), "approval_required/banner/Allow run_command?", "task_started/silent/Allowed run_command")
}

// The rule the plan sets: a command that runs long is never "Needs you". Its
// step is RUNNING for as long as it runs; no time limit turns it into an ask.
func TestAgyStepLongRunningIsNeverAnAsk(t *testing.T) {
	w := newAgyStepsWorld(t, "")
	w.post("tool_start", 2)
	w.set(2, 2)
	for n := 0; n < 10; n++ {
		w.set(2, 2) // agy keeps writing (output, progress)
		w.settle()
	}
	if w.h.steps.count() != 1 {
		t.Fatal("the long step's watch ended on its own")
	}
	w.set(2, 3)
	w.waitWatches(0)
	w.post("tool_end", 2)
	wantPushes(t, w.pushes())
}

// The spike's deny run: WAITING then CANCELED (6), and agy sends no hook. The
// ruling (round 04): the turn is done, silently, titled with the command.
func TestAgyStepCanceledIsADenial(t *testing.T) {
	w := newAgyStepsWorld(t, "")
	w.post("invocation", -1, func(e *agentEvent) { one := 1; e.Invocation = &one })
	w.post("tool_start", 4)
	w.set(4, 9)
	w.settle()
	w.set(4, 6)
	w.waitWatches(0)
	wantPushes(t, w.pushes(), "task_started/silent/", "approval_required/banner/Allow run_command?", "task_complete/silent/Denied: touch approved.txt")
	if s := w.h.turns.inventoryStates(time.Now()); len(s) != 1 || s[0].State != "done" {
		t.Fatalf("inventory after a denial: %+v", s)
	}
	// A late Stop of the same turn does not complete it again.
	w.post("stop", -1, func(e *agentEvent) { one := 1; e.Execution = &one })
	if n := len(w.pushes()); n != 3 {
		t.Fatalf("pushes after the late Stop: %v", w.pushes())
	}
}

// A step that is canceled without having asked (the user stopped a running
// command) is no denial of a permission: nothing is sent.
func TestAgyStepCanceledWithoutAskIsNothing(t *testing.T) {
	w := newAgyStepsWorld(t, "")
	w.post("tool_start", 2)
	w.set(2, 2)
	w.settle()
	w.set(2, 6)
	w.waitWatches(0)
	wantPushes(t, w.pushes())
}

// The PostToolUse proves the tool ran: an ask the watch saw, whose answer
// the db does not show yet, ends as allowed.
func TestAgyStepPostToolUseEndsAnOpenAsk(t *testing.T) {
	w := newAgyStepsWorld(t, "")
	w.post("tool_start", 4)
	w.set(4, 9)
	w.settle()
	w.post("tool_end", 4)
	w.waitWatches(0)
	wantPushes(t, w.pushes(), "approval_required/banner/Allow run_command?", "task_started/silent/Allowed run_command")
}

// Fail closed: another schema, a status value this Hook does not know, no
// db, a path that is not agy's layout. Never an event, always a reason.
func TestAgyStepUnknownIsNoEvent(t *testing.T) {
	t.Run("schema", func(t *testing.T) {
		w := newAgyStepsWorld(t, "CREATE TABLE steps (id integer, state integer)")
		w.post("tool_start", 4)
		w.waitWatches(0)
		wantPushes(t, w.pushes())
		if r := w.reasons("watch"); len(r) != 1 || r[0] != "watch.agy_db_unknown" {
			t.Fatalf("reasons %v", r)
		}
	})
	t.Run("status", func(t *testing.T) {
		w := newAgyStepsWorld(t, "")
		w.post("tool_start", 4)
		w.set(4, 9)
		w.settle()
		w.set(4, 42)
		w.waitWatches(0)
		wantPushes(t, w.pushes(), "approval_required/banner/Allow run_command?")
		if r := w.reasons("watch"); len(r) != 1 || r[0] != "watch.agy_status_unknown" {
			t.Fatalf("reasons %v", r)
		}
	})
	t.Run("no db", func(t *testing.T) {
		w := newAgyStepsWorld(t, "")
		w.post("tool_start", 4, func(e *agentEvent) {
			e.Source.Thread, e.Session = "0000aaaa-9f8a-47c1-9bb8-dc905b6304a1", sessionKey("agy", "0000aaaa-9f8a-47c1-9bb8-dc905b6304a1")
			e.Artifacts = filepath.Join(w.data, "brain", e.Source.Thread)
		})
		w.waitWatches(0)
		wantPushes(t, w.pushes())
		if r := w.reasons("watch"); len(r) != 1 || r[0] != "watch.agy_db_unknown" {
			t.Fatalf("reasons %v", r)
		}
	})
	t.Run("not agy's layout", func(t *testing.T) {
		w := newAgyStepsWorld(t, "")
		w.post("tool_start", 4, func(e *agentEvent) { e.Artifacts = filepath.Join(w.data, "elsewhere", w.conv) })
		wantPushes(t, w.pushes())
		if r := w.reasons("watch"); len(r) != 1 || r[0] != "watch.agy_db_unknown" || w.h.steps.count() != 0 {
			t.Fatalf("reasons %v", r)
		}
	})
}

// The ask tools already map through their own PreToolUse: their step is not
// watched, so one ask is one push.
func TestAgyAskToolsAreNotWatched(t *testing.T) {
	for _, tool := range []string{"ask_question", "ask_permission"} {
		step := 3
		e, ok := agentEventFromAgy(agyHookFor(tool, &step), func(string) string { return "" })
		if !ok || e.Kind == "tool_start" {
			t.Fatalf("%s: %+v", tool, e)
		}
	}
	step := 3
	if e, ok := agentEventFromAgy(agyHookFor("run_command", &step), func(string) string { return "" }); !ok || e.Kind != "tool_start" || e.Body != "touch approved.txt" || e.Artifacts == "" {
		t.Fatalf("run_command: %+v", e)
	}
}

// Watches end with what closes a step (a newer model call, a final Stop) and
// are capped.
func TestAgyStepWatchesEndAndAreCapped(t *testing.T) {
	w := newAgyStepsWorld(t, "")
	for n := 0; n < agyMaxWatches+2; n++ {
		w.post("tool_start", 10+n)
	}
	w.waitWatches(agyMaxWatches)
	if r := w.reasons("watch"); len(r) != 2 || r[0] != "watch.limit" {
		t.Fatalf("reasons %v", r)
	}
	w.post("invocation", -1, func(e *agentEvent) { one := 1; e.Invocation = &one })
	w.waitWatches(0)
	w.post("tool_start", 40)
	w.waitWatches(1)
	w.post("stop", -1, func(e *agentEvent) { one := 1; e.Execution = &one })
	w.waitWatches(0)
	wantPushes(t, w.pushes(), "task_started/silent/", "task_complete/silent/")
}

// Condition (1): the watch only reads. agy's db and -wal keep their bytes
// while it opens, checks and reads them (a writer holds them open, as agy).
func TestAgyStepReaderWritesNothing(t *testing.T) {
	w := newAgyStepsWorld(t, "")
	for n := 0; n < 5; n++ {
		w.set(n, 3)
	}
	sums := func() map[string]string {
		out := map[string]string{}
		for _, suf := range []string{"", "-wal", "-shm"} {
			b, err := os.ReadFile(w.db + suf)
			if err != nil {
				out[suf] = "missing"
				continue
			}
			out[suf] = fmt.Sprintf("%x", sha256.Sum256(b))
		}
		return out
	}
	files := func() []string {
		entries, _ := os.ReadDir(filepath.Dir(w.db))
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	before, names := sums(), files()
	d, why := openAgyStepDB(w.db)
	if why != "" {
		t.Fatal(why)
	}
	for n := 0; n < 5; n++ {
		if st, found, err := d.status(n); err != nil || !found || st != 3 {
			t.Fatalf("step %d: %d %v %v", n, st, found, err)
		}
	}
	d.Close()
	after := sums()
	for _, suf := range []string{"", "-wal"} {
		if before[suf] != after[suf] {
			t.Errorf("the reader changed the db%s", suf)
		}
	}
	if before["-shm"] != after["-shm"] {
		t.Logf("the -shm (SQLite's shared-memory index, not data) changed: readers take their read marks there")
	}
	if got := files(); strings.Join(got, ",") != strings.Join(names, ",") {
		t.Errorf("files: %v, then %v", names, got)
	}
	// The writer can still write: the reader left no lock behind.
	w.set(9, 3)
}

func TestAgyStepDBPath(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"/d/antigravity-cli/brain/" + agyTestConversation, agyTestConversation}:       "/d/antigravity-cli/conversations/" + agyTestConversation + ".db",
		{"/d/antigravity-cli/brain/" + agyTestConversation + "/", agyTestConversation}: "/d/antigravity-cli/conversations/" + agyTestConversation + ".db",
		{"/d/antigravity-cli/brain/other", agyTestConversation}:                        "",
		{"/d/antigravity-cli/x/" + agyTestConversation, agyTestConversation}:           "",
		{"relative/brain/" + agyTestConversation, agyTestConversation}:                 "",
		{"/d/brain/..", ".."}:   "",
		{"/d/brain/a b", "a b"}: "",
	} {
		if got := agyStepDBPath(in[0], in[1]); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func agyHookFor(tool string, step *int) notifier.AgyHook {
	raw, _ := json.Marshal(map[string]any{"conversationId": agyTestConversation, "stepIdx": *step,
		"artifactDirectoryPath": "/d/antigravity-cli/brain/" + agyTestConversation,
		"toolCall":              map[string]any{"name": tool, "args": map[string]any{"CommandLine": "touch approved.txt"}}})
	h, _ := notifier.ParseAgyHook("PreToolUse", bytes.TrimSpace(raw))
	return h
}

// Review of PR #16: the db must be the current user's own file, else no
// event (watch.agy_db_unknown, why not_owned).
func TestAgyStepDBOwnedByAnotherUserIsNoEvent(t *testing.T) {
	if !agyFileOwned(os.Args[0], mustLstat(t, os.Args[0])) {
		t.Skip("the test binary is not the user's own file")
	}
	w := newAgyStepsWorld(t, "")
	w.set(4, 9)
	saved := agyFileOwned
	agyFileOwned = func(string, os.FileInfo) bool { return false }
	defer func() { agyFileOwned = saved }()
	w.post("tool_start", 4)
	w.waitWatches(0)
	wantPushes(t, w.pushes())
	var why []any
	for _, r := range w.trace.records() {
		if r.Step == "watch" {
			why = append(why, r.Reason, r.Data["why"])
		}
	}
	if fmt.Sprint(why) != "[watch.agy_db_unknown not_owned]" {
		t.Fatalf("watch records %v", why)
	}
}

func mustLstat(t *testing.T, p string) os.FileInfo {
	t.Helper()
	st, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

//go:build !windows

package main

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// agy's step statuses in the lab (round 04, G2). agy asks for a command's
// permission without a hook event; the Hook reads the step's status in agy's
// conversation db (agy_steps.go). A recording therefore needs that db's
// timeline as well as the payloads: during a real agy run the lab reads its
// own copy of each conversation db agy wrote since the run began (it never
// opens agy's files with SQLite), every 250 ms, and keeps each change of a
// step's (type, status). A replay writes the same timeline into a db of the
// same schema at the same place in its sandbox, between the payloads.

// labAgyStep is one change of one step.
type labAgyStep struct {
	At           time.Time `json:"-"`
	OffsetMS     int64     `json:"offsetMs"`
	Conversation string    `json:"conversation"`
	Step         int       `json:"step"`
	Type         int64     `json:"type"`
	Status       int64     `json:"status"`
}

// labAgyConversations is where agy keeps its conversation dbs under a HOME.
func labAgyConversations(home string) string {
	return filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
}

// labAgySteps polls agy's conversation dbs; stop returns the timeline.
type labAgySteps struct {
	home, tmp string
	since     time.Time
	mu        sync.Mutex
	steps     []labAgyStep
	last      map[string][2]int64
	done      chan struct{}
	stopped   chan struct{}
}

func startLabAgySteps(home, tmp string) *labAgySteps {
	s := &labAgySteps{home: home, tmp: tmp, since: time.Now().Add(-time.Second), last: map[string][2]int64{}, done: make(chan struct{}), stopped: make(chan struct{})}
	os.MkdirAll(tmp, 0700)
	go func() {
		defer close(s.stopped)
		for {
			s.poll()
			select {
			case <-s.done:
				s.poll()
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
	}()
	return s
}

func (s *labAgySteps) stop() []labAgyStep {
	close(s.done)
	<-s.stopped
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]labAgyStep(nil), s.steps...)
}

func (s *labAgySteps) poll() {
	dir := labAgyConversations(s.home)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		name := e.Name()
		conv, ok := strings.CutSuffix(name, ".db")
		if !ok || !agyConversationRE.MatchString(conv) {
			continue
		}
		newest := time.Time{}
		for _, suf := range []string{"", "-wal"} {
			if st, err := os.Stat(filepath.Join(dir, name+suf)); err == nil && st.ModTime().After(newest) {
				newest = st.ModTime()
			}
		}
		if newest.Before(s.since) {
			continue
		}
		at := time.Now()
		rows, err := labAgyReadCopy(filepath.Join(dir, name), filepath.Join(s.tmp, name))
		if err != nil {
			continue
		}
		s.mu.Lock()
		for _, r := range rows {
			key := conv + "#" + fmt.Sprint(r.Step)
			if v, seen := s.last[key]; seen && v == [2]int64{r.Type, r.Status} {
				continue
			}
			s.last[key] = [2]int64{r.Type, r.Status}
			r.At, r.Conversation = at, conv
			s.steps = append(s.steps, r)
		}
		s.mu.Unlock()
	}
}

// labAgyReadCopy copies db, -wal and -shm to copy and reads its steps.
func labAgyReadCopy(db, copy string) ([]labAgyStep, error) {
	for _, suf := range []string{"", "-wal", "-shm"} {
		os.Remove(copy + suf)
		in, err := os.Open(db + suf)
		if err != nil {
			if suf == "" {
				return nil, err
			}
			continue
		}
		out, err := os.OpenFile(copy+suf, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
		if err == nil {
			_, err = io.Copy(out, in)
			out.Close()
		}
		in.Close()
		if err != nil {
			return nil, err
		}
	}
	d, err := sql.Open("sqlite", copy)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	rows, err := d.Query("SELECT idx, step_type, status FROM steps ORDER BY idx")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []labAgyStep
	for rows.Next() {
		var r labAgyStep
		if rows.Scan(&r.Step, &r.Type, &r.Status) == nil {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// labAgyReplayDB writes one recorded change into the replay's conversation
// db, made with the columns the Hook reads (as agy's: a WAL db).
func labAgyReplayDB(home string, s labAgyStep) error {
	if !agyConversationRE.MatchString(s.Conversation) {
		return fmt.Errorf("conversation %q", s.Conversation)
	}
	dir := labAgyConversations(home)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	d, err := sql.Open("sqlite", filepath.Join(dir, s.Conversation+".db"))
	if err != nil {
		return err
	}
	defer d.Close()
	for _, q := range []string{"PRAGMA journal_mode=WAL",
		"CREATE TABLE IF NOT EXISTS steps (idx integer, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, PRIMARY KEY (idx))"} {
		if _, err = d.Exec(q); err != nil {
			return err
		}
	}
	_, err = d.Exec("INSERT INTO steps (idx, step_type, status) VALUES (?, ?, ?) ON CONFLICT(idx) DO UPDATE SET step_type = excluded.step_type, status = excluded.status", s.Step, s.Type, s.Status)
	return err
}

// labAgyTimeline orders a recording's payloads and step changes by offset
// (a payload first when both have the same offset).
type labReplayItem struct {
	offset  int64
	payload int // index into the payloads, or -1
	step    *labAgyStep
}

func labReplayItems(payloads []labRecPayload, steps []labAgyStep) []labReplayItem {
	var items []labReplayItem
	for n, p := range payloads {
		items = append(items, labReplayItem{offset: p.OffsetMS, payload: n})
	}
	for n := range steps {
		items = append(items, labReplayItem{offset: steps[n].OffsetMS, payload: -1, step: &steps[n]})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].offset != items[j].offset {
			return items[i].offset < items[j].offset
		}
		return items[i].payload >= 0 && items[j].payload < 0
	})
	return items
}

// labAgyPinned is the agy release whose step statuses the Hook reads were
// verified (round 04 spike): steps.status 9 is WAITING while it asks. On
// another release the Hook still tries (its schema check fails closed); the
// lab row says to verify the pin again.
const labAgyPinned = "1.5.13"

// labAgyRows are agy's own rows (round 04, G2).
func labAgyRows(run *labRun, phone labPhone, row func(string, []string, string)) {
	asks := false
	for _, c := range run.Scenario.Need {
		asks = asks || c == "question" || c == "approval_required"
	}
	if asks {
		// The ask tools map through their own PreToolUse and their steps are
		// not watched: one ask is one banner.
		banners := 0
		for _, id := range phone.Order {
			p := phone.Pushes[id]
			if c := pushString(p, "category"); (c == "question" || c == "approval_required") && p["silent"] != true {
				banners++
			}
		}
		var problems []string
		if banners != 1 {
			problems = append(problems, fmt.Sprintf("%d Needs you banners for one ask", banners))
		}
		row("one ask, one Needs you banner", problems, "")
	}
	if run.Scenario.Denied["agy"] {
		var problems []string
		found := false
		for _, id := range phone.Order {
			p := phone.Pushes[id]
			d, _ := p["details"].(map[string]any)
			title, _ := d["title"].(string)
			if pushString(p, "category") == "task_complete" && strings.HasPrefix(title, "Denied: ") {
				found = true
				if p["silent"] != true {
					problems = append(problems, "the denial's task_complete is a banner")
				}
			}
		}
		if !found {
			problems = append(problems, "no task_complete \"Denied: …\" after the denial (agy sends no hook: only its step status shows it)")
		}
		row("the denial ends Needs you: a silent task_complete \"Denied: …\"", problems, "")
	}
	for _, c := range run.Scenario.Need {
		if c != "approval_required" {
			continue
		}
		var problems []string
		waiting := false
		for _, s := range run.AgySteps {
			waiting = waiting || s.Status == agyStatusWaiting
		}
		if !waiting {
			problems = append(problems, "no step of agy's db was WAITING (9) while it asked")
		}
		if run.AgentVersion != "" && run.AgentVersion != labAgyPinned {
			problems = append(problems, fmt.Sprintf("agy %s is not the pinned %s: verify the step statuses (lab agy spike-agy-permission), then move the pin", run.AgentVersion, labAgyPinned))
		}
		name := "agy " + labAgyPinned + " (pinned): the asked step is WAITING (9)"
		if run.AgentVersion != "" {
			name += ", running " + run.AgentVersion
		}
		row(name, problems, "")
	}
}

// labAgyVersion is `agy --version` ("" when it cannot be read).
func labAgyVersion() string {
	out, err := exec.Command("agy", "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// labAgyReaderCheck is condition (1) of round 04: the Hook's read-only reader
// leaves agy's db and -wal byte-identical. After agy exited, for each
// conversation db of the run: hash, open/check/read every step as the Hook
// does, hash again.
func labAgyReaderCheck(home string, since time.Time) labCheck {
	c := labCheck{Name: "the Hook's reader leaves agy's db and -wal byte-identical", Result: "PASS"}
	dir := labAgyConversations(home)
	entries, _ := os.ReadDir(dir)
	n := 0
	sum := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			return "missing"
		}
		return fmt.Sprintf("%x", sha256.Sum256(b))
	}
	for _, e := range entries {
		conv, ok := strings.CutSuffix(e.Name(), ".db")
		if !ok || !agyConversationRE.MatchString(conv) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if st, err := os.Stat(path + "-wal"); err != nil || st.ModTime().Before(since) {
			if st2, err2 := os.Stat(path); err2 != nil || st2.ModTime().Before(since) {
				continue
			}
		}
		n++
		// agy may still be finishing its shutdown (it checkpoints its WAL
		// after the terminal ended): the read is judged only between two
		// equal hashes a second apart, and tried again while agy writes.
		changed := true
		for try := 0; try < 8 && changed; try++ {
			before := sum(path) + sum(path+"-wal")
			time.Sleep(time.Second)
			if sum(path)+sum(path+"-wal") != before {
				continue
			}
			d, why := openAgyStepDB(path)
			if why != "" {
				c.Result, c.Detail = "FAIL", conv[:8]+": the reader refused agy's db: "+why
				return c
			}
			for step := 0; step < 64; step++ {
				d.status(step)
			}
			d.Close()
			changed = sum(path)+sum(path+"-wal") != before
		}
		if changed {
			c.Result, c.Detail = "FAIL", conv[:8]+": the db or -wal changed across the Hook's read (8 tries, each after a quiet second)"
			return c
		}
	}
	if n == 0 {
		c.Result, c.Detail = "SKIP", "no conversation db of this run"
	} else {
		c.Detail = fmt.Sprintf("%d db(s); the -shm is SQLite's shared index, where readers take read marks", n)
	}
	return c
}

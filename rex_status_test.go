package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const testRexBuildBlock = "block:01a21768-b16c-78d1-a48c-82fbd15db25d"

func rexStatusLine(block, state, kind, msg string, at time.Time) []byte {
	return rexAppStatusLine(block, "cargo", "cargo", state, kind, msg, at)
}

func rexAppStatusLine(block, app, effective, state, kind, msg string, at time.Time) []byte {
	record := map[string]any{"state": state, "app": app, "effective_app": effective, "updated_at": at.Format(time.RFC3339Nano), "owner": map[string]any{"pid": 37710, "name": "bash"}}
	if kind != "" {
		record["kind"] = kind
	}
	if msg != "" {
		record["msg"] = msg
	}
	line, _ := json.Marshal(map[string]any{"type": "session_event", "payload": map[string]any{"session_id": testRexSession, "event": map[string]any{"type": "block_event", "payload": map[string]any{
		"block_id": block, "creator_name": "com.superlogical.terminal", "name": "program_status_changed",
		"payload": map[string]any{"id": "", "record": record, "reason": "report"}}}}})
	return line
}

func rexRemovedLine(block string) []byte {
	return []byte(`{"type":"session_event","payload":{"session_id":"` + testRexSession + `","event":{"type":"block_event","payload":{"block_id":"` + block + `","creator_name":"com.superlogical.terminal","name":"program_status_removed","payload":{"ids":[""],"reason":"clear"}}}}}`)
}

type rexStatusWorld struct {
	h     agentEventsHandler
	clock time.Time
}

func newRexStatusWorld(t *testing.T, q *queue) *rexStatusWorld {
	t.Helper()
	withFakeRex(t, &fakeRex{endpoint: "unix:///tmp/rex-test/rex.sock", childPID: os.Getpid(), label: "demo"})
	w := &rexStatusWorld{clock: pipelineEpoch}
	w.h = agentEventsHandler{dir: t.TempDir(), q: q, turns: newTracker(), profiles: func() ([]string, error) { return []string{"phone"}, nil },
		now: func() time.Time { return w.clock }, wake: func() {}, wakeInventory: func() {}}
	return w
}

func (w *rexStatusWorld) status(t *testing.T, line []byte) {
	t.Helper()
	w.clock = w.clock.Add(time.Second)
	w.h.rexStatus(context.Background(), line, testRexInstance, w.clock)
}

func (w *rexStatusWorld) agent(t *testing.T, kind string, block string) {
	t.Helper()
	w.clock = w.clock.Add(time.Second)
	e := agentEvent{Agent: "claude", Kind: kind, Session: sessionKey("claude", "a1431400-0000-4000-8000-000000000001"), Mux: "rex", Project: "Shinsoku",
		Source: &hookSource{Agent: "claude", Thread: "a1431400-0000-4000-8000-000000000001", ParentPID: os.Getpid(), RexBlock: block}}
	if kind == "question" {
		e.Title, e.Body = "Which target?", "1. ios\n2. android"
	}
	body, _ := json.Marshal(e)
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/agent-events", bytes.NewReader(body)))
	if rec.Code != 200 {
		t.Fatalf("agent %s: %d %s", kind, rec.Code, rec.Body.String())
	}
}

func queuedCategories(t *testing.T, q *queue) []string {
	t.Helper()
	rows, err := q.db.Query("SELECT payload FROM outbox ORDER BY created, rowid")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var payload string
		rows.Scan(&payload)
		var d eventDetails
		json.Unmarshal([]byte(payload), &d)
		out = append(out, d.Category+":"+d.Agent)
	}
	return out
}

func rexStatusReasons(q *queue) []string {
	var out []string
	for _, r := range q.trace.records() {
		if r.Step == "rex" {
			out = append(out, r.Reason)
		}
	}
	return out
}

func TestRexStatusProgramWithoutHookOnePushPerTransition(t *testing.T) {
	q := testQueue(t)
	q.trace = fixedTrace(pipelineEpoch.Add(time.Hour))
	w := newRexStatusWorld(t, q)
	w.status(t, rexStatusLine(testRexBuildBlock, "working", "", "Building", w.clock))
	w.status(t, rexStatusLine(testRexBuildBlock, "blocked", "permission", "Approve?", w.clock))
	w.status(t, rexStatusLine(testRexBuildBlock, "done", "", "Done", w.clock))
	w.status(t, rexStatusLine(testRexBuildBlock, "error", "", "Failed", w.clock))
	got := strings.Join(queuedCategories(t, q), " ")
	if got != "task_started:rex approval_required:rex task_complete:rex error:rex" {
		t.Fatalf("queued %s", got)
	}
	c := q.contextForEventAt(lastEventID(t, q), w.clock)
	if c == nil || c.Multiplexer != "rex" || c.Window != testRexBuildBlock || c.Rex == nil || c.Rex.Instance != testRexInstance || c.Session != "demo" || c.Agent != "rex" {
		t.Fatalf("route %+v", c)
	}
	for _, r := range q.trace.records() {
		if p := validateRecord(r); p != "" {
			t.Errorf("record %+v: %s", r, p)
		}
	}
}

func TestRexStatusRepeatedSameStateOnePush(t *testing.T) {
	q := testQueue(t)
	q.trace = fixedTrace(pipelineEpoch.Add(time.Hour))
	w := newRexStatusWorld(t, q)
	w.status(t, rexStatusLine(testRexBuildBlock, "blocked", "question", "Which?", w.clock))
	w.status(t, rexStatusLine(testRexBuildBlock, "blocked", "question", "Which?", w.clock))
	w.status(t, rexStatusLine(testRexBuildBlock, "blocked", "question", "Which one?", w.clock))
	if got := queuedCategories(t, q); len(got) != 1 || got[0] != "question:rex" {
		t.Fatalf("queued %v", got)
	}
	if got := strings.Join(rexStatusReasons(q), " "); got != "rex.status rex.status_repeated rex.status_repeated" {
		t.Fatalf("trace %s", got)
	}
}

func TestRexStatusHookRestartSendsNothing(t *testing.T) {
	q := testQueue(t)
	q.trace = fixedTrace(pipelineEpoch.Add(time.Hour))
	w := newRexStatusWorld(t, q)
	working := rexStatusLine(testRexBuildBlock, "working", "", "Building", w.clock)
	blocked := rexStatusLine(testRexBuildBlock, "blocked", "permission", "Approve?", w.clock)
	w.status(t, working)
	w.status(t, blocked)
	restarted := newRexStatusWorld(t, q)
	restarted.clock = w.clock.Add(time.Minute)
	restarted.status(t, blocked)
	restarted.status(t, blocked)
	if got := queuedCategories(t, q); len(got) != 2 {
		t.Fatalf("queued after a restart %v", got)
	}
	restarted.status(t, rexRemovedLine(testRexBuildBlock))
	restarted.status(t, rexStatusLine(testRexBuildBlock, "working", "", "Building", restarted.clock))
	if got := queuedCategories(t, q); len(got) != 3 {
		t.Fatalf("a new report after clear: %v", got)
	}
}

func TestRexStatusClaudeWithBothHooksOnePushPerTransition(t *testing.T) {
	q := testQueue(t)
	q.trace = fixedTrace(pipelineEpoch.Add(time.Hour))
	w := newRexStatusWorld(t, q)
	w.agent(t, "prompt", testRexBlock)
	w.status(t, rexStatusLine(testRexBlock, "working", "", "", w.clock))
	w.agent(t, "question", testRexBlock)
	w.status(t, rexStatusLine(testRexBlock, "blocked", "question", "Which target?", w.clock))
	w.agent(t, "stop", testRexBlock)
	w.status(t, rexStatusLine(testRexBlock, "done", "", "", w.clock))
	got := strings.Join(queuedCategories(t, q), " ")
	if got != "task_started:claude question:claude task_complete:claude" {
		t.Fatalf("queued %s", got)
	}
	if got := strings.Join(rexStatusReasons(q), " "); got != "rex.status_shadowed rex.status_shadowed rex.status_shadowed" {
		t.Fatalf("trace %s", got)
	}
	w.agent(t, "session_end", testRexBlock)
	w.status(t, rexStatusLine(testRexBlock, "done", "", "", w.clock))
	w.status(t, rexStatusLine(testRexBlock, "working", "", "", w.clock))
	if got := queuedCategories(t, q); got[len(got)-1] != "task_started:rex" {
		t.Fatalf("after the agent session ended: %v", got)
	}
}

func TestRexStatusAgentBlockBeforeTheAgentHookSendsNothing(t *testing.T) {
	q := testQueue(t)
	q.trace = fixedTrace(pipelineEpoch.Add(time.Hour))
	w := newRexStatusWorld(t, q)
	w.status(t, rexAppStatusLine(testRexBlock, "claude", "claude", "blocked", "question", "Which target?", w.clock))
	if got := queuedCategories(t, q); len(got) != 0 {
		t.Fatalf("Rex reported an agent block first: %v", got)
	}
	w.agent(t, "question", testRexBlock)
	if got := strings.Join(queuedCategories(t, q), " "); got != "question:claude" {
		t.Fatalf("queued %s", got)
	}
	if got := strings.Join(rexStatusReasons(q), " "); got != "rex.status_shadowed" {
		t.Fatalf("trace %s", got)
	}
}

func TestRexStatusAgentBlockAfterSessionEndSendsNothing(t *testing.T) {
	q := testQueue(t)
	q.trace = fixedTrace(pipelineEpoch.Add(time.Hour))
	w := newRexStatusWorld(t, q)
	w.agent(t, "prompt", testRexBlock)
	w.agent(t, "session_end", testRexBlock)
	before := len(queuedCategories(t, q))
	w.status(t, rexAppStatusLine(testRexBlock, "claude", "claude", "working", "", "", w.clock))
	w.status(t, rexAppStatusLine(testRexBlock, "node", "codex", "blocked", "permission", "Run?", w.clock))
	w.status(t, rexAppStatusLine(testRexBlock, "pi", "", "done", "", "", w.clock))
	w.status(t, rexAppStatusLine(testRexBlock, "omp", "omp", "error", "", "", w.clock))
	if got := queuedCategories(t, q); len(got) != before {
		t.Fatalf("Rex status of an agent block after session_end: %v", got[before:])
	}
	if got := strings.Join(rexStatusReasons(q), " "); got != "rex.status_shadowed rex.status_shadowed rex.status_shadowed rex.status_shadowed" {
		t.Fatalf("trace %s", got)
	}
	w.status(t, rexAppStatusLine(testRexBlock, "cargo", "cargo", "blocked", "permission", "Approve?", w.clock))
	if got := queuedCategories(t, q); len(got) != before+1 || got[before] != "approval_required:rex" {
		t.Fatalf("a build in the block after the agent: %v", got)
	}
}

func TestRexStatusNeverReachesThePlainRelay(t *testing.T) {
	q := testQueue(t)
	q.trace = fixedTrace(pipelineEpoch.Add(time.Hour))
	w := newRexStatusWorld(t, q)
	w.status(t, rexStatusLine(testRexBuildBlock, "blocked", "permission", "Approve deploy", w.clock))
	i, err := q.next(w.clock.Unix())
	if err != nil {
		t.Fatal(err)
	}
	for _, pairing := range []string{"plain", "private", "private+lines"} {
		dir := privateTemp(t)
		credential := e2eCredentialBody(t, pairing == "private+lines")
		if pairing == "plain" {
			credential = []byte(`{"schema":1,"lane":"sandbox","hostId":"host","hostToken":"` + strings.Repeat("a", 43) + `"}`)
		}
		os.WriteFile(dir+"/phone.json", credential, 0600)
		var sent [][]byte
		client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			delete(body, "e2e")
			delete(body, "routeE2E")
			raw, _ := json.Marshal(body)
			sent = append(sent, raw)
			return &http.Response{StatusCode: 202, Body: http.NoBody}, nil
		})}
		call, _ := q.deliveryCall(context.Background(), i, w.clock)
		r := deliver(dir, client)(call, i.Event)
		if pairing == "plain" {
			if r.Code != "rex_private_only" || len(sent) != 0 {
				t.Errorf("plain: %s, %d requests", r.Code, len(sent))
			}
			continue
		}
		for _, raw := range sent {
			for _, secret := range []string{"Approve deploy", "cargo", "demo", "01a21768", "rex"} {
				if strings.Contains(string(raw), secret) {
					t.Errorf("%s: relay sees %q: %s", pairing, secret, raw)
				}
			}
		}
	}
	if fmt.Sprint(deliverTraceReasonOf("rex_private_only")) != "skip deliver.rex_private_only" {
		t.Errorf("trace reason %v", deliverTraceReasonOf("rex_private_only"))
	}
}

func deliverTraceReasonOf(code string) string {
	o, r := deliverTraceReason(result{Code: code})
	return o + " " + r
}

func lastEventID(t *testing.T, q *queue) string {
	t.Helper()
	var id string
	if err := q.db.QueryRow("SELECT event_id FROM outbox ORDER BY created DESC, rowid DESC LIMIT 1").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

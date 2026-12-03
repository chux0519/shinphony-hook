package main

// Trace replay (iter-20261119-1600-trace-replay, Hook 5).
//
// Each testdata/replay/<name>.json is a bundle (testdata/schema/trace-v1.md).
// Its hook `input` records go through the real POST /v1/agent-events handler
// on the bundle's clock, the queue is drained through the real deliver() and
// every relay request goes to the real relay validation (tool/relay_replay.mjs
// runs server/relay.mjs). The edges are fakes built from the bundle's world:
// an hc core, a tmux server and the managed binary digest.
//
// A bundle with `expect` is checked by checkExpect (expect.go). A bundle
// without one must reproduce its own normalized, decision and route records.
//
// The named bundles are generated from pipeline scenarios:
//
//	go test -run Replay -update-replay .
import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

var updateReplay = flag.Bool("update-replay", false, "rewrite the named bundles in testdata/replay")

// namedBundles are the bundles this repo owns, built from today's facts.
var namedBundles = []struct {
	name, scenario, pairing, note string
	expect                        traceExpect
}{
	{
		name: "tf172-claude-question-in-subfolder", scenario: "claude-question-in-subfolder", pairing: "private",
		note: "TF 172: Claude in hc ran `cd lib` and asked a question; the tap must land in hc terminal t7. Before the agent-routes fix (PR #3) a Claude push carried no route.",
		expect: traceExpect{
			Fixed: "ShinphonyHook 1.3 agent-routes (PR #3)", Relay: "accepted",
			Pushes: []expectPush{
				{Category: "session_started", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "task_started", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "question", Route: &expectPane{Multiplexer: "hc", Window: "t7", Title: "claude-shinsoku"}},
			},
			Rules: []string{"d11", "one_pane_per_session"},
			Taps:  []expectTap{{Push: 2, Pane: &expectPane{Multiplexer: "hc", Window: "t7"}}},
		},
	},
	{
		name: "relay-refuses-claude-context", scenario: "claude-question-in-subfolder", pairing: "private+lines",
		note: "M87: with every agent routed, the relay refused a non-Codex context (400 invalid_context) and dropped the event for plaintext and live-lines pairings. Fixed in PR #4 (server/task-context.mjs).",
		expect: traceExpect{
			Fixed: "ShinphonyHook relay PR #4", Relay: "accepted",
			Pushes: []expectPush{
				{Category: "session_started", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "task_started", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "question", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
			},
			Rules: []string{"d11"},
		},
	},
	{
		name: "needs-you-then-done", scenario: "needs-you-then-done", pairing: "private",
		note: "TF 172 timeline: question 13:56:05, approval 13:56:11, task_started 13:57:11, Done 13:58:18 (cwd back at the repo root). No Needs you may outlive the Done. The App adds its records, rows and shown.",
		expect: traceExpect{
			Fixed: "ShinphonyHook 1.3 agent-routes (PR #3)", Relay: "accepted",
			Pushes: []expectPush{
				{Category: "task_started", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "question", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "approval_required", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "task_started", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "task_complete", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
			},
			Rules: []string{"d11", "one_pane_per_session"},
		},
	},
	{
		name: "presence-viewed-then-left", scenario: "presence-viewed-then-left", pairing: "private",
		note: "F1 (iter-20261121-viewing-stale): the phone views hc terminal t7, a question of t7 is sent silent (deliver.viewing_silent); the phone leaves (active:false) and the approval is audible.",
		expect: traceExpect{
			Fixed: "ShinphonyHook PR #19 (silent, not dropped); presence records iter-20261126-mt-trace2", Relay: "accepted",
			Pushes: []expectPush{
				{Category: "task_started", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "question", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "approval_required", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
			},
			Rules: []string{"d11", "one_pane_per_session"},
		},
	},
	{
		name: "rex-claude-question", scenario: "claude-rex-question", pairing: "private",
		note: "iter-20261126-rex S2: Claude in a Rex terminal block asks a question; every push carries the Rex route (sealed only), the tap opens the block.",
		expect: traceExpect{
			Fixed: "ShinphonyHook rex-route (iter-20261126-rex S2)", Relay: "accepted",
			Pushes: []expectPush{
				{Category: "task_started", Route: &expectPane{Multiplexer: "rex", Window: testRexBlock}},
				{Category: "question", Route: &expectPane{Multiplexer: "rex", Window: testRexBlock}},
				{Category: "task_complete", Route: &expectPane{Multiplexer: "rex", Window: testRexBlock}},
			},
			Rules: []string{"d11", "one_pane_per_session"},
			Taps:  []expectTap{{Push: 1, Pane: &expectPane{Multiplexer: "rex", Window: testRexBlock}}},
		},
	},
	{
		name: "rex-status-claude-and-build", scenario: "rex-status-claude-and-build", pairing: "private",
		note: "K1 (iter-20261126-rex): Claude in a Rex block reports through our hook and Rex Program Status (app claude, Rex first; rex.status_shadowed from the first record), a build in another block only through Rex; one push per (block, transition), the repeated blocked is rex.status_repeated.",
		expect: traceExpect{
			Fixed: "ShinphonyHook rex-route (iter-20261126-rex K1)", Relay: "accepted",
			Pushes: []expectPush{
				{Category: "task_started", Route: &expectPane{Multiplexer: "rex", Window: testRexBlock}},
				{Category: "task_started", Route: &expectPane{Multiplexer: "rex", Window: testRexBuildBlock}},
				{Category: "question", Route: &expectPane{Multiplexer: "rex", Window: testRexBlock}},
				{Category: "approval_required", Route: &expectPane{Multiplexer: "rex", Window: testRexBuildBlock}},
				{Category: "task_complete", Route: &expectPane{Multiplexer: "rex", Window: testRexBlock}},
				{Category: "task_complete", Route: &expectPane{Multiplexer: "rex", Window: testRexBuildBlock}},
			},
			Rules: []string{"d11"},
			Taps:  []expectTap{{Push: 3, Pane: &expectPane{Multiplexer: "rex", Window: testRexBuildBlock}}},
		},
	},
	{
		name: "presence-rex-viewed-then-left", scenario: "presence-rex-viewed-then-left", pairing: "private",
		note: "iter-20261126-rex S2: the phone views the Rex block, the question is sent silent (deliver.viewing_silent); the phone leaves (active:false) and the approval is audible.",
		expect: traceExpect{
			Fixed: "ShinphonyHook rex-route (iter-20261126-rex S2)", Relay: "accepted",
			Pushes: []expectPush{
				{Category: "task_started", Route: &expectPane{Multiplexer: "rex", Window: testRexBlock}},
				{Category: "question", Route: &expectPane{Multiplexer: "rex", Window: testRexBlock}},
				{Category: "approval_required", Route: &expectPane{Multiplexer: "rex", Window: testRexBlock}},
			},
			Rules: []string{"d11", "one_pane_per_session"},
		},
	},
	{
		name: "presence-lease-expired", scenario: "presence-lease-expired", pairing: "private",
		note: "F1 cost bound: the phone views t7 and stops renewing without active:false; 25 s later the lease (20 s) has expired (presence.expired) and the question is audible.",
		expect: traceExpect{
			Fixed: "ShinphonyHook PR #19; presence records iter-20261126-mt-trace2", Relay: "accepted",
			Pushes: []expectPush{
				{Category: "task_started", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
				{Category: "question", Route: &expectPane{Multiplexer: "hc", Window: "t7"}},
			},
			Rules: []string{"d11", "one_pane_per_session"},
		},
	},
}

func generateBundle(t *testing.T, name, scenario, pairing, note string, x traceExpect) traceBundle {
	t.Helper()
	var s *pipelineScenario
	for _, c := range append(pipelineScenarios(), presenceScenarios()...) {
		if c.name == scenario {
			c := c
			s = &c
		}
	}
	if s == nil {
		t.Fatalf("no scenario %s", scenario)
	}
	w := newPipelineWorld(t)
	pipelineTrace, pipelineLiveLines = fixedTrace(pipelineEpoch), pairing == "private+lines"
	defer func() { pipelineTrace, pipelineLiveLines = nil, false }()
	recs := pipelineTrace
	runPipelineScenario(t, w, *s)
	all := recs.records()
	from, _ := time.Parse(time.RFC3339Nano, all[0].At)
	to, _ := time.Parse(time.RFC3339Nano, all[len(all)-1].At)
	// The fake core's temporary directory stands in for the home directory, so
	// the redacted socket is the same on every run.
	b := exportBundle(all, from, to, traceRedaction{home: filepath.Dir(w.socket)})
	b.Name, b.Note, b.Pairing, b.Expect = name, note, pairing, &x
	// This test process is the agent: a fixed pid keeps the file stable (replay
	// substitutes its own pid anyway).
	for _, r := range b.Hook {
		if ev, ok := r.Data["event"].(map[string]any); ok {
			if src, ok := ev["source"].(map[string]any); ok {
				src["parentPid"] = 4242
			}
		}
	}
	return b
}

func TestReplayNamedBundlesUpToDate(t *testing.T) {
	for _, n := range namedBundles {
		b := generateBundle(t, n.name, n.scenario, n.pairing, n.note, n.expect)
		path := filepath.Join("testdata", "replay", n.name+".json")
		got := encodeBundle(t, b)
		if *updateReplay {
			os.MkdirAll(filepath.Dir(path), 0755)
			if err := os.WriteFile(path, got, 0644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s drifted from the pipeline scenario (run with -update-replay if intended): %v", path, err)
		}
	}
}

func encodeBundle(t *testing.T, b traceBundle) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(b); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReplayBundles(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "replay", "*.json"))
	if len(files) < len(namedBundles) {
		t.Fatalf("%d bundles in testdata/replay, want at least %d", len(files), len(namedBundles))
	}
	for _, path := range files {
		name := strings.TrimSuffix(filepath.Base(path), ".json")
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var b traceBundle
			d := json.NewDecoder(bytes.NewReader(raw))
			d.DisallowUnknownFields()
			if err = d.Decode(&b); err != nil {
				t.Fatalf("not a v1 bundle: %v", err)
			}
			if problems := validateBundle(b); len(problems) > 0 {
				t.Fatalf("invalid bundle: %s", strings.Join(problems, "; "))
			}
			if b.Scenario != nil {
				t.Skip("a generated bundle: TestGeneratedNamedBundles replays its scenario")
			}
			run := replayBundle(t, b)
			if b.Expect != nil {
				for _, problem := range checkExpect(b.Expect, run.pushes) {
					t.Error(problem)
				}
				return
			}
			for _, problem := range compareTrace(b.Hook, run.trace) {
				t.Error(problem)
			}
		})
	}
}

type replayRun struct {
	pushes []deliveredPush
	trace  []traceRecord
}

// replayRelay is the real relay validation in a node process, or nil without
// node (the bundle then only checks what does not need the relay).
type replayRelay struct {
	mu  sync.Mutex
	in  io.WriteCloser
	out *bufio.Reader
}

func startReplayRelay(t *testing.T) *replayRelay {
	t.Helper()
	node, ok := relayOracle("relay_replay.mjs")
	if !ok {
		return nil
	}
	cmd := exec.Command(node, filepath.Join("tool", "relay_replay.mjs"))
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("relay: %v", err)
	}
	t.Cleanup(func() { in.Close(); cmd.Wait() })
	return &replayRelay{in: in, out: bufio.NewReader(out)}
}

// relayOracle reports node and whether tool/<script> exists: the relay oracle
// needs both, and a checkout without the script runs like one without node.
func relayOracle(script string) (string, bool) {
	node, err := exec.LookPath("node")
	if err != nil {
		return "", false
	}
	if _, err := os.Stat(filepath.Join("tool", script)); err != nil {
		return "", false
	}
	return node, true
}

func (r *replayRelay) answer(body []byte) (int, []byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.in.Write(append(bytes.ReplaceAll(body, []byte("\n"), nil), '\n')); err != nil {
		return 0, nil, err
	}
	line, err := r.out.ReadBytes('\n')
	if err != nil {
		return 0, nil, err
	}
	var a struct {
		Status int `json:"status"`
	}
	json.Unmarshal(line, &a)
	return a.Status, line, nil
}

// replayWorld builds the fake edges the bundle names: its world, or what its
// route records saw.
func replayWorld(t *testing.T, b traceBundle) (socket string) {
	t.Helper()
	world := b.World
	if world == nil {
		world = worldFromRecords(b.Hook)
	}
	socket, f := fakeHcCore(t)
	f.mu.Lock()
	f.terminal = hcTerminal{Address: "t0", State: "live", CreatedMS: 1, PID: os.Getpid()}
	if world != nil && world.Hc != nil {
		for n, w := range world.Hc.Terminals {
			term := hcTerminal{Address: w.Address, Name: w.Name, State: "live", CreatedMS: w.CreatedMS, PID: os.Getpid(), Parent: w.Parent}
			if w.Where != "" {
				term.Labels = map[string]any{"where": w.Where}
			}
			if n == 0 {
				f.terminal = term
			} else {
				f.extra[w.Address] = term
			}
		}
	}
	f.mu.Unlock()
	session, window := "replay", "replay"
	if world != nil && world.Tmux != nil {
		session, window = world.Tmux.Session, world.Tmux.Window
	}
	oldBinary, oldTmux := runningBinaryDigest, captureTmux
	runningBinaryDigest = func() (string, bool) { return pipelineBinary, true }
	pid := fmt.Sprint(os.Getpid())
	captureTmux = func(_ context.Context, args ...string) (string, error) {
		joined := strings.Join(args, " ")
		pane := args[len(args)-1]
		for i, a := range args {
			if a == "-t" && i+1 < len(args) {
				pane = args[i+1]
			}
		}
		switch {
		case strings.Contains(joined, "display-message"):
			return strings.Join([]string{"4242", "$1", "@2", pane, pid, session, window}, "\t") + "\n", nil
		case strings.Contains(joined, "capture-pane"):
			return "", nil
		}
		return "", fmt.Errorf("unexpected tmux call: %s", joined)
	}
	oldRex := captureRex
	captureRex = (&fakeRex{endpoint: "unix://" + filepath.Join(filepath.Dir(socket), "rex.sock"), childPID: os.Getpid(), label: "shinsoku"}).run
	t.Cleanup(func() { runningBinaryDigest, captureTmux, captureRex = oldBinary, oldTmux, oldRex })
	return socket
}

// replayEvent turns a recorded input back into a postable event: redacted
// text becomes a placeholder of the same length, the redacted paths become
// the fakes', and the agent's pid becomes this process.
func replayEvent(data map[string]any, socket string) ([]byte, string) {
	ev, _ := data["event"].(map[string]any)
	if ev == nil {
		return nil, ""
	}
	for k, v := range ev {
		if m, ok := v.(map[string]any); ok && k != "source" {
			if n, ok := m["len"].(float64); ok {
				ev[k] = strings.Repeat("x", int(n))
			}
		}
	}
	mux := ""
	if src, ok := ev["source"].(map[string]any); ok {
		src["parentPid"] = os.Getpid()
		delete(src, "codexHome")
		if s, _ := src["hcSocket"].(string); s != "" {
			src["hcSocket"] = socket
		}
		if tm, _ := src["tmux"].(string); tm != "" {
			tail := ",0,0"
			if i := strings.LastIndex(tm, ","); i > 0 {
				if j := strings.LastIndex(tm[:i], ","); j > 0 {
					tail = tm[j:]
				}
			}
			src["tmux"] = "/tmp/tmux-replay/default" + tail
		}
		if a, _ := src["hcAddress"].(string); a != "" {
			mux = "hc"
		} else if p, _ := src["pane"].(string); p != "" {
			mux = "tmux"
		} else if b, _ := src["rexBlock"].(string); b != "" {
			mux = "rex"
		}
	}
	raw, _ := json.Marshal(ev)
	return raw, mux
}

func replayRexStatus(rec traceRecord) []byte {
	str := func(k string) string { v, _ := rec.Data[k].(string); return v }
	block, session := str("block"), str("rexSession")
	if block == "" || session == "" {
		return nil
	}
	inner := map[string]any{"ids": []string{""}, "reason": str("reason")}
	name := "program_status_removed"
	if rec.Reason != "rex.status_removed" {
		name = "program_status_changed"
		record := map[string]any{"state": str("state"), "updated_at": str("updatedAt")}
		for _, k := range []string{"kind", "app"} {
			if v := str(k); v != "" {
				record[k] = v
			}
		}
		if v := str("owner"); v != "" {
			record["owner"] = map[string]any{"name": v}
		}
		inner = map[string]any{"id": str("id"), "record": record, "reason": "report"}
	}
	line, _ := json.Marshal(map[string]any{"type": "session_event", "payload": map[string]any{"session_id": session, "event": map[string]any{"type": "block_event",
		"payload": map[string]any{"block_id": block, "creator_name": "com.superlogical.terminal", "name": name, "payload": inner}}}})
	return line
}

func replayBundle(t *testing.T, b traceBundle) replayRun {
	t.Helper()
	socket := replayWorld(t, b)
	relayProc := startReplayRelay(t)
	if relayProc == nil && b.Expect != nil && b.Expect.Relay != "" {
		t.Skip("node is not installed: the relay half of this bundle cannot run")
	}
	dir := privateTemp(t)
	state, creds := filepath.Join(dir, "state"), filepath.Join(dir, "creds")
	for _, d := range []string{state, creds} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	credential := e2eCredentialBody(t, b.Pairing == "private+lines")
	if b.Pairing == "plain" {
		credential = []byte(`{"schema":1,"lane":"sandbox","hostId":"host","hostToken":"` + strings.Repeat("a", 43) + `"}`)
	}
	if err := os.WriteFile(filepath.Join(creds, "phone.json"), credential, 0600); err != nil {
		t.Fatal(err)
	}
	q, err := openQueue(filepath.Join(state, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.db.Close()
	var clock time.Time
	q.trace = &traceStore{now: func() time.Time { return clock }}
	h := agentEventsHandler{dir: state, q: q, turns: newTracker(), profiles: func() ([]string, error) { return []string{"phone"}, nil },
		now: func() time.Time { return clock }, wake: func() {}, wakeInventory: func() {}}
	var sent [][]byte
	var answers [][]byte
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, body)
		status, answer := 202, []byte(`{"accepted":true}`)
		if relayProc != nil {
			if status, answer, err = relayProc.answer(body); err != nil {
				t.Fatalf("relay: %v", err)
			}
		}
		answers = append(answers, answer)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(answer))}, nil
	})}
	send := deliver(creds, client)
	var run replayRun
	for _, rec := range b.Hook {
		if rec.Layer != "hook" || (rec.Step != "input" && rec.Step != "rex") || rec.Data == nil {
			continue
		}
		var body []byte
		mux := "rex"
		if rec.Step == "input" {
			body, mux = replayEvent(rec.Data, socket)
		} else {
			body = replayRexStatus(rec)
		}
		if body == nil {
			continue
		}
		if clock, err = time.Parse(time.RFC3339Nano, rec.At); err != nil {
			t.Fatalf("record time %q: %v", rec.At, err)
		}
		if rec.Step == "rex" {
			instance, _ := rec.Data["instance"].(string)
			h.rexStatus(context.Background(), body, instance, clock)
		} else {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/agent-events", bytes.NewReader(body)))
		}
		for {
			i, err := q.next(clock.Unix())
			if err != nil {
				break
			}
			if err = q.reserve(i, clock.Unix()); err != nil {
				t.Fatal(err)
			}
			call, _ := q.deliveryCall(context.Background(), i, clock)
			sent, answers = sent[:0], answers[:0]
			r := send(call, i.Event)
			if err = q.finish(i, clock.Unix(), r); err != nil {
				t.Fatal(err)
			}
			q.traceDelivery(i, r, clock)
			if len(sent) == 0 {
				continue
			}
			last := len(sent) - 1
			var relayBody map[string]any
			json.Unmarshal(sent[last], &relayBody)
			p := deliveredPush{Push: phonePush(t, relayBody), Accepted: r.Code == "accepted", Refusal: strings.TrimSpace(string(answers[last])), Mux: mux}
			run.pushes = append(run.pushes, p)
		}
	}
	red := traceRedaction{home: filepath.Dir(socket)}
	for _, r := range q.trace.records() {
		run.trace = append(run.trace, red.record(r))
	}
	return run
}

// phonePush is a relay request as the phone reads it, in the fixture shape.
func phonePush(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	if _, sealed := body["e2e"]; sealed {
		var m map[string]any
		raw, _ := json.Marshal(openPipelinePush(t, body))
		json.Unmarshal(raw, &m)
		return m
	}
	details := map[string]any{}
	for _, k := range []string{"category", "agent", "session", "title", "body", "project", "visibility"} {
		if v, ok := body[k]; ok {
			details[k] = v
		}
	}
	push := map[string]any{"eventId": body["eventId"], "status": body["status"], "category": body["category"],
		"silent": body["visibility"] == "silent", "details": details, "liveActivityRoute": nil}
	if c, ok := body["context"].(map[string]any); ok {
		route := map[string]any{}
		for k, v := range c {
			if k != "preview" {
				route[k] = v
			}
		}
		details["route"], push["liveActivityRoute"] = route, route
	}
	return push
}

// compareTrace checks that the replay reproduced the bundle's normalized,
// decision and route records. Event IDs are matched one to one (a redacted
// text changes text-derived IDs), and a redacted text matches by length.
func compareTrace(want, got []traceRecord) []string {
	pick := func(recs []traceRecord) []traceRecord {
		var out []traceRecord
		for _, r := range recs {
			if r.Layer == "hook" && (r.Step == "normalized" || r.Step == "decision" || r.Step == "route") {
				out = append(out, r)
			}
		}
		return out
	}
	w, g := pick(want), pick(got)
	var out []string
	if len(w) != len(g) {
		out = append(out, fmt.Sprintf("%d normalized/decision/route records, bundle has %d", len(g), len(w)))
	}
	ids := map[string]string{}
	for n := 0; n < min(len(w), len(g)); n++ {
		a, b := w[n], g[n]
		if was, ok := ids[a.Event]; ok && was != b.Event {
			out = append(out, fmt.Sprintf("record %d: event %s replays as %s, earlier as %s", n, a.Event, b.Event, was))
		}
		ids[a.Event] = b.Event
		if a.Step != b.Step || a.Outcome != b.Outcome || a.Reason != b.Reason || a.Session != b.Session || a.At != b.At {
			out = append(out, fmt.Sprintf("record %d: bundle %s %s %s %s, replay %s %s %s %s", n, a.At, a.Step, a.Outcome, a.Reason, b.At, b.Step, b.Outcome, b.Reason))
			continue
		}
		if !reflect.DeepEqual(comparableData(a.Data), comparableData(b.Data)) {
			out = append(out, fmt.Sprintf("record %d (%s): data %v, replay %v", n, a.Step, a.Data, b.Data))
		}
	}
	return out
}

func comparableData(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if n, ok := x["len"]; ok && len(x) == 2 && x["sha"] != nil {
			return map[string]any{"len": n}
		}
		out := map[string]any{}
		for k, val := range x {
			out[k] = comparableData(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = comparableData(val)
		}
		return out
	case int:
		return float64(x)
	case int64:
		return float64(x)
	}
	return v
}

// validateBundle is the Go half of trace-v1.schema.json: the parts replay
// depends on. trace_schema_test.go checks the lists against the schema file.
func validateBundle(b traceBundle) []string {
	var out []string
	if b.V != 1 {
		out = append(out, "v must be 1")
	}
	for _, t := range []string{b.Created, b.Window.From, b.Window.To} {
		if _, err := time.Parse(time.RFC3339Nano, t); err != nil {
			out = append(out, fmt.Sprintf("time %q", t))
		}
	}
	if b.Pairing != "" && b.Pairing != "private" && b.Pairing != "private+lines" && b.Pairing != "plain" {
		out = append(out, "pairing "+b.Pairing)
	}
	for n, r := range b.Hook {
		if p := validateRecord(r); p != "" {
			out = append(out, fmt.Sprintf("hook[%d]: %s", n, p))
		}
		if r.Layer == "app" {
			out = append(out, fmt.Sprintf("hook[%d]: app record", n))
		}
	}
	if !sort.SliceIsSorted(b.Hook, func(i, j int) bool { return b.Hook[i].At < b.Hook[j].At }) {
		out = append(out, "hook records out of time order")
	}
	return out
}

func validateRecord(r traceRecord) string {
	if r.V != 1 {
		return "v must be 1"
	}
	if _, err := time.Parse(time.RFC3339Nano, r.At); err != nil {
		return "at " + r.At
	}
	if !traceEventRE.MatchString(r.Event) {
		return "event " + r.Event
	}
	if r.Session != "" && !traceSessionRE.MatchString(r.Session) {
		return "session " + r.Session
	}
	switch r.Outcome {
	case "ok":
	case "skip", "fail", "retry":
		if r.Reason == "" {
			return r.Step + " " + r.Outcome + " without a reason"
		}
	default:
		return "outcome " + r.Outcome
	}
	switch r.Layer {
	case "hook", "relay", "app":
		lists := map[string]map[string][]string{"hook": traceHookReasons, "relay": traceRelayReasons, "app": traceAppReasons}[r.Layer]
		if _, ok := lists[r.Step]; !ok {
			return r.Layer + " step " + r.Step
		}
		if r.Reason != "" && !knownTraceReason(r.Layer, r.Step, r.Reason) {
			return "reason " + r.Reason + " not in the " + r.Step + " list"
		}
	default:
		return "layer " + r.Layer
	}
	return ""
}

// The relay oracle scripts may be absent from a checkout (the public tree);
// then the relay half is skipped like it is without node.
func TestRelayOracleMissingScriptIsAbsent(t *testing.T) {
	if _, ok := relayOracle("no_such_oracle.mjs"); ok {
		t.Fatal("a missing oracle script must count as absent")
	}
}

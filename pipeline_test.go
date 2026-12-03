package main

// Event-pipeline harness (iter-20261119-1400-agent-routes, H1).
//
// Each scenario is a timed list of native hook payloads for one agent session.
// Every step runs what production runs: the hook's own conversion
// (agentEventFromHook / agentEventFromAgy + attachRouteFacts), the real
// POST /v1/agent-events handler (decide, captureContext, saveContext), the
// queue, deliveryCall (contextForEvent) and deliver() to a private pairing.
// The relay request is captured, both envelopes are opened with the phone's
// key, and what the App receives is written to testdata/pipeline/<name>.json.
//
// Only the edges are fake: a fixed clock, an hc core on a Unix socket, a tmux
// server (captureTmux) and the managed binary digest. `go test` compares the
// output with the files and fails on drift; regenerate with
//
//	go test -run Pipeline -update-pipeline .
import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"net.potafree/shinphony/hook/internal/notifier"
)

var updatePipeline = flag.Bool("update-pipeline", false, "rewrite testdata/pipeline fixtures")

// The replay bundle generator (replay_test.go) runs a scenario with a trace
// ring and, for a live-lines pairing, with that credential. Both stay off for
// the fixtures.
var (
	pipelineTrace     *traceStore
	pipelineLiveLines bool
)

// pipelineEpoch is 2026-11-19 13:56:05 +08:00, the recording in the plan.
var pipelineEpoch = time.Date(2026, 11, 19, 5, 56, 5, 0, time.UTC)

const (
	pipelineRepo      = "Shinsoku"
	pipelineHcAddress = "t7"
	pipelineHcName    = "claude-shinsoku"
	pipelineTmuxPane  = "%3"
	pipelineBinary    = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
)

// pipelineStep is one native hook payload at an offset from the epoch.
type pipelineStep struct {
	at   time.Duration
	kind string // prompt, armed-prompt, question, question-empty, approval, done, failed, session-start
	sub  bool   // cwd is <repo>/lib instead of <repo>
}

type pipelineScenario struct {
	name, agent, mux, cwd, note string
	// longNames gives the hc terminal and its space names at their limits, so
	// the Live Activity route must trim.
	longNames bool
	thread    string
	steps     []pipelineStep
}

// Fixture document.
type pipelineFixture struct {
	Schema   int                 `json:"schema"`
	Scenario string              `json:"scenario"`
	Agent    string              `json:"agent"`
	Mux      string              `json:"mux"`
	Cwd      string              `json:"cwd"`
	Note     string              `json:"note,omitempty"`
	Steps    []pipelineStepTrace `json:"steps"`
}

type pipelineStepTrace struct {
	At       string           `json:"at"`
	Hook     string           `json:"hook"`
	Cwd      string           `json:"cwd"`
	Response map[string]any   `json:"response"`
	Pushes   []pipelinePushed `json:"pushes"`
}

// pipelinePushed is one relay request as the phone sees it: the readable
// routing fields, the opened alert envelope and the opened Live Activity route.
type pipelinePushed struct {
	EventID   string       `json:"eventId"`
	Status    string       `json:"status"`
	Category  string       `json:"category"`
	Silent    bool         `json:"silent"`
	Details   e2ePlaintext `json:"details"`
	LiveRoute *taskContext `json:"liveActivityRoute"`
}

func pipelineScenarios() []pipelineScenario {
	var out []pipelineScenario
	threads := map[string]string{
		"claude": "a1431400-0000-4000-8000-000000000001",
		"dsh":    "d5400000-0000-4000-8000-000000000002",
		"codex":  "c0de0000-0000-4000-8000-000000000003",
		"agy":    "a9900000-0000-4000-8000-000000000004",
	}
	// The table: agent × mux × cwd × category. `failed` exists only for agy,
	// the one agent that reports a failed stop.
	for _, agent := range []string{"claude", "codex", "agy", "dsh"} {
		for _, mux := range []string{"hc", "tmux", "none"} {
			for _, cwd := range []string{"root", "subfolder"} {
				sub := cwd == "subfolder"
				categories := []string{"question", "approval", "done", "done-armed"}
				if agent == "agy" {
					categories = append(categories, "failed")
				}
				for _, category := range categories {
					prompt, last := "prompt", category
					switch category {
					case "done-armed":
						prompt, last = "armed-prompt", "done"
					}
					out = append(out, pipelineScenario{
						name: fmt.Sprintf("%s-%s-%s-%s", agent, mux, cwd, category), agent: agent, mux: mux, cwd: cwd,
						thread: threads[agent],
						steps:  []pipelineStep{{0, prompt, sub}, {15 * time.Second, last, sub}},
					})
				}
			}
		}
	}
	// Named regression cases (plan, P1).
	out = append(out,
		pipelineScenario{
			name: "claude-question-in-subfolder", agent: "claude", mux: "hc", cwd: "subfolder", thread: threads["claude"],
			note: "TF 172: Claude in hc ran `cd lib` and asked a question. The tap must land in hc terminal t7.",
			steps: []pipelineStep{
				{-20 * time.Second, "session-start", false},
				{-15 * time.Second, "prompt", false},
				{0, "question", true},
			},
		},
		pipelineScenario{
			name: "needs-you-then-done", agent: "claude", mux: "hc", cwd: "subfolder", thread: threads["claude"],
			note: "TF 172 timeline: question 13:56:05, approval 13:56:11, task_started 13:57:11, Done 13:58:18 (cwd back at the repo root). No Needs you may outlive the Done.",
			steps: []pipelineStep{
				{-15 * time.Second, "prompt", false},
				{0, "question", true},
				{6 * time.Second, "approval", true},
				{66 * time.Second, "prompt", true},
				{133 * time.Second, "done", false},
			},
		},
		pipelineScenario{
			name: "long-names-claude-hc-question", agent: "claude", mux: "hc", cwd: "subfolder", thread: threads["claude"], longNames: true,
			note:  "Terminal and space names at their limits: the Live Activity route trims the space, then the title; the window (hc address) stays.",
			steps: []pipelineStep{{-15 * time.Second, "prompt", false}, {0, "question", true}},
		},
		pipelineScenario{
			name: "claude-rex-question", agent: "claude", mux: "rex", cwd: "subfolder", thread: threads["claude"],
			note:  "Claude in a Rex terminal block asks a question: the route names the block, sealed only.",
			steps: []pipelineStep{{-15 * time.Second, "prompt", false}, {0, "question", true}, {40 * time.Second, "done", true}},
		},
		pipelineScenario{
			name: "rex-status-claude-and-build", agent: "claude", mux: "rex", cwd: "root", thread: threads["claude"],
			note: "K1: Claude in a Rex block reports through our hook and through Rex Program Status (app claude, first before our hook); a build in another block reports only through Rex. One push per transition: the Claude block's Rex statuses are shadowed from the first record, the build's repeated blocked is not sent.",
			steps: []pipelineStep{
				{-16 * time.Second, "rex:working:agent", false},
				{-15 * time.Second, "prompt", false},
				{-10 * time.Second, "rex:working:build", false},
				{0, "question", false},
				{1 * time.Second, "rex:blocked:agent", false},
				{5 * time.Second, "rex:blocked:build", false},
				{8 * time.Second, "rex:blocked:build", false},
				{20 * time.Second, "done", false},
				{21 * time.Second, "rex:done:agent", false},
				{30 * time.Second, "rex:done:build", false},
			},
		},
		pipelineScenario{
			name: "claude-question-answered-then-done", agent: "claude", mux: "hc", cwd: "subfolder", thread: threads["claude"],
			note: "Claude asks with AskUserQuestion, the user answers in the terminal (no prompt hook fires), the turn ends.",
			steps: []pipelineStep{
				{-15 * time.Second, "prompt", false},
				{0, "question", true},
				{40 * time.Second, "done", true},
			},
		},
	)
	return out
}

func presenceScenarios() []pipelineScenario {
	thread := "a1431400-0000-4000-8000-000000000001"
	return []pipelineScenario{
		{
			name: "presence-viewed-then-left", agent: "claude", mux: "hc", cwd: "root", thread: thread,
			note: "The phone views t7: the question goes silent. The phone leaves (active:false): the approval is audible.",
			steps: []pipelineStep{
				{-15 * time.Second, "prompt", false},
				{-10 * time.Second, "view", false},
				{0, "question", false},
				{5 * time.Second, "leave", false},
				{10 * time.Second, "approval", false},
			},
		},
		{
			name: "presence-rex-viewed-then-left", agent: "claude", mux: "rex", cwd: "root", thread: thread,
			note: "The phone views the Rex block: the question goes silent. The phone leaves (active:false): the approval is audible.",
			steps: []pipelineStep{
				{-15 * time.Second, "prompt", false},
				{-10 * time.Second, "view", false},
				{0, "question", false},
				{5 * time.Second, "leave", false},
				{10 * time.Second, "approval", false},
			},
		},
		{
			name: "presence-lease-expired", agent: "claude", mux: "hc", cwd: "root", thread: thread,
			note: "The phone views t7 and stops renewing without active:false (suspended): the question 25 s later finds the lease expired and is audible.",
			steps: []pipelineStep{
				{-15 * time.Second, "prompt", false},
				{-10 * time.Second, "view", false},
				{15 * time.Second, "question", false},
			},
		},
	}
}

// pipelineWorld is the fake edge: repo on disk, hc core, tmux, env.
type pipelineWorld struct {
	hc     *fakeHc
	repo   string
	socket string
}

func newPipelineWorld(t *testing.T) *pipelineWorld {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket hc core and ps-based process checks")
	}
	base, err := os.MkdirTemp("/tmp", "pipeline-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	repo := filepath.Join(base, pipelineRepo)
	for _, d := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, "lib")} {
		if err = os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	socket, f := fakeHcCore(t)
	f.mu.Lock()
	f.terminal = hcTerminal{Address: pipelineHcAddress, Name: pipelineHcName, State: "live", CreatedMS: 1763531000000, PID: os.Getpid(),
		Cwd: repo, Labels: map[string]any{"where": "herdr-core / Shinsoku"}}
	f.mu.Unlock()
	oldBinary, oldTmux := runningBinaryDigest, captureTmux
	runningBinaryDigest = func() (string, bool) { return pipelineBinary, true }
	pid := fmt.Sprint(os.Getpid())
	captureTmux = func(_ context.Context, args ...string) (string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "display-message"):
			return strings.Join([]string{"4242", "$1", "@2", pipelineTmuxPane, pid, "shinsoku", "claude"}, "\t") + "\n", nil
		case strings.Contains(joined, "capture-pane"):
			return "pane line 1\npane line 2\n", nil
		}
		return "", fmt.Errorf("unexpected tmux call: %s", joined)
	}
	oldRex := captureRex
	captureRex = (&fakeRex{endpoint: "unix://" + filepath.Join(base, "rex.sock"), childPID: os.Getpid(), label: "shinsoku"}).run
	t.Cleanup(func() { runningBinaryDigest, captureTmux, captureRex = oldBinary, oldTmux, oldRex })
	return &pipelineWorld{repo: repo, socket: socket, hc: f}
}

func (w *pipelineWorld) env(mux string) func(string) string {
	switch mux {
	case "hc":
		return env(map[string]string{"HC_TERMINAL_ID": pipelineHcAddress, "HC_TERMINAL_SOCKET": w.socket, "HC_SESSION": "default"})
	case "tmux":
		return env(map[string]string{"TMUX": "/tmp/tmux-501/default,4242,0", "TMUX_PANE": pipelineTmuxPane})
	case "rex":
		return rexEnv(nil)
	}
	return env(map[string]string{})
}

// hookEvent builds the event exactly as the hook process does.
func (w *pipelineWorld) hookEvent(t *testing.T, s pipelineScenario, step pipelineStep, n int) (agentEvent, string, bool) {
	t.Helper()
	cwd := w.repo
	if step.sub {
		cwd = filepath.Join(w.repo, "lib")
	}
	getenv := w.env(s.mux)
	var e agentEvent
	var ok bool
	var label string
	if s.agent == "agy" {
		h := notifier.AgyHook{Session: s.thread, Cwd: cwd}
		counter := func(v int) *int { return &v }
		switch step.kind {
		case "session-start":
			h.Event, label = "SessionStart", "SessionStart"
		case "prompt", "armed-prompt":
			h.Event, h.Prompt, h.Invocation, h.Steps = "PreInvocation", "fix the build", counter(n+1), counter(n*10)
			if step.kind == "armed-prompt" {
				h.Prompt = "fix the build #notify"
			}
			label = "PreInvocation"
		case "question":
			h.Event, h.Tool, h.Step = "PreToolUse", "ask_question", counter(n*10+1)
			h.Questions = []notifier.Question{{Text: "Which target?", Options: []string{"ios", "android"}}}
			label = "PreToolUse:ask_question"
		case "approval":
			h.Event, h.Tool, h.Step, h.Action, h.Target, h.Reason = "PreToolUse", "ask_permission", counter(n*10+1), "run", "make", "build"
			label = "PreToolUse:ask_permission"
		case "done":
			h.Event, h.HasFullyIdle, h.FullyIdle, h.Termination, h.Execution = "Stop", true, true, "model_stop", counter(n+1)
			label = "Stop:model_stop"
		case "failed":
			h.Event, h.HasFullyIdle, h.FullyIdle, h.Termination, h.Execution = "Stop", true, true, "error", counter(n+1)
			label = "Stop:error"
		}
		e, ok = agentEventFromAgy(h, getenv)
	} else {
		h := notifier.HookInfo{Session: s.thread, Cwd: cwd}
		switch step.kind {
		case "session-start":
			h.Event = "SessionStart"
		case "prompt":
			h.Event, h.Prompt = "UserPromptSubmit", "fix the build"
		case "armed-prompt":
			h.Event, h.Prompt = "UserPromptSubmit", "fix the build #notify"
		case "question":
			h.Event = "PreToolUse"
			h.Tool = map[string]string{"codex": "request_user_input"}[s.agent]
			if h.Tool == "" {
				h.Tool = "AskUserQuestion"
			}
			h.Questions = []notifier.Question{{Text: "Which target?", Options: []string{"ios", "android"}}}
		case "approval":
			if s.agent == "codex" {
				h.Event, h.Tool, h.Command = "PermissionRequest", "Bash", "make build"
			} else {
				h.Event, h.Kind, h.Message = "Notification", "permission_prompt", "Claude needs your permission to use Bash"
			}
		case "done":
			h.Event, h.Reply = "Stop", "Build fixed."
		}
		label = h.Event
		if h.Tool != "" {
			label += ":" + h.Tool
		} else if h.Kind != "" {
			label += ":" + h.Kind
		}
		e, ok = agentEventFromHook(s.agent, h, getenv)
	}
	if ok {
		attachRouteFacts(&e, s.thread, os.Getpid(), getenv)
	}
	return e, label, ok
}

func runPipelineScenario(t *testing.T, w *pipelineWorld, s pipelineScenario) pipelineFixture {
	t.Helper()
	dir := privateTemp(t)
	state, creds := filepath.Join(dir, "state"), filepath.Join(dir, "creds")
	for _, d := range []string{state, creds} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(creds, "phone.json"), e2eCredentialBody(t, pipelineLiveLines), 0600); err != nil {
		t.Fatal(err)
	}
	q, err := openQueue(filepath.Join(state, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.db.Close()
	q.trace = pipelineTrace
	if s.longNames {
		w.hc.mu.Lock()
		saved := w.hc.terminal
		w.hc.terminal.Name = cleanLabel(strings.Repeat("claude-very-long-terminal-name-", 4), hcTitleLimit)
		w.hc.terminal.Labels = map[string]any{"where": strings.Repeat("space-", 13) + " / tab"}
		w.hc.mu.Unlock()
		defer func() { w.hc.mu.Lock(); w.hc.terminal = saved; w.hc.mu.Unlock() }()
	}
	var clock time.Time
	oldPresenceNow := presenceNow
	presenceNow = func() time.Time { return clock }
	defer func() { presenceNow = oldPresenceNow }()
	presence := http.NewServeMux()
	q.registerPresence(presence)
	lastEvent := ""
	h := agentEventsHandler{dir: state, q: q, turns: newTracker(), profiles: func() ([]string, error) { return []string{"phone"}, nil },
		now: func() time.Time { return clock }, wake: func() {}, wakeInventory: func() {}}
	var relay []map[string]any
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		relay = append(relay, body)
		return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(`{"accepted":true}`))}, nil
	})}
	send := deliver(creds, client)
	fx := pipelineFixture{Schema: 1, Scenario: s.name, Agent: s.agent, Mux: s.mux, Cwd: s.cwd, Note: s.note}
	for n, step := range s.steps {
		clock = pipelineEpoch.Add(step.at)
		if step.kind == "view" || step.kind == "leave" {
			rec := httptest.NewRecorder()
			path := "/v1/hc-presence"
			if s.mux == "rex" {
				path = "/v1/rex-presence"
			}
			presence.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(
				`{"profile":"phone","event":"`+lastEvent+`","active":`+strconv.FormatBool(step.kind == "view")+`}`)))
			if rec.Code != 200 {
				t.Fatalf("%s step %d: presence %d %s", s.name, n, rec.Code, rec.Body.String())
			}
			fx.Steps = append(fx.Steps, pipelineStepTrace{At: clock.Format(time.RFC3339), Hook: step.kind, Pushes: []pipelinePushed{}})
			continue
		}
		if strings.HasPrefix(step.kind, "rex:") {
			parts := strings.Split(step.kind, ":")
			block := map[string]string{"agent": testRexBlock, "build": testRexBuildBlock}[parts[2]]
			kind := map[string]string{"blocked": "permission"}[parts[1]]
			app := map[string]string{"agent": "claude", "build": "cargo"}[parts[2]]
			h.rexStatus(context.Background(), rexAppStatusLine(block, app, app, parts[1], kind, "", clock), testRexInstance, clock)
			trace := pipelineStepTrace{At: clock.Format(time.RFC3339), Hook: step.kind, Pushes: []pipelinePushed{}}
			for {
				i, err := q.next(clock.Unix())
				if err != nil {
					break
				}
				relay = relay[:0]
				if err = q.attempt(context.Background(), i, send, clock); err != nil {
					t.Fatal(err)
				}
				trace.Pushes = append(trace.Pushes, openPipelinePush(t, relay[0]))
			}
			fx.Steps = append(fx.Steps, trace)
			continue
		}
		e, label, ok := w.hookEvent(t, s, step, n)
		cwd := "<repo>"
		if step.sub {
			cwd = "<repo>/lib"
		}
		trace := pipelineStepTrace{At: clock.Format(time.RFC3339), Hook: label, Cwd: cwd, Pushes: []pipelinePushed{}}
		if !ok {
			trace.Response = map[string]any{"hook": "ignored"}
			fx.Steps = append(fx.Steps, trace)
			continue
		}
		body, _ := json.Marshal(e)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/agent-events", bytes.NewReader(body)))
		if rec.Code != 200 {
			t.Fatalf("%s step %d: %d %s", s.name, n, rec.Code, rec.Body.String())
		}
		json.Unmarshal(rec.Body.Bytes(), &trace.Response)
		// Drain the queue the way worker() does, at the same instant.
		for {
			i, err := q.next(clock.Unix())
			if err != nil {
				break
			}
			relay = relay[:0]
			if err = q.attempt(context.Background(), i, send, clock); err != nil {
				t.Fatal(err)
			}
			if len(relay) != 1 {
				t.Fatalf("%s step %d: %d relay requests", s.name, n, len(relay))
			}
			pushed := openPipelinePush(t, relay[0])
			lastEvent = pushed.EventID
			trace.Pushes = append(trace.Pushes, pushed)
		}
		fx.Steps = append(fx.Steps, trace)
	}
	return fx
}

func openPipelinePush(t *testing.T, body map[string]any) pipelinePushed {
	t.Helper()
	open := func(field string, into any) bool {
		raw, ok := body[field]
		if !ok {
			return false
		}
		b, _ := json.Marshal(raw)
		var envelope e2eEnvelope
		if err := json.Unmarshal(b, &envelope); err != nil {
			t.Fatal(err)
		}
		plain, err := e2eOpen(vectorKey(t, "phone"), envelope, e2eHostRef("phone"))
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(plain, into); err != nil {
			t.Fatal(err)
		}
		return true
	}
	p := pipelinePushed{EventID: fmt.Sprint(body["eventId"]), Status: fmt.Sprint(body["status"]), Category: fmt.Sprint(body["category"])}
	p.Silent, _ = body["silent"].(bool)
	if !open("e2e", &p.Details) {
		t.Fatalf("no sealed details: %v", body)
	}
	var live taskContext
	if open("routeE2E", &live) {
		p.LiveRoute = &live
	}
	return p
}

func pipelineFixtures(t *testing.T) map[string]pipelineFixture {
	t.Helper()
	w := newPipelineWorld(t)
	out := map[string]pipelineFixture{}
	for _, s := range pipelineScenarios() {
		out[s.name] = runPipelineScenario(t, w, s)
	}
	return out
}

// The fixtures are the contract the App's timeline harness replays: any change
// in what a scenario delivers fails here until it is regenerated on purpose.
func TestPipelineFixtures(t *testing.T) {
	fixtures := pipelineFixtures(t)
	dir := filepath.Join("testdata", "pipeline")
	if *updatePipeline {
		os.MkdirAll(dir, 0755)
		old, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, p := range old {
			os.Remove(p)
		}
	}
	for name, fx := range fixtures {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(fx); err != nil {
			t.Fatal(err)
		}
		got := buf.Bytes()
		path := filepath.Join(dir, name+".json")
		if *updatePipeline {
			if err := os.WriteFile(path, got, 0644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: missing fixture (run with -update-pipeline)", name)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: pipeline output drifted from %s (run with -update-pipeline if intended)", name, path)
		}
	}
	if !*updatePipeline {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		if len(files) != len(fixtures) {
			t.Errorf("%d fixture files for %d scenarios", len(files), len(fixtures))
		}
	}
}

// pipelineDocs is the generated fixtures as the App reads them: plain JSON.
func pipelineDocs(t *testing.T) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for name, fx := range pipelineFixtures(t) {
		raw, _ := json.Marshal(fx)
		var doc map[string]any
		json.Unmarshal(raw, &doc)
		out[name] = doc
	}
	return out
}

type pipelinePushDoc struct {
	step                 int
	category, eventID    string
	details, route, live map[string]any
}

func pipelinePushes(doc map[string]any) []pipelinePushDoc {
	var out []pipelinePushDoc
	for n, s := range doc["steps"].([]any) {
		for _, p := range s.(map[string]any)["pushes"].([]any) {
			p := p.(map[string]any)
			d := p["details"].(map[string]any)
			route, _ := d["route"].(map[string]any)
			live, _ := p["liveActivityRoute"].(map[string]any)
			out = append(out, pipelinePushDoc{step: n, category: d["category"].(string), eventID: p["eventId"].(string), details: d, route: route, live: live})
		}
	}
	return out
}

// D11: any agent in hc has a route on every push (and in tmux on questions),
// the same in the alert and the Live Activity, keyed by the agent session the
// details carry. The route is the event's own and names the reporting pane.
func pipelineRouteRule(t *testing.T, name, mux string, p pipelinePushDoc) {
	t.Helper()
	want := mux == "hc" || mux == "rex" || (mux == "tmux" && p.category == "question")
	if !want {
		return
	}
	if p.route == nil || p.live == nil {
		t.Errorf("%s: %s push has no route (alert %v, Live Activity %v)", name, p.category, p.route != nil, p.live != nil)
		return
	}
	window := map[string]string{"hc": pipelineHcAddress, "tmux": "claude", "rex": testRexBlock}[mux]
	if p.route["agent"] == "rex" {
		window = testRexBuildBlock
	}
	if p.route["multiplexer"] != mux || p.route["window"] != window || p.route["route"] != p.eventID {
		t.Errorf("%s: %s route names the wrong pane: %v", name, p.category, p.route)
	}
	// The App keys a row by sessionKey(route.agent, route.thread): it must be
	// the details.session of the same push, in both envelopes.
	for _, r := range []map[string]any{p.route, p.live} {
		agent, _ := r["agent"].(string)
		thread, _ := r["thread"].(string)
		if sessionKey(agent, thread) != p.details["session"] {
			t.Errorf("%s: %s route derives session %s, details.session %v", name, p.category, sessionKey(agent, thread), p.details["session"])
		}
	}
	if p.live["window"] != p.route["window"] {
		t.Errorf("%s: %s Live Activity window %v, alert window %v", name, p.category, p.live["window"], p.route["window"])
	}
	if mux == "hc" && p.details["agent"] != "codex" && !strings.HasPrefix(name, "long-names") && p.route["title"] != pipelineHcName {
		t.Errorf("%s: %s route title %v, want the hc terminal name", name, p.category, p.route["title"])
	}
}

func TestPipelineEveryAgentHasARoute(t *testing.T) {
	for name, doc := range pipelineDocs(t) {
		for _, p := range pipelinePushes(doc) {
			pipelineRouteRule(t, name, doc["mux"].(string), p)
		}
	}
}

// The project is the session's: the git top-level, whatever the agent's cwd.
func TestPipelineProjectIsStable(t *testing.T) {
	for name, doc := range pipelineDocs(t) {
		for _, p := range pipelinePushes(doc) {
			if p.details["agent"] != "rex" && p.details["project"] != pipelineRepo {
				t.Errorf("%s: %s project %v, want %s", name, p.category, p.details["project"], pipelineRepo)
			}
		}
	}
}

// Named cases (plan P1): these failed on main before the P3 fix.
func TestPipelineNamedCases(t *testing.T) {
	docs := pipelineDocs(t)
	t.Run("claude-question-in-subfolder", func(t *testing.T) {
		ps := pipelinePushes(docs["claude-question-in-subfolder"])
		q := ps[len(ps)-1]
		if q.category != "question" || q.details["project"] != pipelineRepo {
			t.Errorf("question push: %v", q.details)
		}
		pipelineRouteRule(t, "claude-question-in-subfolder", "hc", q)
	})
	t.Run("claude-rex-question", func(t *testing.T) {
		for _, p := range pipelinePushes(docs["claude-rex-question"]) {
			pipelineRouteRule(t, "claude-rex-question", "rex", p)
			id, _ := p.route["rex"].(map[string]any)
			if id["instance"] != testRexInstance || id["session"] != testRexSession || id["block"] != testRexBlock || p.route["session"] != "shinsoku" {
				t.Errorf("%s alert route %v", p.category, p.route)
			}
			if p.live["rex"] != nil || p.live["window"] != testRexBlock {
				t.Errorf("%s Live Activity route %v", p.category, p.live)
			}
		}
	})
	t.Run("rex-status-claude-and-build", func(t *testing.T) {
		var got []string
		for _, p := range pipelinePushes(docs["rex-status-claude-and-build"]) {
			got = append(got, p.category+":"+fmt.Sprint(p.details["agent"]))
		}
		want := "task_started:claude task_started:rex question:claude approval_required:rex task_complete:claude task_complete:rex"
		if strings.Join(got, " ") != want {
			t.Errorf("pushes %v, want %s", got, want)
		}
	})
	t.Run("claude-question-answered-then-done", func(t *testing.T) {
		ps := pipelinePushes(docs["claude-question-answered-then-done"])
		if last := ps[len(ps)-1]; last.category != "task_complete" {
			t.Errorf("Stop after an answered question decided %s, want task_complete", last.category)
		}
	})
	t.Run("needs-you-then-done", func(t *testing.T) {
		ps := pipelinePushes(docs["needs-you-then-done"])
		last := ps[len(ps)-1]
		if last.category != "task_complete" {
			t.Errorf("last push %s, want task_complete", last.category)
		}
		// Every push of the session names the same session and pane, so the Done
		// replaces the Needs you whichever key the App uses.
		for _, p := range ps {
			pipelineRouteRule(t, "needs-you-then-done", "hc", p)
			if p.route != nil && last.route != nil && (p.route["thread"] != last.route["thread"] || p.route["window"] != last.route["window"]) {
				t.Errorf("%s route %v differs from the Done route %v", p.category, p.route, last.route)
			}
			if p.details["project"] != last.details["project"] {
				t.Errorf("%s project %v, Done project %v", p.category, p.details["project"], last.details["project"])
			}
		}
	})
}

// The App derives a push's details.session from a route's agent + thread:
// hex(sha256("shinphony-session-v1\x00" + agent + "\x00" + thread))[:32].
// testdata/session_keys.json pins the formula for both sides.
func TestSessionKeyFormula(t *testing.T) {
	type row struct {
		Agent   string `json:"agent"`
		Thread  string `json:"thread"`
		Session string `json:"session"`
	}
	var rows []row
	for _, c := range []struct{ agent, thread string }{
		{"claude", "a1431400-0000-4000-8000-000000000001"}, {"dsh", "d5400000-0000-4000-8000-000000000002"},
		{"codex", "c0de0000-0000-4000-8000-000000000003"}, {"agy", "a9900000-0000-4000-8000-000000000004"},
		{"claude", "c1"}, {"codex", "019a8f3e-1c2b-7d4e-9f00-abcdefabcdef"}, {"agy", "A_b-9"},
	} {
		rows = append(rows, row{c.agent, c.thread, sessionKey(c.agent, c.thread)})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.Encode(map[string]any{
		"formula": `lowercase hex of sha256(utf8("shinphony-session-v1" NUL agent NUL thread)), first 32 hex chars; NUL is one 0x00 byte`,
		"keys":    rows,
	})
	path := filepath.Join("testdata", "session_keys.json")
	if *updatePipeline {
		if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(want, buf.Bytes()) {
		t.Fatalf("%s drifted (run with -update-pipeline if intended): %v", path, err)
	}
}

// The project is the git top-level (a .git directory or a worktree's .git
// file), else the folder itself; the home directory is never a project.
func TestProjectName(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(base, "home")
	t.Setenv("HOME", home)
	repo := filepath.Join(home, "repos", "Shinsoku")
	worktree := filepath.Join(home, "repos", "Shinsoku-wt")
	for _, d := range []string{filepath.Join(home, ".git"), filepath.Join(repo, ".git"), filepath.Join(repo, "lib", "src"), filepath.Join(worktree, "lib"), filepath.Join(home, "notes", "x")} {
		os.MkdirAll(d, 0700)
	}
	os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: ../Shinsoku/.git/worktrees/wt\n"), 0600)
	for cwd, want := range map[string]string{
		repo:                              "Shinsoku",
		filepath.Join(repo, "lib", "src"): "Shinsoku",
		filepath.Join(worktree, "lib"):    "Shinsoku-wt",
		filepath.Join(home, "notes", "x"): "x",
		home:                              "home",
		"/":                               "",
		"":                                "",
	} {
		if got := projectName(cwd); got != want {
			t.Errorf("projectName(%q) = %q, want %q", cwd, got, want)
		}
	}
}

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"net.potafree/shinphony/hook/internal/notifier"
)

// Lab finding A: an answer typed in Claude's terminal (a question picked, a
// permission allowed) reaches the phone as a silent task_started for the
// session within the turn, from that tool's PostToolUse; an ordinary tool
// call costs the hook one stat and sends nothing.
func TestClaudeAnswerInTheTerminalSendsResume(t *testing.T) {
	dir := t.TempDir()
	tr := newTracker()
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	get := env(map[string]string{})
	post := func(raw string) (agentEvent, decision, bool) {
		h, ok := notifier.ParseHook([]byte(raw))
		if !ok {
			t.Fatalf("unparsed %s", raw)
		}
		e, ok := agentEventFromHook("claude", h, get)
		if !ok {
			return e, decision{}, false
		}
		now = now.Add(time.Second)
		d := tr.decide(e, settings{RateLimitPerMinute: 1000}, now)
		markWaiting(dir, e, d)
		return e, d, true
	}
	const session = `"session_id":"s-1","cwd":"/tmp/repo"`
	skip := func(raw string) bool { return skipToolHook("claude", dir, []byte(raw)) }
	ordinary := `{"hook_event_name":"PostToolUse",` + session + `,"tool_name":"Read","tool_input":{"file_path":"a"}}`

	post(`{"hook_event_name":"UserPromptSubmit",` + session + `,"prompt":"pick a colour"}`)
	if !skip(ordinary) {
		t.Fatal("an ordinary tool call before any ask is sent to the daemon")
	}
	_, d, _ := post(`{"hook_event_name":"PreToolUse",` + session + `,"tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Which colour?","options":[{"label":"Red"},{"label":"Blue"}]}]}}`)
	if d.Details == nil || d.Details.Category != "question" {
		t.Fatalf("question: %+v", d)
	}
	answered := `{"hook_event_name":"PostToolUse",` + session + `,"tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Which colour?","options":[{"label":"Red"},{"label":"Blue"}]}]},"tool_response":{"answers":{"Which colour?":"Red"}}}`
	if skip(answered) {
		t.Fatal("the answer's PostToolUse is skipped while the session waits")
	}
	_, d, _ = post(answered)
	if d.Status == "" || d.Details.Category != "task_started" || d.Details.Visibility != "silent" || d.Details.Title != "Answered: Which colour?" {
		t.Fatalf("answer: %+v %+v", d, d.Details)
	}
	if !skip(ordinary) {
		t.Fatal("after the answer, ordinary tool calls are sent again")
	}
	// A permission allowed in the terminal: the tool's own PostToolUse.
	post(`{"hook_event_name":"Notification",` + session + `,"notification_type":"permission_prompt","message":"Claude needs your permission to use Bash"}`)
	allowed := `{"hook_event_name":"PostToolUse",` + session + `,"tool_name":"Bash","tool_input":{"command":"touch a"}}`
	if skip(allowed) {
		t.Fatal("the allowed tool's PostToolUse is skipped")
	}
	_, d, _ = post(allowed)
	if d.Status == "" || d.Details.Category != "task_started" || d.Details.Title != "Allowed Bash" {
		t.Fatalf("allowed: %+v %+v", d, d.Details)
	}
	// A stale marker (daemon restarted): the daemon still says no.
	os.MkdirAll(filepath.Join(dir, waitingDir), 0700)
	os.WriteFile(filepath.Join(dir, waitingDir, sessionKey("claude", "s-1")), nil, 0600)
	if _, d, _ = post(ordinary); d.Status != "" || d.Reason != "not_waiting" {
		t.Fatalf("not waiting: %+v", d)
	}
	// A prompt that merely names the event is never skipped.
	if skip(`{"hook_event_name":"UserPromptSubmit",` + session + `,"prompt":"what is PostToolUse?"}`) {
		t.Fatal("a prompt naming PostToolUse is skipped")
	}
}

// A marker left by a daemon that crashed or restarted is gone once the
// daemon starts again (the tracker that set it is gone too).
func TestDaemonStartClearsStaleWaitingMarkers(t *testing.T) {
	dir := privateTemp(t)
	os.MkdirAll(filepath.Join(dir, waitingDir), 0700)
	stale := filepath.Join(dir, waitingDir, sessionKey("claude", "s-old"))
	os.WriteFile(stale, nil, 0600)
	if !sessionWaiting(dir, "claude", "s-old") {
		t.Fatal("setup")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, dir, func(context.Context, Event) result { return result{Code: "accepted"} }) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := dialLocal(context.Background(), dir)
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Fatalf("the stale marker survived a daemon start: %v", err)
	}
	if skipToolHook("claude", dir, []byte(`{"hook_event_name":"PostToolUse","session_id":"s-old","tool_name":"Read"}`)) == false {
		t.Fatal("a PostToolUse of the old session is still sent")
	}
}

// codexWaitLab drives codex hook payloads (the shapes codex 0.169 sent in
// the lab) through the hook-side gate, the mapping, the tracker and the marker.
type codexWaitLab struct {
	t   *testing.T
	dir string
	tr  *tracker
	now time.Time
}

const codexThread = "01a1f90e-420f-72f3-8042-c922f6735045"

func newCodexWaitLab(t *testing.T) *codexWaitLab {
	return &codexWaitLab{t: t, dir: t.TempDir(), tr: newTracker(), now: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)}
}

// hook is one payload of turn "turn-1": its event and the rest of its fields.
func (l *codexWaitLab) hook(event, rest string) string {
	s := `{"hook_event_name":"` + event + `","session_id":"` + codexThread + `","turn_id":"turn-1","cwd":"/tmp/repo"`
	if rest != "" {
		s += "," + rest
	}
	return s + "}"
}

func (l *codexWaitLab) skip(raw string) bool { return skipToolHook("codex", l.dir, []byte(raw)) }
func (l *codexWaitLab) marked() bool         { return sessionWaiting(l.dir, "codex", codexThread) }

// post is what reaches the daemon (after the hook-side gate) and its decision.
func (l *codexWaitLab) post(raw string) decision {
	l.t.Helper()
	if l.skip(raw) {
		return decision{Reason: "hook_skipped"}
	}
	h, ok := notifier.ParseHook([]byte(raw))
	if !ok {
		l.t.Fatalf("unparsed %s", raw)
	}
	e, ok := agentEventFromHook("codex", h, env(map[string]string{}))
	if !ok {
		return decision{Reason: "not_an_event"}
	}
	l.now = l.now.Add(time.Second)
	d := l.tr.decide(e, settings{RateLimitPerMinute: 1000}, l.now)
	markWaiting(l.dir, e, d)
	return d
}

func category(d decision) string {
	if d.Details == nil {
		return "-" + d.Reason
	}
	return d.Details.Category
}

const (
	codexQuestions = `"tool_input":{"questions":[{"header":"Button","id":"button_color","question":"Which color should the button be?","options":[{"label":"Red","description":"r"},{"label":"Blue","description":"b"}]}]}`
	codexAnswer    = `"tool_response":"{\"answers\":{\"button_color\":{\"answers\":[\"Red\"]}}}"`
)

func codexBash(id, command string) string {
	return `"tool_name":"Bash","tool_use_id":"` + id + `","tool_input":{"command":"` + command + `"}`
}

// G1 (round 04): codex's answer in the terminal. codex 0.169 fires
// PostToolUse for request_user_input once the user picked an answer (same
// tool_use_id as the ask), and PostToolUse of the approved call once it ran
// (its PermissionRequest carries no tool_use_id: the same turn, tool and
// command). Either ends the wait as a silent task_started, and the Stop that
// follows is the turn ending: task_complete, not a stale question.
func TestCodexAnswerInTheTerminalSendsResume(t *testing.T) {
	l := newCodexWaitLab(t)
	ask := l.hook("PreToolUse", `"tool_name":"request_user_input","tool_use_id":"call_q1",`+codexQuestions)
	answered := l.hook("PostToolUse", `"tool_name":"request_user_input","tool_use_id":"call_q1",`+codexQuestions+`,`+codexAnswer)
	ordinary := l.hook("PostToolUse", codexBash("exec-ls", "ls")+`,"tool_response":"a"`)
	stop := l.hook("Stop", `"stop_hook_active":false,"last_assistant_message":"done"`)

	l.post(l.hook("UserPromptSubmit", `"prompt":"pick a colour"`))
	if !l.skip(ordinary) {
		t.Fatal("an ordinary tool call before any ask is sent to the daemon")
	}
	if l.skip(ask) {
		t.Fatal("the question's PreToolUse is skipped")
	}
	if d := l.post(ask); category(d) != "question" || !l.marked() {
		t.Fatalf("question: %s marked=%v", category(d), l.marked())
	}
	if l.skip(answered) {
		t.Fatal("the answer's PostToolUse is skipped while the session waits")
	}
	if d := l.post(answered); d.Status == "" || d.Details.Category != "task_started" || d.Details.Visibility != "silent" || d.Details.Title != "Answered: Which color should the button be?" {
		t.Fatalf("answer: %+v %+v", d, d.Details)
	}
	if l.marked() || !l.skip(ordinary) {
		t.Fatal("after the answer, ordinary tool calls are sent again")
	}
	if d := l.post(stop); category(d) != "task_complete" {
		t.Fatalf("stop after the answer: %s", category(d))
	}

	// A permission allowed in the pane: the approved call's own PostToolUse.
	l.post(l.hook("UserPromptSubmit", `"prompt":"touch it"`))
	l.post(l.hook("PermissionRequest", `"tool_name":"Bash","tool_input":{"command":"touch ../approved.txt","description":"May I?"}`))
	allowed := l.hook("PostToolUse", codexBash("exec-touch", "touch ../approved.txt")+`,"tool_response":""`)
	if l.skip(allowed) {
		t.Fatal("the allowed call's PostToolUse is skipped")
	}
	if d := l.post(allowed); d.Status == "" || d.Details.Category != "task_started" || d.Details.Title != "Allowed Bash" {
		t.Fatalf("allowed: %+v %+v", d, d.Details)
	}
	if d := l.post(stop); category(d) != "task_complete" {
		t.Fatalf("stop after the approval: %s", category(d))
	}

	// An async question returns at once (the answer is the next prompt): its
	// PostToolUse is no answer, and the Stop keeps the question.
	l.post(l.hook("UserPromptSubmit", `"prompt":"ask me later"`))
	async := `"tool_name":"request_user_input_async","tool_use_id":"call_a1","tool_input":{"questions":[{"title":"Ship it?","options":["Yes","No"]}]}`
	l.post(l.hook("PreToolUse", async))
	if !l.skip(l.hook("PostToolUse", async+`,"tool_response":"queued"`)) {
		t.Fatal("an async question's PostToolUse ends the wait")
	}
	if d := l.post(stop); category(d) != "question" || !l.marked() {
		t.Fatalf("stop after an async question: %s marked=%v", category(d), l.marked())
	}
}

// Astra, review of #17: a missed ask is worse than a stale ask. A wait ends
// only on an event tied to the asked call; a parallel call's tool events
// (another tool_use_id, another command) leave it waiting.
func TestCodexOtherCallsDoNotEndTheWait(t *testing.T) {
	l := newCodexWaitLab(t)
	l.post(l.hook("UserPromptSubmit", `"prompt":"touch it"`))
	if d := l.post(l.hook("PermissionRequest", `"tool_name":"Bash","tool_input":{"command":"touch ../approved.txt","description":"May I?"}`)); category(d) != "approval_required" {
		t.Fatalf("approval: %s", category(d))
	}
	for _, other := range []string{
		l.hook("PreToolUse", codexBash("exec-ls", "ls")),
		l.hook("PostToolUse", codexBash("exec-ls", "ls")+`,"tool_response":"a"`),
		l.hook("PostToolUse", `"tool_name":"apply_patch","tool_use_id":"call_p","tool_input":{"path":"a.go"},"tool_response":"ok"`),
		// The same command in another turn is another call.
		strings.Replace(l.hook("PostToolUse", codexBash("exec-old", "touch ../approved.txt")+`,"tool_response":""`), `"turn-1"`, `"turn-0"`, 1),
	} {
		if d := l.post(other); d.Status != "" {
			t.Fatalf("a parallel call ended the approval wait: %s -> %s", other, category(d))
		}
		if !l.marked() {
			t.Fatalf("a parallel call removed the marker: %s", other)
		}
	}
	if d := l.post(l.hook("PostToolUse", codexBash("exec-touch", "touch ../approved.txt")+`,"tool_response":""`)); category(d) != "task_started" || l.marked() {
		t.Fatalf("the approved call: %s marked=%v", category(d), l.marked())
	}

	// A question: only request_user_input's PostToolUse with the ask's id.
	l.post(l.hook("PreToolUse", `"tool_name":"request_user_input","tool_use_id":"call_q1",`+codexQuestions))
	for _, other := range []string{
		l.hook("PostToolUse", codexBash("exec-ls", "ls")+`,"tool_response":"a"`),
		l.hook("PostToolUse", `"tool_name":"request_user_input","tool_use_id":"call_q0",`+codexQuestions+`,`+codexAnswer),
		l.hook("PostToolUse", `"tool_name":"request_user_input",`+codexQuestions+`,`+codexAnswer),
	} {
		if d := l.post(other); d.Status != "" || !l.marked() {
			t.Fatalf("another call ended the question wait: %s -> %s", other, category(d))
		}
	}
	if d := l.post(l.hook("PostToolUse", `"tool_name":"request_user_input","tool_use_id":"call_q1",`+codexQuestions+`,`+codexAnswer)); category(d) != "task_started" {
		t.Fatalf("the answer: %s", category(d))
	}
}

// A denied approval (lab, round 04: codex 0.169's only "No" is Esc, which
// cancels the call and the turn with no further hook): no event is tied to
// the call, so the wait stays until a prompt, Stop or session end. A Stop
// after it is the turn ending, never a question.
func TestCodexDeniedApproval(t *testing.T) {
	l := newCodexWaitLab(t)
	permission := l.hook("PermissionRequest", `"tool_name":"Bash","tool_input":{"command":"touch ../approved.txt","description":"May I?"}`)
	stop := l.hook("Stop", `"stop_hook_active":false,"last_assistant_message":"denied"`)
	l.post(l.hook("UserPromptSubmit", `"prompt":"touch it"`))
	l.post(permission)
	// The turn goes on after the denial: other calls keep the wait.
	if d := l.post(l.hook("PostToolUse", codexBash("exec-perl", `perl -e \"sleep 10\"`)+`,"tool_response":""`)); d.Status != "" || !l.marked() {
		t.Fatalf("a later call ended the denied wait: %s", category(d))
	}
	if d := l.post(stop); category(d) != "task_complete" || l.marked() {
		t.Fatalf("stop after a denial: %s marked=%v", category(d), l.marked())
	}
	// Denied, then the user types the next prompt: the wait ends there.
	l.post(permission)
	if d := l.post(l.hook("UserPromptSubmit", `"prompt":"never mind"`)); category(d) != "task_started" || l.marked() {
		t.Fatalf("prompt after a denial: %s marked=%v", category(d), l.marked())
	}
	// Denied, then the session ends.
	l.post(permission)
	if l.post(l.hook("SessionEnd", `"reason":"other"`)); l.marked() {
		t.Fatal("session end kept the marker")
	}
}

// A codex Stop that follows the ask with nothing after it (codex without
// the in-turn question ends the turn on the question): unknown is not
// "done", the question stays.
func TestCodexStopWithoutContinuationStaysQuestion(t *testing.T) {
	dir := t.TempDir()
	tr := newTracker()
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	session := `"session_id":"s-2","cwd":"/tmp/repo"`
	var d decision
	for _, raw := range []string{
		`{"hook_event_name":"UserPromptSubmit",` + session + `,"prompt":"pick a colour"}`,
		`{"hook_event_name":"PreToolUse",` + session + `,"tool_name":"request_user_input","tool_input":{"questions":[{"question":"Which colour?","options":[{"label":"Red"}]}]}}`,
		`{"hook_event_name":"Stop",` + session + `,"stop_hook_active":false,"last_assistant_message":"Which colour?"}`,
	} {
		h, _ := notifier.ParseHook([]byte(raw))
		e, ok := agentEventFromHook("codex", h, env(map[string]string{}))
		if !ok {
			t.Fatal(raw)
		}
		now = now.Add(time.Second)
		d = tr.decide(e, settings{RateLimitPerMinute: 1000}, now)
		markWaiting(dir, e, d)
	}
	if d.Details == nil || d.Details.Category != "question" || d.Details.Title != "Which colour?" {
		t.Fatalf("stop: %+v", d.Details)
	}
	if !sessionWaiting(dir, "codex", "s-2") {
		t.Fatal("the question still waits: its marker is gone")
	}
}

// The answer in the terminal also ends a wait in a later turn of the same
// session: a new prompt starts a new turn, so the previous turn's Stop no
// longer makes the answer stale.
func TestClaudeAnswerInALaterTurnSendsResume(t *testing.T) {
	dir := t.TempDir()
	tr := newTracker()
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	session := `"session_id":"s-3","cwd":"/tmp/repo"`
	var d decision
	for _, raw := range []string{
		`{"hook_event_name":"UserPromptSubmit",` + session + `,"prompt":"first"}`,
		`{"hook_event_name":"Stop",` + session + `,"stop_hook_active":false,"last_assistant_message":"ok"}`,
		`{"hook_event_name":"UserPromptSubmit",` + session + `,"prompt":"second"}`,
		`{"hook_event_name":"Notification",` + session + `,"notification_type":"permission_prompt","message":"Claude needs your permission to use Bash"}`,
		`{"hook_event_name":"PostToolUse",` + session + `,"tool_name":"Bash","tool_input":{"command":"touch a"}}`,
	} {
		h, _ := notifier.ParseHook([]byte(raw))
		e, ok := agentEventFromHook("claude", h, env(map[string]string{}))
		if !ok {
			t.Fatal(raw)
		}
		now = now.Add(time.Second)
		d = tr.decide(e, settings{RateLimitPerMinute: 1000}, now)
		markWaiting(dir, e, d)
	}
	if d.Status == "" || d.Details.Category != "task_started" || d.Details.Title != "Allowed Bash" {
		t.Fatalf("second turn's answer: %+v %+v", d, d.Details)
	}
}

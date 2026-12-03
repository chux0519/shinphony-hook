package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// An answer given in the agent's terminal (lab finding A, iter-20261120-p3-lab):
// a question picked or a permission allowed in the pane fires no prompt hook,
// only the tool hooks around it. Those are installed for every tool (any tool
// can ask), so the hook must stay cheap for ordinary calls: the daemon marks a
// session as waiting (<state>/waiting/<session>) when it decides a question or
// approval, and clears it when the session moves on. The hook process stats
// the marker and returns at once, with no IPC, when it is absent. A stale
// marker only costs one traced decision.not_waiting.

const waitingDir = "waiting"

// waitingAgents: the agents whose answer in the terminal arrives as a tool
// hook gated by the marker.
var waitingAgents = map[string]bool{"claude": true, "codex": true}

// markWaiting keeps the marker in step with the tracker's decision.
func markWaiting(dir string, e agentEvent, d decision) {
	if !waitingAgents[e.Agent] || !identifier.MatchString(e.Session) {
		return
	}
	path := filepath.Join(dir, waitingDir, e.Session)
	switch {
	case d.Status != "" && d.Details != nil && (d.Details.Category == "question" || d.Details.Category == "approval_required"):
		if os.MkdirAll(filepath.Join(dir, waitingDir), 0700) == nil {
			os.WriteFile(path, nil, 0600)
		}
	case e.Kind == "resume" && d.Reason == "other_call":
		// Another call's tool event: the asked call still waits.
	case e.Kind == "resume" || e.Kind == "prompt" || e.Kind == "stop" || e.Kind == "session_end":
		os.Remove(path)
	}
}

// skipToolHook: the payload is a tool hook of agent that can only matter as
// the end of a wait, and its session is not marked waiting in the managed
// binary's state dir (send nothing). Any other payload is never skipped here.
//   - claude: PostToolUse (every tool).
//   - codex: PostToolUse (every tool); the daemon then ends the wait only
//     for the asked call (codexCall). PostToolUse of request_user_input_async
//     is always skipped: that tool returns at once and its answer comes as
//     the next prompt, so it never ends a wait.
func skipToolHook(agent, stateDir string, raw []byte) bool {
	var p struct {
		Event   string `json:"hook_event_name"`
		Session string `json:"session_id"`
		Tool    string `json:"tool_name"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return false
	}
	switch {
	case agent == "claude" && p.Event == "PostToolUse":
	case agent == "codex" && p.Event == "PostToolUse":
		if p.Tool == "request_user_input_async" {
			return true
		}
	default:
		return false
	}
	return p.Session == "" || !sessionWaiting(stateDir, agent, p.Session)
}

func sessionWaiting(stateDir, agent, session string) bool {
	key := sessionKey(agent, session)
	st, err := os.Lstat(filepath.Join(stateDir, waitingDir, key))
	return err == nil && st.Mode().IsRegular()
}

// clearWaiting removes every waiting marker when the daemon starts: the
// tracker that set them lived in memory, so after a crash or restart none of
// them is known to be waiting any more. (While the daemon runs, a session's
// next prompt, resume, stop or end removes its marker.)
func clearWaiting(dir string) {
	os.RemoveAll(filepath.Join(dir, waitingDir))
}

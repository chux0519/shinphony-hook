package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	rexBlockRE    = regexp.MustCompile(`^block:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	rexSessionRE  = regexp.MustCompile(`^session:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	rexInstanceRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

type rexRoute struct {
	Instance string `json:"instance"`
	Session  string `json:"session"`
	Block    string `json:"block"`
}

func (r *rexRoute) valid() bool {
	return r != nil && rexInstanceRE.MatchString(r.Instance) && rexSessionRE.MatchString(r.Session) && rexBlockRE.MatchString(r.Block)
}

var rexOnWindows = runtime.GOOS == "windows"

var rexPipeNameRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

func rexEndpointSocket(endpoint string) (string, bool) {
	if rexOnWindows {
		name, ok := strings.CutPrefix(endpoint, "npipe:////./pipe/")
		if !ok || !rexPipeNameRE.MatchString(name) || strings.Contains(name, "..") {
			return "", false
		}
		return `\\.\pipe\` + name, true
	}
	socket, ok := strings.CutPrefix(endpoint, "unix://")
	if !ok || !strings.HasPrefix(socket, "/") || len(socket) > 1024 {
		return "", false
	}
	return socket, true
}

func rexExecutable() string {
	p, _ := rexLocate()
	return p
}

func rexLocate() (string, string) {
	if p, err := exec.LookPath("rex"); err == nil {
		return p, "path"
	}
	home, _ := os.UserHomeDir()
	candidates := []string{filepath.Join(home, ".local", "bin", "rex"), "/usr/local/bin/rex", "/opt/homebrew/bin/rex"}
	if rexOnWindows {
		candidates = nil
		if dir := os.Getenv("ProgramFiles"); filepath.IsAbs(dir) {
			candidates = []string{filepath.Join(dir, "Rex Server", "rex.exe")}
		}
	}
	for _, p := range candidates {
		if i, e := os.Stat(p); e == nil && !i.IsDir() {
			if rexOnWindows {
				return p, "program_files"
			}
			return p, "fallback"
		}
	}
	return "rex", "default"
}

type rexExit struct {
	code   int
	stderr string
}

func (e *rexExit) Error() string { return "rex exited " + strconv.Itoa(e.code) }

func rexExitError(err error, stderr *cappedBuffer) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return &rexExit{code: exit.ExitCode(), stderr: stderr.String()}
	}
	return err
}

var (
	errRexBadReply    = errors.New("rex_bad_reply")
	errRexBadEndpoint = errors.New("rex_bad_endpoint")
)

func rexFailure(ctx context.Context, err error) map[string]any {
	data := map[string]any{}
	var exit *rexExit
	var errno syscall.Errno
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		data["cause"] = "timeout"
	case errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
		data["cause"] = "not_found"
	case errors.Is(err, errRexBadReply):
		data["cause"] = "bad_reply"
	case errors.Is(err, errRexBadEndpoint):
		data["cause"] = "bad_endpoint"
	case errors.As(err, &exit):
		low := strings.ToLower(exit.stderr)
		switch {
		case strings.Contains(low, "not running"):
			data["cause"] = "not_running"
		case strings.Contains(low, "access is denied") || strings.Contains(low, "permission denied"):
			data["cause"] = "access_denied"
		case exit.code == 0:
			data["cause"] = "ended"
		default:
			data["cause"] = "exit"
			data["exitCode"] = exit.code
		}
	case errors.As(err, &errno):
		data["cause"] = "start_failed"
		data["errno"] = int(errno)
	default:
		data["cause"] = "start_failed"
	}
	return data
}

func rexCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, rexExecutable(), args...)
	noConsoleWindow(cmd)
	return cmd
}

func rexOutput(ctx context.Context, args ...string) (string, error) {
	cmd := rexCommand(ctx, args...)
	out, stderr := &cappedBuffer{limit: 1 << 20}, &cappedBuffer{limit: 4096}
	cmd.Stdout, cmd.Stderr = out, stderr
	cmd.WaitDelay = 100 * time.Millisecond
	err := cmd.Run()
	return out.String(), rexExitError(err, stderr)
}

var captureRex = rexOutput

func rexCall(ctx context.Context, args ...string) (string, error) {
	return captureRex(ctx, append([]string{"--autostart=false"}, args...)...)
}

type rexServerStatus struct {
	Endpoint   string `json:"endpoint"`
	PID        int    `json:"pid"`
	InstanceID string `json:"instance_id"`
}

func rexStatus(ctx context.Context) (rexServerStatus, bool) {
	st, err := rexProbe(ctx)
	return st, err == nil
}

func rexProbe(ctx context.Context) (rexServerStatus, error) {
	var st rexServerStatus
	raw, err := rexCall(ctx, "server", "status", "--json")
	if err != nil {
		return st, err
	}
	if json.Unmarshal([]byte(raw), &st) != nil || !rexInstanceRE.MatchString(st.InstanceID) {
		return st, errRexBadReply
	}
	if _, ok := rexEndpointSocket(st.Endpoint); !ok {
		return st, errRexBadEndpoint
	}
	return st, nil
}

func rexBlockProgram(ctx context.Context, block string) int {
	raw, err := rexCall(ctx, "block", "call", "-b", block, "process")
	if err != nil {
		return 0
	}
	var p struct {
		Child struct {
			PID int `json:"pid"`
		} `json:"child"`
	}
	if json.Unmarshal([]byte(raw), &p) != nil || p.Child.PID <= 1 {
		return 0
	}
	return p.Child.PID
}

func captureRexWhy(ctx context.Context, s *hookSource, event string) (*localSnapshot, string) {
	if !rexBlockRE.MatchString(s.RexBlock) {
		return nil, "route.rex_invalid_block"
	}
	st, ok := rexStatus(ctx)
	if !ok {
		return nil, "route.rex_unavailable"
	}
	raw, err := rexCall(ctx, "block", "inspect", s.RexBlock, "--json")
	if err != nil {
		return nil, "route.not_in_mux"
	}
	var b struct {
		SessionID string `json:"session_id"`
		Block     struct {
			BlockID  string `json:"block_id"`
			WindowID string `json:"window_id"`
		} `json:"block"`
	}
	if json.Unmarshal([]byte(raw), &b) != nil || b.Block.BlockID != s.RexBlock {
		return nil, "route.rex_bad_reply"
	}
	program := rexBlockProgram(ctx, s.RexBlock)
	if program == 0 {
		return nil, "route.not_in_mux"
	}
	if !processUnderPane(ctx, s.ParentPID, strconv.Itoa(program)) {
		return nil, "route.agent_not_under_pane"
	}
	socket, _ := rexEndpointSocket(st.Endpoint)
	id := &rexRoute{Instance: st.InstanceID, Session: b.SessionID, Block: s.RexBlock}
	if !id.valid() {
		return nil, "route.rex_bad_reply"
	}
	started, startSource := agentStartTime(ctx, s.ParentPID, s.Thread)
	if started == "" {
		return nil, "route.agent_start_unknown"
	}
	binary, ok := runningBinaryDigest()
	if !ok {
		return nil, "route.no_managed_binary"
	}
	label := b.SessionID
	if raw, err = rexCall(ctx, "ls", "--json"); err == nil {
		var l struct {
			Sessions []struct {
				ID    string `json:"session_id"`
				Label string `json:"label"`
			} `json:"sessions"`
		}
		if json.Unmarshal([]byte(raw), &l) == nil {
			for _, x := range l.Sessions {
				if x.ID == b.SessionID && cleanLabel(x.Label, 80) != "" {
					label = cleanLabel(x.Label, 80)
				}
			}
		}
	}
	title := ""
	if s.Agent == "codex" {
		title = codexTitle(s.CodexHome, s.Thread)
	}
	if title == "" {
		title = agentRouteTitle(s.Agent, s.Thread)
	}
	return &localSnapshot{taskContext: taskContext{Version: 1, Agent: s.Agent, Thread: s.Thread, Title: title, Multiplexer: "rex", Session: label, Window: s.RexBlock, Route: event, Binary: binary, Rex: id},
		Socket: socket, ServerPID: strconv.Itoa(st.PID), SessionID: b.SessionID, WindowID: b.Block.WindowID, PaneID: s.RexBlock, PanePID: strconv.Itoa(program),
		AgentPID: s.ParentPID, AgentStart: started, AgentStartSource: startSource}, traceOK
}

func snapshotPanePID(c *localSnapshot) int {
	if c.Multiplexer == "hc" && c.Hc != nil {
		return c.Hc.PID
	}
	pid, _ := strconv.Atoi(c.PanePID)
	return pid
}

func nearerPane(ctx context.Context, agent int, a, b *localSnapshot) *localSnapshot {
	da, db := paneDepth(ctx, agent, snapshotPanePID(a)), paneDepth(ctx, agent, snapshotPanePID(b))
	if db >= 0 && (da < 0 || db < da) {
		return b
	}
	return a
}

func captureNestedRexWhy(parent context.Context, s *hookSource, event, dir string) (*localSnapshot, string) {
	ctx, cancel := context.WithTimeout(parent, captureBudget)
	defer cancel()
	rex, why := captureRexWhy(ctx, s, event)
	if s.HcAddress == "" && s.HcSocket == "" && s.Pane == "" {
		return rex, why
	}
	outer := *s
	outer.RexBlock = ""
	other, otherWhy := captureContextWhy(ctx, &outer, event, dir)
	switch {
	case rex == nil && other == nil:
		return nil, otherWhy
	case rex == nil:
		return other, otherWhy
	case other == nil:
		return rex, why
	}
	return nearerPane(ctx, s.ParentPID, rex, other), traceOK
}

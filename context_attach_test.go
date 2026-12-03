//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// B7 (Shinphony iter-20261119-1700-tap-backlog): attach-event tells the pane
// being gone apart from a refusal while the pane lives (D8). Only "the pane
// is gone" lets the App show the session list; any other refusal falls back
// to the session by name. Runs against a real tmux on a private socket.

type attachWorld struct {
	t      *testing.T
	socket string
}

func newAttachWorld(t *testing.T) *attachWorld {
	t.Helper()
	if _, err := exec.LookPath(tmuxExecutable()); err != nil {
		t.Skip("tmux not installed")
	}
	// A tmux socket path must stay short; t.TempDir() can be too long.
	dir, err := os.MkdirTemp("/tmp", "b7")
	if err != nil {
		t.Fatal(err)
	}
	w := &attachWorld{t: t, socket: dir + "/s"}
	t.Cleanup(func() {
		exec.Command(tmuxExecutable(), "-S", w.socket, "kill-server").Run()
		os.RemoveAll(dir)
	})
	// The pane's shell outlives its agent: killing the first sleep leaves the
	// pane running the second.
	w.tmux("-f", "/dev/null", "new-session", "-d", "-s", "work", "sh -c 'sleep 300; sleep 300'")
	w.tmux("new-window", "-d", "-t", "work", "sleep 300")
	return w
}

func (w *attachWorld) tmux(args ...string) string {
	w.t.Helper()
	out, err := exec.Command(tmuxExecutable(), append([]string{"-u", "-S", w.socket}, args...)...).Output()
	if err != nil {
		w.t.Fatalf("tmux %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// snapshot is what captureContext records for the agent (the pane's child)
// in the session's first window.
func (w *attachWorld) snapshot() *localSnapshot {
	w.t.Helper()
	f := strings.Split(w.tmux("display-message", "-p", "-t", "work:0.0", "#{pid}\t#{session_id}\t#{window_id}\t#{pane_id}\t#{pane_pid}"), "\t")
	var agent int
	for i := 0; i < 50 && agent == 0; i++ {
		out, _ := exec.Command("pgrep", "-P", f[4]).Output()
		agent, _ = strconv.Atoi(strings.TrimSpace(string(out)))
		if agent == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if agent == 0 {
		w.t.Fatal("no agent under the pane")
	}
	ctx := context.Background()
	return &localSnapshot{
		taskContext: taskContext{Multiplexer: "tmux"},
		Socket:      w.socket, ServerPID: f[0], SessionID: f[1], WindowID: f[2], PaneID: f[3], PanePID: f[4],
		AgentPID: agent, AgentStart: processStart(ctx, agent),
	}
}

func selectReason(c *localSnapshot) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := selectContext(ctx, c); err != nil {
		return err.Error()
	}
	return ""
}

func TestAttachRefusalTellsGoneFromAlive(t *testing.T) {
	t.Run("live agent", func(t *testing.T) {
		w := newAttachWorld(t)
		if got := selectReason(w.snapshot()); got != "" {
			t.Fatalf("live agent refused: %q", got)
		}
	})
	t.Run("agent exited, pane alive", func(t *testing.T) {
		w := newAttachWorld(t)
		c := w.snapshot()
		exec.Command("kill", strconv.Itoa(c.AgentPID)).Run()
		time.Sleep(200 * time.Millisecond)
		if got := selectReason(c); got != "agent_exited" {
			t.Fatalf("agent exited: got %q, want agent_exited", got)
		}
	})
	t.Run("pane closed, session alive", func(t *testing.T) {
		w := newAttachWorld(t)
		c := w.snapshot()
		w.tmux("kill-pane", "-t", c.PaneID)
		if got := selectReason(c); got != "pane_gone" {
			t.Fatalf("pane closed: got %q, want pane_gone", got)
		}
	})
	t.Run("server gone", func(t *testing.T) {
		w := newAttachWorld(t)
		c := w.snapshot()
		w.tmux("kill-server")
		if got := selectReason(c); got != "pane_gone" {
			t.Fatalf("server gone: got %q, want pane_gone", got)
		}
	})
}

func TestAttachRefusalExitAndMarker(t *testing.T) {
	for _, tc := range []struct {
		reason string
		code   int
	}{
		{"pane_gone", 3},
		{"agent_exited", 4},
		{"pane_moved", 4},
		{"target_unavailable", 4},
		{"target_expired_or_replaced", 4},
		{"daemon_unavailable", 4},
	} {
		r := attachRefusal{tc.reason}
		if r.exitCode() != tc.code {
			t.Errorf("%s: exit %d, want %d", tc.reason, r.exitCode(), tc.code)
		}
		if got := attachRefusalMarker(r); got != "\x1b]9;shinphony-attach-refused="+tc.reason+"\x07" {
			t.Errorf("%s: marker %q", tc.reason, got)
		}
	}
	// An unknown event never reaches the pane check: refused, not gone.
	err := attachContext(t.TempDir(), "evt_unknown")
	var r attachRefusal
	if !errors.As(err, &r) || r.gone() {
		t.Fatalf("unknown event: %v", err)
	}
}

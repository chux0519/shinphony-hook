package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

func (q *queue) registerContexts(mux *http.ServeMux) {
	q.registerRecent(mux)
	q.registerWorkspaces(mux)
	mux.HandleFunc("POST /v1/focus-event", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Event string `json:"event"`
			TTY   string `json:"tty"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&input) != nil || !identifier.MatchString(input.Event) || !strings.HasPrefix(input.TTY, "/dev/") || strings.ContainsAny(input.TTY, "\x00\r\n\t") {
			http.Error(w, "invalid_request", 400)
			return
		}
		c := q.contextForEvent(input.Event)
		if c == nil {
			http.Error(w, "target_expired_or_replaced", 404)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if c.Multiplexer != "tmux" {
			// hc and Rex selection never change another viewer's desktop focus.
			json.NewEncoder(w).Encode(map[string]bool{"focused": false})
			return
		}
		raw, err := tmuxOutput(ctx, "-S", c.Socket, "list-clients", "-F", "#{client_tty}\t#{socket_path}\t#{pid}\t#{session_id}\t#{window_id}\t#{pane_id}\t#{pane_pid}")
		client := parseRecent(raw, input.TTY)
		if err != nil || !sameContextSession(client, c) {
			json.NewEncoder(w).Encode(map[string]bool{"focused": false})
			return
		}
		if err = selectContext(ctx, c); err != nil {
			http.Error(w, "target_exited_or_replaced", 409)
			return
		}
		json.NewEncoder(w).Encode(map[string]bool{"focused": true})
	})
	mux.HandleFunc("GET /v1/context/{event}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("event")
		if !identifier.MatchString(id) {
			http.Error(w, "invalid_event", 400)
			return
		}
		c := q.contextForEvent(id)
		if c == nil {
			http.Error(w, "target_expired_or_replaced", 404)
			return
		}
		json.NewEncoder(w).Encode(c)
	})
}

func fetchSnapshot(dir, id string) (*localSnapshot, error) {
	if !identifier.MatchString(id) {
		return nil, errors.New("invalid_event")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dialLocal(ctx, dir) }}
	defer tr.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/v1/context/"+id, nil)
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return nil, errors.New("daemon_unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("target_expired_or_replaced")
	}
	var c localSnapshot
	if json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&c) != nil {
		return nil, errors.New("invalid_context")
	}
	return &c, nil
}

// attachRefusal is attach-event's answer when it does not attach (B7, D8).
// main prints it as a marker the App reads and exits with its code: 3 when
// the host answered that the pane is gone (the App shows the session list),
// 4 for any other refusal (the App attaches the session by name).
type attachRefusal struct{ reason string }

func (r attachRefusal) Error() string { return r.reason }

// gone is the one host answer that means the pane is not there.
func (r attachRefusal) gone() bool { return r.reason == "pane_gone" }

func (r attachRefusal) exitCode() int {
	if r.gone() {
		return 3
	}
	return 4
}

// attachRefusalMarker is printed on stdout before attach-event exits refused.
// It is an OSC 9 the App's terminal ignores; the reason is a closed code.
func attachRefusalMarker(r attachRefusal) string {
	return "\x1b]9;shinphony-attach-refused=" + r.reason + "\x07"
}

func attachContext(dir, id string) error {
	c, err := fetchSnapshot(dir, id)
	if err != nil {
		// The daemon does not know the event (expired, restarted) or did not
		// answer: nothing was said about the pane.
		return attachRefusal{err.Error()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if c.Multiplexer == "hc" {
		return attachHcContext(ctx, c)
	}
	if err = selectContext(ctx, c); err != nil {
		var r attachRefusal
		if errors.As(err, &r) {
			return r
		}
		return attachRefusal{err.Error()}
	}
	return execAttach(tmuxExecutable(), []string{"-u", "-S", c.Socket, "attach-session", "-t", c.SessionID})
}

func sameContextSession(client *recentSession, c *localSnapshot) bool {
	return client != nil && c.Multiplexer == "tmux" && client.Socket == c.Socket && client.ServerPID == c.ServerPID && client.Session == c.SessionID
}

func selectContext(ctx context.Context, c *localSnapshot) error {
	if c.Multiplexer == "hc" {
		return validateHcContext(ctx, c)
	}
	if c.Multiplexer != "tmux" || !filepath.IsAbs(c.Socket) {
		return attachRefusal{"unsupported_target"}
	}
	raw, err := tmuxOutput(ctx, "-S", c.Socket, "display-message", "-p", "-t", c.PaneID, "#{pid}\t#{session_id}\t#{window_id}\t#{pane_id}\t#{pane_pid}")
	if err != nil {
		if ctx.Err() != nil {
			// A slow tmux is not an answer (D8).
			return attachRefusal{"target_unavailable"}
		}
		// tmux answered: no server on the socket, or no such pane.
		return attachRefusal{"pane_gone"}
	}
	got := strings.Split(strings.TrimSpace(raw), "\t")
	if len(got) != 5 || got[0] != c.ServerPID || got[3] != c.PaneID || got[4] != c.PanePID {
		// Another server, or the pane id now names another pane: the
		// recorded pane is gone.
		return attachRefusal{"pane_gone"}
	}
	if got[1] != c.SessionID || got[2] != c.WindowID {
		return attachRefusal{"pane_moved"}
	}
	if !agentStartMatches(ctx, c.AgentPID, c.Thread, c.AgentStart) || !processUnderPane(ctx, c.AgentPID, c.PanePID) {
		return attachRefusal{"agent_exited"}
	}
	// Never create a session or run codex resume from push-controlled strings.
	// select-pane uses stable numeric IDs. Other clients sharing this session may
	// see the pane selection too; no detach-client or kill-session is performed.
	if _, err = tmuxOutput(ctx, "-S", c.Socket, "select-pane", "-t", c.PaneID); err != nil {
		return attachRefusal{"target_unavailable"}
	}
	if _, err = tmuxOutput(ctx, "-S", c.Socket, "select-window", "-t", c.WindowID); err != nil {
		return attachRefusal{"target_unavailable"}
	}
	return nil
}

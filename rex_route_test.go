package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

const (
	testRexInstance = "c3eb79e4-a357-407e-8d31-522a272eb27e"
	testRexSession  = "session:01a21754-37a7-754f-8ab2-7e336da4a309"
	testRexBlock    = "block:01a21754-37a9-79c4-b09f-30768f8bed90"
	testRexWindow   = "window:01a21754-37be-73a1-a88d-89617c6da825"
)

type fakeRex struct {
	endpoint string
	childPID int
	label    string
	missing  bool
	calls    []string
}

func (f *fakeRex) run(_ context.Context, args ...string) (string, error) {
	joined := strings.Join(args, " ")
	f.calls = append(f.calls, joined)
	switch {
	case strings.Contains(joined, "server status --json"):
		return fmt.Sprintf(`{"endpoint":%q,"pid":4343,"instance_id":%q,"host_id":"dfc3516a-142d-49c9-9076-fdd608d1f49f","api_revision":24}`, f.endpoint, testRexInstance), nil
	case strings.Contains(joined, "block inspect"):
		if f.missing {
			return "", errors.New("exit status 1")
		}
		return fmt.Sprintf(`{"session_id":%q,"block":{"block_id":%q,"label":"shell","window_id":%q,"host_id":"dfc3516a-142d-49c9-9076-fdd608d1f49f"},"api":{}}`, testRexSession, testRexBlock, testRexWindow), nil
	case strings.Contains(joined, "block call"):
		if f.missing {
			return "", errors.New("exit status 1")
		}
		return fmt.Sprintf(`{"last_exit":null,"child":{"pid":%d,"name":"zsh"}}`, f.childPID), nil
	case strings.Contains(joined, "ls --json"):
		return fmt.Sprintf(`{"sessions":[{"session_id":"session:01a21754-0000-7000-8000-000000000000","label":"other"},{"session_id":%q,"label":%q}]}`, testRexSession, f.label), nil
	}
	return "", fmt.Errorf("unexpected rex call: %s", joined)
}

func withFakeRex(t *testing.T, f *fakeRex) {
	t.Helper()
	onRexWindows(t, strings.HasPrefix(f.endpoint, "npipe:"))
	old, oldBinary := captureRex, runningBinaryDigest
	captureRex = f.run
	runningBinaryDigest = func() (string, bool) { return pipelineBinary, true }
	t.Cleanup(func() { captureRex, runningBinaryDigest = old, oldBinary })
}

func rexEnv(extra map[string]string) func(string) string {
	m := map[string]string{"REX_BLOCK": testRexBlock, "TERM_PROGRAM": "rex"}
	for k, v := range extra {
		m[k] = v
	}
	return env(m)
}

func TestRexIsDetectedFromTheBlockEnvironment(t *testing.T) {
	if got := multiplexer(rexEnv(nil)); got != "rex" {
		t.Fatalf("multiplexer = %q, want rex", got)
	}
	s := hookSourceFromEnv("claude", "a1431400-0000-4000-8000-000000000001", 42, rexEnv(nil))
	if s.RexBlock != testRexBlock {
		t.Fatalf("source rexBlock = %q", s.RexBlock)
	}
	s.RexBlock = "block:../../x"
	s.cleanRoute()
	if s.RexBlock != "" {
		t.Fatalf("malformed rexBlock kept: %q", s.RexBlock)
	}
	if !terminalEnvKeys["REX_BLOCK"] {
		t.Fatal("REX_BLOCK is not read from the agent's environment")
	}
	codexCore := agentGetenv(context.Background(), os.Getpid(), rexEnv(nil))
	if codexCore("REX_BLOCK") != testRexBlock {
		t.Fatal("hook environment REX_BLOCK lost")
	}
}

func TestRexRouteCapture(t *testing.T) {
	f := &fakeRex{endpoint: "unix:///tmp/rex-test/rex.sock", childPID: os.Getpid(), label: "demo"}
	withFakeRex(t, f)
	s := hookSourceFromEnv("claude", "a1431400-0000-4000-8000-000000000001", os.Getpid(), rexEnv(nil))
	c, why := captureContextWhy(context.Background(), s, "evt-1", t.TempDir())
	if c == nil {
		t.Fatalf("no route: %s (calls %v)", why, f.calls)
	}
	for _, call := range f.calls {
		if !strings.Contains(call, "--autostart=false") {
			t.Errorf("rex call may start a server: %s", call)
		}
	}
	if c.Multiplexer != "rex" || c.Window != testRexBlock || c.Session != "demo" || c.Route != "evt-1" || c.Binary != pipelineBinary {
		t.Fatalf("route %+v", c.taskContext)
	}
	if c.Rex == nil || *c.Rex != (rexRoute{Instance: testRexInstance, Session: testRexSession, Block: testRexBlock}) {
		t.Fatalf("rex identity %+v", c.Rex)
	}
	raw, _ := json.Marshal(c.taskContext)
	for _, private := range []string{"/tmp/rex-test", "4343", fmt.Sprint(os.Getpid()), "dfc3516a"} {
		if strings.Contains(string(raw), private) {
			t.Errorf("projection carries %s: %s", private, raw)
		}
	}
	f.label = ""
	if c, _ = captureContextWhy(context.Background(), s, "evt-2", t.TempDir()); c == nil || c.Session != testRexSession {
		t.Fatalf("unlabelled session: %+v", c)
	}
}

func TestRexRouteRefusals(t *testing.T) {
	s := hookSourceFromEnv("claude", "a1431400-0000-4000-8000-000000000001", os.Getpid(), rexEnv(nil))
	for _, c := range []struct {
		name string
		f    fakeRex
		want string
	}{
		{"not a unix server", fakeRex{endpoint: "http://127.0.0.1:9", childPID: os.Getpid()}, "route.rex_unavailable"},
		{"block not on this server", fakeRex{endpoint: "unix:///tmp/r/rex.sock", childPID: os.Getpid(), missing: true}, "route.not_in_mux"},
		{"agent not under the block", fakeRex{endpoint: "unix:///tmp/r/rex.sock", childPID: 999999}, "route.agent_not_under_pane"},
	} {
		f := c.f
		withFakeRex(t, &f)
		if got, why := captureContextWhy(context.Background(), s, "evt-1", t.TempDir()); got != nil || why != c.want {
			t.Errorf("%s: %v %s, want %s", c.name, got, why, c.want)
		}
	}
}

func TestRexNearestPaneWins(t *testing.T) {
	socket, hc := fakeHcCore(t)
	thread := "a1431400-0000-4000-8000-000000000001"
	for _, c := range []struct {
		name            string
		rexPID, hcPID   int
		wantMultiplexer string
	}{
		{"rex block inside an hc-started server", os.Getpid(), os.Getppid(), "rex"},
		{"hc terminal inside a rex block", os.Getppid(), os.Getpid(), "hc"},
	} {
		hc.mu.Lock()
		hc.terminal.PID = c.hcPID
		hc.mu.Unlock()
		withFakeRex(t, &fakeRex{endpoint: "unix:///tmp/r/rex.sock", childPID: c.rexPID, label: "demo"})
		s := hookSourceFromEnv("claude", thread, os.Getpid(), rexEnv(map[string]string{"HC_TERMINAL_ID": "t1", "HC_TERMINAL_SOCKET": socket}))
		got, why := captureContextWhy(context.Background(), s, "evt-1", t.TempDir())
		if got == nil || got.Multiplexer != c.wantMultiplexer {
			t.Errorf("%s: %v %s, want %s", c.name, got, why, c.wantMultiplexer)
		}
	}
}

func TestRexRouteNeverReachesTheRelayInPlaintext(t *testing.T) {
	route := taskContext{Version: 1, Agent: "claude", Thread: "a1431400-0000-4000-8000-000000000001", Title: "Claude Code · a1431400",
		Multiplexer: "rex", Session: "rexlabel-demo", Window: testRexBlock, Route: strings.Repeat("e", 64), Binary: pipelineBinary,
		Rex: &rexRoute{Instance: testRexInstance, Session: testRexSession, Block: testRexBlock}}
	details := json.RawMessage(`{"category":"question","agent":"claude","session":"3d1c25ed3d987a5f3c7bef99e08c918c","title":"Shinsoku","body":"Which target?","project":"Shinsoku","visibility":"banner"}`)
	for _, pairing := range []string{"plain", "private", "private+lines"} {
		dir := privateTemp(t)
		credential := e2eCredentialBody(t, pairing == "private+lines")
		if pairing == "plain" {
			credential = []byte(`{"schema":1,"lane":"sandbox","hostId":"host","hostToken":"` + strings.Repeat("a", 43) + `"}`)
		}
		if err := os.WriteFile(dir+"/phone.json", credential, 0600); err != nil {
			t.Fatal(err)
		}
		var sent []map[string]any
		client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			sent = append(sent, body)
			return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(`{"accepted":true}`))}, nil
		})}
		ctx := context.WithValue(context.WithValue(context.Background(), taskContextKey{}, route), agentDetailsKey{}, details)
		if r := deliver(dir, client)(ctx, Event{"phone", strings.Repeat("e", 64), "attention"}); r.Code != "accepted" {
			t.Fatalf("%s: %s", pairing, r.Code)
		}
		visible := map[string]any{}
		for k, v := range sent[len(sent)-1] {
			if k != "e2e" && k != "routeE2E" {
				visible[k] = v
			}
		}
		raw, _ := json.Marshal(visible)
		for _, secret := range []string{"rex", "rexlabel-demo", "01a21754", testRexInstance} {
			if strings.Contains(string(raw), secret) {
				t.Errorf("%s: relay sees %q: %s", pairing, secret, raw)
			}
		}
		if pairing != "plain" {
			for _, k := range []string{"title", "body", "project", "context", "liveLines", "session", "agent"} {
				if _, ok := visible[k]; ok {
					t.Errorf("%s: Live Activity carries %s in plaintext: %s", pairing, k, raw)
				}
			}
			if _, ok := sent[len(sent)-1]["routeE2E"]; !ok {
				t.Errorf("%s: no sealed Live Activity route", pairing)
			}
		}
	}
}

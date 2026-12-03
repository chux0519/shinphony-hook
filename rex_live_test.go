package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const rexLivePowerShell = `$e = [char]27
function S($s) { [Console]::Out.Write("$e]7501;$s$e\"); [Console]::Out.Flush() }
S "state=working:app=cargo:msg=QnVpbGRpbmc="; Start-Sleep 1
S "state=blocked:kind=permission:app=cargo:msg=QXBwcm92ZT8="; Start-Sleep 1
S "state=blocked:kind=permission:app=cargo:msg=QXBwcm92ZT8="; Start-Sleep 1
S "state=done:app=cargo:msg=RG9uZQ=="; Start-Sleep 30
`

func TestRexLiveTempServer(t *testing.T) {
	server := os.Getenv("SHINPHONY_REX_LIVE")
	if server == "" {
		t.Skip("SHINPHONY_REX_LIVE=unix://<temp server socket> (Windows: npipe:////./pipe/<temp server pipe>) runs this against a disposable Rex server")
	}
	t.Setenv("REX_SERVER", server)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st, ok := rexStatus(ctx)
	if !ok {
		t.Fatalf("server status %+v", st)
	}
	oldBinary := runningBinaryDigest
	runningBinaryDigest = func() (string, bool) { return pipelineBinary, true }
	defer func() { runningBinaryDigest = oldBinary }()
	q := testQueue(t)
	q.trace = newMemoryTrace()
	h := agentEventsHandler{dir: t.TempDir(), q: q, turns: newTracker(), profiles: func() ([]string, error) { return []string{"phone"}, nil },
		now: time.Now, wake: func() {}, wakeInventory: func() {}}
	subscribe := func(d time.Duration, during func()) {
		stream, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			rexEventStream(stream, func(line []byte) { h.rexStatus(ctx, line, st.InstanceID, time.Now()) })
			close(done)
		}()
		time.Sleep(time.Second)
		during()
		time.Sleep(d)
		stop()
		<-done
	}
	program := []string{"/bin/sh", "-c", `printf '\033]7501;state=working:app=cargo:msg=QnVpbGRpbmc=\033\\'; sleep 1; printf '\033]7501;state=blocked:kind=permission:app=cargo:msg=QXBwcm92ZT8=\033\\'; sleep 1; printf '\033]7501;state=blocked:kind=permission:app=cargo:msg=QXBwcm92ZT8=\033\\'; sleep 1; printf '\033]7501;state=done:app=cargo:msg=RG9uZQ==\033\\'; sleep 30`}
	if rexOnWindows {
		script := filepath.Join(t.TempDir(), "k1-live.ps1")
		os.WriteFile(script, []byte(rexLivePowerShell), 0600)
		program = []string{"powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script}
	}
	var out []byte
	subscribe(5*time.Second, func() {
		var err error
		if out, err = exec.CommandContext(ctx, rexExecutable(), append([]string{"--autostart=false", "new", "k1-live", "--shell=none", "--json", "--"}, program...)...).Output(); err != nil {
			t.Fatalf("rex new: %v", err)
		}
	})
	defer exec.Command(rexExecutable(), "--autostart=false", "kill", "k1-live").Run()
	if got := strings.Join(queuedCategories(t, q), " "); got != "task_started:rex approval_required:rex task_complete:rex" {
		t.Fatalf("queued %s (%s)", got, out)
	}
	subscribe(2*time.Second, func() {})
	if got := len(queuedCategories(t, q)); got != 3 {
		t.Fatalf("a Hook restart re-sent Rex statuses: %d queued", got)
	}
	block := ""
	for _, f := range strings.Fields(strings.NewReplacer(`"`, " ", ",", " ").Replace(string(out))) {
		if rexBlockRE.MatchString(f) {
			block = f
		}
	}
	pid := rexBlockProgram(ctx, block)
	if rexOnWindows && processEnv(ctx, pid)["REX_BLOCK"] != block {
		t.Fatalf("REX_BLOCK not read from the block program: %v", processEnv(ctx, pid))
	}
	s := &hookSource{Agent: "claude", Thread: "a1431400-0000-4000-8000-000000000001", ParentPID: pid, RexBlock: block}
	c, why := captureContextWhy(ctx, s, "event-live", t.TempDir())
	if c == nil || c.Session != "k1-live" || c.Rex.Instance != st.InstanceID || c.Window != block {
		t.Fatalf("live route %v %s", c, why)
	}
	if want, _ := rexEndpointSocket(server); c.Socket != want || (rexOnWindows && !strings.HasPrefix(c.Socket, `\\.\pipe\`)) {
		t.Fatalf("route socket %q, want %q", c.Socket, want)
	}
	rexLiveDeliver(t, q, block)
}

func rexLiveDeliver(t *testing.T, q *queue, block string) {
	t.Helper()
	for n := 0; n < 3; n++ {
		i, err := q.next(time.Now().Add(time.Hour).Unix())
		if err != nil {
			t.Fatal(err)
		}
		for _, pairing := range []string{"plain", "private", "private+lines"} {
			dir := privateTemp(t)
			credential := e2eCredentialBody(t, pairing == "private+lines")
			if pairing == "plain" {
				credential = []byte(`{"schema":1,"lane":"sandbox","hostId":"host","hostToken":"` + strings.Repeat("a", 43) + `"}`)
			}
			os.WriteFile(filepath.Join(dir, "phone.json"), credential, 0600)
			var sent [][]byte
			client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				var body map[string]any
				json.NewDecoder(r.Body).Decode(&body)
				if body["e2e"] == nil {
					t.Errorf("%s: Rex event without a sealed payload", pairing)
				}
				delete(body, "e2e")
				delete(body, "routeE2E")
				raw, _ := json.Marshal(body)
				sent = append(sent, raw)
				return &http.Response{StatusCode: 202, Body: http.NoBody}, nil
			})}
			call, _ := q.deliveryCall(context.Background(), i, time.Now())
			r := deliver(dir, client)(call, i.Event)
			if pairing == "plain" {
				if r.Code != "rex_private_only" || len(sent) != 0 {
					t.Errorf("plain: %s, %d requests", r.Code, len(sent))
				}
				continue
			}
			if len(sent) == 0 {
				t.Errorf("%s: nothing sent (%s)", pairing, r.Code)
			}
			for _, raw := range sent {
				for _, secret := range []string{"Building", "Approve?", "Done", "cargo", "k1-live", strings.TrimPrefix(block, "block:"), "rex", "pipe"} {
					if strings.Contains(string(raw), secret) {
						t.Errorf("%s: relay sees %q: %s", pairing, secret, raw)
					}
				}
			}
		}
		q.finish(i, time.Now().Unix(), result{Code: "accepted"})
	}
}

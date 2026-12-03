package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const fakeRexEnv = "SHINPHONY_FAKE_REX_DIR"

func fakeRexMain(dir string) {
	mode, _ := os.ReadFile(filepath.Join(dir, "mode"))
	m := strings.TrimSpace(string(mode))
	args := strings.Join(os.Args[1:], " ")
	endpoint := "unix:///tmp/rex-fake/rex.sock"
	other := `npipe:////./pipe/rex-fake`
	if runtime.GOOS == "windows" {
		endpoint, other = other, endpoint
	}
	status := func(ep string) {
		fmt.Printf(`{"endpoint":%q,"pid":4343,"instance_id":%q,"api_revision":24}`+"\n", ep, testRexInstance)
	}
	switch m {
	case "down":
		fmt.Fprintln(os.Stderr, "Error: rex server is not running")
		os.Exit(1)
	case "denied":
		fmt.Fprintln(os.Stderr, `connecting to Rex server npipe:////./pipe/rex-fake: open \\.\pipe\rex-fake: Access is denied.`)
		os.Exit(1)
	case "exit7":
		os.Exit(7)
	case "garbage":
		fmt.Println("not json")
		return
	case "wrong-endpoint":
		status(other)
		return
	case "hang":
		time.Sleep(time.Minute)
		return
	}
	if strings.Contains(args, "server status") {
		if m == "slow" {
			time.Sleep(3 * time.Second)
		}
		status(endpoint)
		return
	}
	if strings.Contains(args, "events") {
		f, _ := os.OpenFile(filepath.Join(dir, "subscriptions"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		f.WriteString("x")
		f.Close()
		if m == "up-ends" {
			time.Sleep(200 * time.Millisecond)
			fmt.Fprintln(os.Stderr, "Error: rex server is not running")
			os.Exit(1)
		}
		time.Sleep(time.Minute)
	}
}

type fakeRexProcess struct {
	dir  string
	path string
}

func installFakeRex(t *testing.T, mode string) *fakeRexProcess {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	name := "rex"
	if runtime.GOOS == "windows" {
		name = "rex.exe"
	}
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(bin, name), os.O_CREATE|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	dst.Close()
	f := &fakeRexProcess{dir: t.TempDir(), path: bin}
	f.set(t, mode)
	t.Setenv(fakeRexEnv, f.dir)
	t.Setenv("PATH", bin)
	t.Setenv("REX_SERVER", "")
	return f
}

func (f *fakeRexProcess) set(t *testing.T, mode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, "mode"), []byte(mode), 0600); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeRexProcess) subscriptions() int {
	b, _ := os.ReadFile(filepath.Join(f.dir, "subscriptions"))
	return len(b)
}

func fastRexRetry(t *testing.T, retry time.Duration) {
	t.Helper()
	old := rexRetryInterval
	rexRetryInterval = retry
	t.Cleanup(func() { rexRetryInterval = old })
}

type rexWatch struct {
	q      *queue
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func startRexWatch(t *testing.T) *rexWatch {
	t.Helper()
	q := testQueue(t)
	q.trace = newMemoryTrace()
	ctx, cancel := context.WithCancel(context.Background())
	w := &rexWatch{q: q, cancel: cancel, done: make(chan struct{})}
	h := agentEventsHandler{dir: t.TempDir(), q: q, now: time.Now}
	go func() {
		h.watchRexStatus(ctx)
		close(w.done)
	}()
	t.Cleanup(w.stop)
	return w
}

func (w *rexWatch) stop() {
	w.once.Do(func() {
		w.cancel()
		<-w.done
	})
}

func (w *rexWatch) records() []traceRecord {
	var out []traceRecord
	for _, r := range w.q.trace.records() {
		if r.Step == "rex" {
			out = append(out, r)
		}
	}
	return out
}

func (w *rexWatch) await(t *testing.T, within time.Duration, ok func([]traceRecord) bool) []traceRecord {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if recs := w.records(); ok(recs) {
			return recs
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("rex trace never reached the expected state: %s", rexWatchSummary(w.records()))
	return nil
}

func rexWatchSummary(recs []traceRecord) string {
	var parts []string
	for _, r := range recs {
		parts = append(parts, fmt.Sprintf("%s/%s%v", r.Outcome, r.Reason, r.Data))
	}
	return strings.Join(parts, " ")
}

func countReason(recs []traceRecord, reason string) int {
	n := 0
	for _, r := range recs {
		if r.Reason == reason {
			n++
		}
	}
	return n
}

func TestRexWatcherTracesWhyRexIsUnavailable(t *testing.T) {
	for _, c := range []struct {
		mode, cause string
		windows     bool
		extra       map[string]any
	}{
		{mode: "down", cause: "not_running"},
		{mode: "denied", cause: "access_denied"},
		{mode: "exit7", cause: "exit", extra: map[string]any{"exitCode": 7}},
		{mode: "garbage", cause: "bad_reply"},
		{mode: "wrong-endpoint", cause: "bad_endpoint"},
		{mode: "hang", cause: "timeout"},
	} {
		t.Run(c.mode, func(t *testing.T) {
			f := installFakeRex(t, c.mode)
			fastRexRetry(t, time.Hour)
			old := rexProbeTimeout
			if c.mode == "hang" {
				rexProbeTimeout = 300 * time.Millisecond
			}
			t.Cleanup(func() { rexProbeTimeout = old })
			w := startRexWatch(t)
			recs := w.await(t, 20*time.Second, func(r []traceRecord) bool { return len(r) > 0 })
			r := recs[0]
			if r.Reason != "rex.unavailable" || r.Outcome != "fail" || r.Layer != "hook" || !traceEventRE.MatchString(r.Event) {
				t.Fatalf("record %+v", r)
			}
			if r.Data["stage"] != "probe" || r.Data["cause"] != c.cause || r.Data["rex"] != "path" {
				t.Fatalf("data %v, want probe/%s/path", r.Data, c.cause)
			}
			for k, v := range c.extra {
				if fmt.Sprint(r.Data[k]) != fmt.Sprint(v) {
					t.Fatalf("data %v, want %s=%v", r.Data, k, v)
				}
			}
			if s := fmt.Sprint(r.Data); strings.Contains(s, f.path) || strings.Contains(s, "pipe") || strings.Contains(s, "rex-fake") {
				t.Fatalf("a path or pipe name in the trace: %v", r.Data)
			}
			if !knownTraceReason("hook", "rex", r.Reason) {
				t.Fatalf("%s is not in the closed list", r.Reason)
			}
		})
	}
}

func TestRexWatcherTracesAMissingRex(t *testing.T) {
	onRexWindows(t, true)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("ProgramFiles", t.TempDir())
	fastRexRetry(t, time.Hour)
	w := startRexWatch(t)
	r := w.await(t, 10*time.Second, func(r []traceRecord) bool { return len(r) > 0 })[0]
	if r.Reason != "rex.unavailable" || r.Data["stage"] != "probe" || r.Data["cause"] != "not_found" || r.Data["rex"] != "default" {
		t.Fatalf("record %+v", r)
	}
}

func TestRexWatcherWaitsForASlowRex(t *testing.T) {
	f := installFakeRex(t, "slow")
	fastRexRetry(t, time.Hour)
	w := startRexWatch(t)
	recs := w.await(t, 20*time.Second, func(r []traceRecord) bool { return len(r) > 0 })
	if recs[0].Reason != "rex.subscribed" || recs[0].Outcome != "ok" || recs[0].Data["instance"] != testRexInstance || recs[0].Data["rex"] != "path" {
		t.Fatalf("a Rex that takes 3 s to answer: %s", rexWatchSummary(recs))
	}
	deadline := time.Now().Add(10 * time.Second)
	for f.subscriptions() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if f.subscriptions() != 1 {
		t.Fatalf("subscriptions %d", f.subscriptions())
	}
}

func TestRexWatcherRetriesAfterEveryFailure(t *testing.T) {
	f := installFakeRex(t, "down")
	fastRexRetry(t, 100*time.Millisecond)
	w := startRexWatch(t)
	w.await(t, 10*time.Second, func(r []traceRecord) bool { return len(r) > 0 })
	time.Sleep(time.Second)
	if recs := w.records(); len(recs) != 1 || recs[0].Data["cause"] != "not_running" {
		t.Fatalf("a Rex that stays down is traced once: %s", rexWatchSummary(recs))
	}
	f.set(t, "up-ends")
	recs := w.await(t, 20*time.Second, func(r []traceRecord) bool { return countReason(r, "rex.subscribed") >= 2 })
	var stream []traceRecord
	for _, r := range recs {
		if r.Reason == "rex.unavailable" && r.Data["stage"] == "stream" {
			stream = append(stream, r)
		}
	}
	if len(stream) == 0 || stream[0].Data["cause"] != "not_running" {
		t.Fatalf("the ended subscription is traced: %s", rexWatchSummary(recs))
	}
	f.set(t, "up")
	before := f.subscriptions()
	deadline := time.Now().Add(10 * time.Second)
	for f.subscriptions() <= before && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if f.subscriptions() <= before {
		t.Fatal("the watcher stopped retrying")
	}
	w.stop()
	recs = w.records()
	if last := recs[len(recs)-1]; last.Reason != "rex.subscribed" {
		t.Fatalf("shutting down is not a Rex failure: %s", rexWatchSummary(recs))
	}
}

func TestRexProbeTimeoutFitsAColdWindowsStart(t *testing.T) {
	if rexProbeTimeout < 10*time.Second {
		t.Fatalf("probe timeout %s", rexProbeTimeout)
	}
}

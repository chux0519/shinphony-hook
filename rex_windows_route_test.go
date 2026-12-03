package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const testRexPipeEndpoint = "npipe:////./pipe/rex-S-1-5-21-605773925-3676808627-4237901292-1001"

func onRexWindows(t *testing.T, windows bool) {
	t.Helper()
	old := rexOnWindows
	rexOnWindows = windows
	t.Cleanup(func() { rexOnWindows = old })
}

func TestRexExecutableOnWindowsFallsBackToProgramFiles(t *testing.T) {
	onRexWindows(t, true)
	t.Setenv("PATH", t.TempDir())
	programFiles := t.TempDir()
	t.Setenv("ProgramFiles", programFiles)
	if got := rexExecutable(); got != "rex" {
		t.Fatalf("no Rex installed: %q", got)
	}
	want := filepath.Join(programFiles, "Rex Server", "rex.exe")
	os.MkdirAll(filepath.Dir(want), 0700)
	os.WriteFile(want, []byte("MZ"), 0700)
	if got := rexExecutable(); got != want {
		t.Fatalf("rexExecutable = %q, want %q", got, want)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, ".local", "bin"), 0700)
	os.WriteFile(filepath.Join(home, ".local", "bin", "rex"), []byte("#!/bin/sh"), 0700)
	if got := rexExecutable(); got != want {
		t.Fatalf("Windows must not use the unix fallbacks: %q", got)
	}
}

func TestRexEndpointSocket(t *testing.T) {
	for _, c := range []struct {
		windows  bool
		endpoint string
		want     string
	}{
		{false, "unix:///tmp/rex-test/rex.sock", "/tmp/rex-test/rex.sock"},
		{false, testRexPipeEndpoint, ""},
		{false, "unix://relative/rex.sock", ""},
		{true, testRexPipeEndpoint, `\\.\pipe\rex-S-1-5-21-605773925-3676808627-4237901292-1001`},
		{true, "npipe:////./pipe/rex-sp-w4-1", `\\.\pipe\rex-sp-w4-1`},
		{true, "unix:///tmp/rex-test/rex.sock", ""},
		{true, "npipe:////./pipe/", ""},
		{true, "npipe:////./pipe/a..b", ""},
		{true, "npipe:////./pipe/a/b", ""},
		{true, `npipe:////./pipe/a\b`, ""},
		{true, "npipe:////remote/pipe/rex", ""},
		{true, "npipe:////./pipe/rex name", ""},
	} {
		onRexWindows(t, c.windows)
		got, ok := rexEndpointSocket(c.endpoint)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("windows=%v %q: %q %v, want %q", c.windows, c.endpoint, got, ok, c.want)
		}
	}
}

func TestRexRouteCaptureOnWindowsUsesThePipe(t *testing.T) {
	onRexWindows(t, true)
	f := &fakeRex{endpoint: testRexPipeEndpoint, childPID: os.Getpid(), label: "demo"}
	withFakeRex(t, f)
	s := hookSourceFromEnv("claude", "a1431400-0000-4000-8000-000000000001", os.Getpid(), rexEnv(nil))
	c, why := captureContextWhy(context.Background(), s, "evt-1", t.TempDir())
	if c == nil {
		t.Fatalf("no route: %s (calls %v)", why, f.calls)
	}
	if c.Socket != `\\.\pipe\rex-S-1-5-21-605773925-3676808627-4237901292-1001` || c.Rex.Instance != testRexInstance {
		t.Fatalf("route socket %q rex %+v", c.Socket, c.Rex)
	}
	onRexWindows(t, false)
	if c, why = captureContextWhy(context.Background(), s, "evt-2", t.TempDir()); c != nil || why != "route.rex_unavailable" {
		t.Fatalf("a pipe endpoint outside Windows: %v %s", c, why)
	}
}

func TestRexStatusWatcherSubscribesToAWindowsPipe(t *testing.T) {
	onRexWindows(t, true)
	withFakeRex(t, &fakeRex{endpoint: testRexPipeEndpoint, childPID: os.Getpid(), label: "demo"})
	old := rexEventStream
	t.Cleanup(func() { rexEventStream = old })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	subscribed := false
	rexEventStream = func(context.Context, func([]byte)) error {
		subscribed = true
		cancel()
		return nil
	}
	h := agentEventsHandler{dir: t.TempDir(), q: testQueue(t), now: time.Now}
	h.watchRexStatus(ctx)
	if !subscribed {
		t.Fatal("the watcher never subscribed to the Rex server on the Windows pipe")
	}
}

func TestRexStatusWindowsAgentNamesAreShadowed(t *testing.T) {
	q := testQueue(t)
	q.trace = newMemoryTrace()
	w := newRexStatusWorld(t, q)
	for i, app := range []string{"codex.exe", `C:\Users\me\AppData\Roaming\npm\Claude.EXE`, "claude.cmd"} {
		w.status(t, rexAppStatusLine(testRexBuildBlock, app, "", []string{"working", "blocked", "done"}[i], "permission", "", w.clock))
	}
	if got := queuedCategories(t, q); len(got) != 0 {
		t.Fatalf("an agent we hook was delivered from Rex status: %v (%v)", got, rexStatusReasons(q))
	}
}

func rexOwnerStatusLine(block, owner, state string, at time.Time) []byte {
	line, _ := json.Marshal(map[string]any{"type": "session_event", "payload": map[string]any{"session_id": testRexSession, "event": map[string]any{"type": "block_event", "payload": map[string]any{
		"block_id": block, "creator_name": "com.superlogical.terminal", "name": "program_status_changed",
		"payload": map[string]any{"id": "", "record": map[string]any{"state": state, "updated_at": at.Format(time.RFC3339Nano), "owner": map[string]any{"pid": 13180, "name": owner}}, "reason": "report"}}}}})
	return line
}

func TestRexStatusOwnerNameOfAnAgentIsShadowed(t *testing.T) {
	q := testQueue(t)
	q.trace = fixedTrace(pipelineEpoch.Add(time.Hour))
	w := newRexStatusWorld(t, q)
	for i, owner := range []string{"codex.exe", `C:\Users\me\AppData\Roaming\npm\Claude.CMD`, "/usr/local/bin/omp"} {
		w.status(t, rexOwnerStatusLine(testRexBuildBlock, owner, []string{"working", "blocked", "done"}[i], w.clock))
	}
	if got := queuedCategories(t, q); len(got) != 0 {
		t.Fatalf("an agent we hook was delivered from Rex status by its owner: %v (%v)", got, rexStatusReasons(q))
	}
	n := 0
	for _, r := range q.trace.records() {
		if r.Reason == "rex.status_shadowed" {
			if r.Data["shadowedBy"] != "owner_name" || r.Data["owner"] == nil {
				t.Errorf("shadowed record data %v", r.Data)
			}
			n++
		}
	}
	if n != 3 {
		t.Fatalf("%d shadowed records (%v)", n, rexStatusReasons(q))
	}
	w.status(t, rexOwnerStatusLine("block:01a21768-b16c-78d1-a48c-82fbd15db25e", "powershell.exe", "blocked", w.clock))
	if got := queuedCategories(t, q); len(got) != 1 {
		t.Fatalf("a non-agent owner was not delivered: %v", got)
	}
}

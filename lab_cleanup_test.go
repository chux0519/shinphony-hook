//go:build !windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// labFakeHc is an hc that keeps its terminals as files in dir and logs every
// command: get, run, kill and rm, as the lab uses them.
func labFakeHc(t *testing.T) (hc, dir string) {
	t.Helper()
	dir = t.TempDir()
	hc = filepath.Join(dir, "hc")
	script := `#!/bin/sh
D="` + dir + `"
echo "$*" >> "$D/log"
case "$1" in
get)
  [ -f "$D/$2.json" ] || { echo "no such terminal" >&2; exit 1; }
  cat "$D/$2.json" ;;
run)
  n=$(ls "$D" | grep -c '^t.*\.json$'); a="tr$n"
  while [ $# -gt 0 ]; do case "$1" in --name) shift; name="$1";; --) break;; esac; shift; done
  printf '{"address":"%s","name":"%s","parent":"tp","state":"live","created_ms":%s}' "$a" "$name" "$((1000+n))" > "$D/$a.json"
  printf '{"address":"%s","name":"%s"}' "$a" "$name" ;;
kill)
  sed 's/"live"/"finished"/' "$D/$2.json" > "$D/$2.tmp" && mv "$D/$2.tmp" "$D/$2.json" ;;
rm)
  rm -f "$D/$2.json" ;;
esac
`
	if err := os.WriteFile(hc, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return hc, dir
}

func labFakeRow(t *testing.T, dir, address, name string, created int64) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"address": address, "name": name, "parent": "tp", "state": "live", "created_ms": created})
	if err := os.WriteFile(filepath.Join(dir, address+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func labHcLog(t *testing.T, dir string) string {
	raw, _ := os.ReadFile(filepath.Join(dir, "log"))
	return string(raw)
}

// The run's manifest lists each terminal as hc made it, and goes away when the
// run cleaned up after itself.
func TestLabManifestFollowsTheRun(t *testing.T) {
	hc, hcDir := labFakeHc(t)
	out := t.TempDir()
	m, err := newLabManifest(out, "codex-finish")
	if err != nil {
		t.Fatal(err)
	}
	mux := &labMux{hc: hc, parent: "tp", manifest: m}
	for _, n := range []string{"lab-a", "lab-b"} {
		if _, err := mux.start(context.Background(), n, "", out, []string{"true"}); err != nil {
			t.Fatal(err)
		}
	}
	var data labManifestData
	raw, err := os.ReadFile(m.path)
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(raw, &data)
	if data.PID != os.Getpid() || len(data.Terminals) != 2 || data.Terminals[0].Name != "lab-a" || data.Terminals[1].CreatedMS != 1001 {
		t.Fatalf("manifest = %+v", data)
	}
	if !mux.cleanup() {
		t.Fatal("cleanup left terminals")
	}
	m.done()
	if _, err := os.Stat(m.path); !os.IsNotExist(err) {
		t.Fatalf("manifest still there: %v", err)
	}
	log := labHcLog(t, hcDir)
	for _, want := range []string{"kill tr1", "rm tr1", "kill tr0", "rm tr0"} {
		if !strings.Contains(log, want) {
			t.Errorf("hc log lacks %q:\n%s", want, log)
		}
	}
}

// `lab --cleanup OUT` after a stopped run: exactly the manifest's terminals
// and dirs go. A terminal it did not make (another's, or an address reused
// since) is never touched, nor is a manifest of a lab still running.
func TestLabCleanupRemovesOnlyWhatTheManifestLists(t *testing.T) {
	hc, hcDir := labFakeHc(t)
	out := t.TempDir()
	work := t.TempDir()
	labFakeRow(t, hcDir, "t1", "lab-codex-q-1", 11)   // ours, live
	labFakeRow(t, hcDir, "t2", "lab-codex-q-2", 99)   // address reused: another creation time
	labFakeRow(t, hcDir, "t3", "lab-codex-other", 13) // ours by address, another name
	labFakeRow(t, hcDir, "t9", "astra", 19)           // not in any manifest
	labFakeRow(t, hcDir, "t8", "lab-running", 18)     // in the manifest of a lab still running
	sandbox := filepath.Join(work, "lab-codex-question-20261120-171100")
	os.MkdirAll(filepath.Join(sandbox, "home"), 0700)
	notLab := filepath.Join(work, "precious")
	os.MkdirAll(notLab, 0700)

	stopped := labManifestData{PID: 0, Run: "codex-question", Terminals: []labCreated{
		{Address: "t1", Name: "lab-codex-q-1", Parent: "tp", CreatedMS: 11},
		{Address: "t2", Name: "lab-codex-q-2", Parent: "tp", CreatedMS: 12},
		{Address: "t3", Name: "lab-codex-q-3", Parent: "tp", CreatedMS: 13},
		{Address: "t4", Name: "lab-codex-q-4", Parent: "tp", CreatedMS: 14}, // gone
	}, Dirs: []string{sandbox, notLab}}
	running := labManifestData{PID: os.Getppid(), Run: "claude-finish", Terminals: []labCreated{
		{Address: "t8", Name: "lab-running", Parent: "tp", CreatedMS: 18},
	}}
	for name, d := range map[string]labManifestData{"lab-cleanup-1-codex-question.json": stopped, "lab-cleanup-2-claude-finish.json": running} {
		raw, _ := json.Marshal(d)
		os.WriteFile(filepath.Join(out, name), raw, 0600)
	}

	var printed bytes.Buffer
	err := labCleanup(out, &labMux{hc: hc}, nil, &printed)
	if err == nil || !strings.Contains(err.Error(), "not a lab sandbox") {
		t.Fatalf("err = %v, want the refused dir named", err)
	}
	log := labHcLog(t, hcDir)
	for _, line := range strings.Split(strings.TrimSpace(log), "\n") {
		if f := strings.Fields(line); len(f) > 1 && (f[0] == "kill" || f[0] == "rm") && f[1] != "t1" {
			t.Errorf("hc %s: only t1 may be killed or removed\n%s", line, printed.String())
		}
	}
	if !strings.Contains(log, "kill t1") || !strings.Contains(log, "rm t1") {
		t.Errorf("t1 not removed:\n%s", log)
	}
	if _, err := os.Stat(sandbox); !os.IsNotExist(err) {
		t.Errorf("sandbox dir still there")
	}
	if _, err := os.Stat(notLab); err != nil {
		t.Errorf("a dir that is not a lab sandbox was removed")
	}
	for _, want := range []string{"terminal t2 (lab-codex-q-2, parent tp): not ours (address reused): left alone",
		"terminal t3 (lab-codex-q-3, parent tp): not ours", "terminal t4 (lab-codex-q-4, parent tp): gone",
		"terminal t1 (lab-codex-q-1, parent tp): kill, rm", "is still running and cleans up itself"} {
		if !strings.Contains(printed.String(), want) {
			t.Errorf("printed lacks %q:\n%s", want, printed.String())
		}
	}
	// The printed plan comes before any action: t1's line is printed while
	// the log has only reads.
	if _, err := os.Stat(filepath.Join(out, "lab-cleanup-2-claude-finish.json")); err != nil {
		t.Errorf("the running lab's manifest was removed")
	}
	// The stopped run's manifest stays while something of it was refused.
	if _, err := os.Stat(filepath.Join(out, "lab-cleanup-1-codex-question.json")); err != nil {
		t.Errorf("manifest removed although a dir was refused")
	}
}

// The Hook refuses its private dirs below a group-writable dir (like
// /Volumes/Work): the run keeps its sandbox under --work and puts only the
// Hook's state and pairings dirs in the private temp dir; remove takes both.
func TestLabHookDirsOutsideAnUnsafeWork(t *testing.T) {
	// Under /private/tmp (sticky), not a private temp dir: a private
	// user-owned ancestor would make the group-writable one acceptable.
	base, err := os.MkdirTemp("/private/tmp", "lab-unsafe-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	os.Chmod(base, 0755)
	work := filepath.Join(base, "shared", "shinphony-lab")
	os.MkdirAll(work, 0700)
	os.Chmod(filepath.Join(base, "shared"), 0775)
	hookWork, why := labWorkDir(work)
	if hookWork == "" || why == nil {
		t.Fatalf("labWorkDir(%s) = %q, %v: want the private temp", work, hookWork, why)
	}
	priv, _ := filepath.EvalSymlinks(t.TempDir())
	hookWork = filepath.Join(priv, "hook") // not the real private temp in a test
	home := t.TempDir()
	sb, err := newLabSandbox(work, hookWork, "lab-x-finish", []string{home})
	if err != nil {
		t.Fatal(err)
	}
	if !labUnder(sb.Repo, work) || labUnder(sb.Home, work) || labUnder(sb.State, work) || labUnder(sb.Creds, work) || !labUnder(sb.State, sb.HookRoot) || !labUnder(sb.Home, sb.HookRoot) {
		t.Fatalf("layout: root %s home %s state %s creds %s", sb.Root, sb.Home, sb.State, sb.Creds)
	}
	sb.remove()
	for _, d := range []string{sb.Root, sb.HookRoot} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("%s not removed", d)
		}
	}
	safe, _ := filepath.EvalSymlinks(t.TempDir())
	if hw, why := labWorkDir(safe); hw != "" {
		t.Errorf("labWorkDir(private dir) = %q, %v: want under work", hw, why)
	}
}

// A recording names the Hook's dirs as <sandbox>/state and <sandbox>/pairings
// wherever the run kept them, and a replay maps them onto its own.
func TestLabHookRootRedactsAsTheSandboxLayout(t *testing.T) {
	sb := &labSandbox{Root: "/Volumes/Work/tmp/shinphony-lab/lab-codex-finish-1", HookRoot: "/private/var/folders/x/T/shinphony-lab/lab-codex-finish-1"}
	sb.Home, sb.Repo = sb.HookRoot+"/home", sb.Root+"/repo"
	sb.State, sb.Creds = sb.HookRoot+"/state", sb.HookRoot+"/pairings"
	r := newLabRedactor(sb, nil)
	got := r.text(sb.State + "/bin/shinphony-hook " + sb.Repo + "/sub " + sb.Home + "/.codex")
	if got != "<sandbox>/state/bin/shinphony-hook <repo>/sub <sandbox>/home/.codex" {
		t.Fatalf("redacted = %q", got)
	}
	replay := &labSandbox{Root: "/a/replay", State: "/b/hook/state", Creds: "/b/hook/pairings", Home: "/b/hook/home", Repo: "/a/replay/repo"}
	l := &labLab{sb: replay}
	if back := l.replayMap("/s")(got); back != "/b/hook/state/bin/shinphony-hook /a/replay/repo/sub /b/hook/home/.codex" {
		t.Fatalf("replayed = %q", back)
	}
}

// A process that runs from the run's sandbox (codex's background app-server
// runs from CODEX_HOME) is ended before the dirs go; one that runs from
// anywhere else is never touched.
func TestLabStopProcsEndsOnlyTheSandboxs(t *testing.T) {
	sandbox, _ := filepath.EvalSymlinks(t.TempDir())
	// A link: ps shows the path it was started as (a copied platform binary
	// would be refused by code signing).
	inside := filepath.Join(sandbox, "home", ".codex", "bin", "sleep")
	os.MkdirAll(filepath.Dir(inside), 0700)
	if err := os.Symlink("/bin/sleep", inside); err != nil {
		t.Fatal(err)
	}
	start := func(path string) (*exec.Cmd, chan error) {
		cmd := exec.Command(path, "60")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		t.Cleanup(func() { cmd.Process.Kill() })
		return cmd, done
	}
	in, inDone := start(inside)
	_, outDone := start("/bin/sleep")
	time.Sleep(300 * time.Millisecond) // both have exec'd
	ended := labStopProcs([]string{sandbox})
	if len(ended) != 1 || !strings.HasPrefix(ended[0], strconv.Itoa(in.Process.Pid)+" ") {
		t.Fatalf("ended = %q, want only pid %d", ended, in.Process.Pid)
	}
	select {
	case <-inDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the sandbox process still runs")
	}
	select {
	case <-outDone:
		t.Fatal("a process outside the sandbox was ended")
	case <-time.After(300 * time.Millisecond):
	}
}

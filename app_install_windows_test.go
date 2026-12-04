//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestAppStagedFolder(t *testing.T) {
	root := privateTemp(t)
	os.WriteFile(filepath.Join(root, screenHostAppExe), []byte("x"), 0600)
	if appStagedFolder(root) != root {
		t.Fatal("exe at the root not found")
	}
	nested := privateTemp(t)
	top := filepath.Join(nested, "Shinphony Hook")
	os.Mkdir(top, 0700)
	if appStagedFolder(nested) != top {
		t.Fatal("single top folder not used")
	}
}

// The Flutter runner's VERSIONINFO carries the pubspec version ("0.1.0+3") as
// ProductVersion; any versioned exe shows the reader works.
func TestAppExeProductVersion(t *testing.T) {
	sys := filepath.Join(os.Getenv("SystemRoot"), "System32", "kernel32.dll")
	if v := exeProductVersion(sys); v == "" || !strings.ContainsAny(v[:1], "0123456789") {
		t.Fatalf("kernel32.dll ProductVersion = %q", v)
	}
	dir := privateTemp(t)
	plain := filepath.Join(dir, screenHostAppExe)
	os.WriteFile(plain, []byte("not a PE file"), 0600)
	if v := exeProductVersion(plain); v != "" {
		t.Fatalf("no VERSIONINFO = %q", v)
	}
	if v := appExeVersion(privateTemp(t)); v != "" {
		t.Fatalf("no exe = %q", v)
	}
}

// A Hook run over SSH is in another session than the app in the console:
// taskkill.exe is refused there ("Access denied", even with /F), so the app
// is ended through a handle, and only once that process has exited does
// quit return (its exe image no longer pins the folder).
func TestAppTerminateHostEndsTheProcessAndWaits(t *testing.T) {
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "PING.EXE"), "-n", "60", "127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-exited })
	started, ok := screenProcessStart(cmd.Process.Pid)
	if !ok {
		t.Fatal("no start time")
	}
	if err := terminateHostProcess(cmd.Process.Pid, started.Add(-time.Minute).UnixMilli(), 5*time.Second); err == nil {
		t.Fatal("a process that started at another time (a reused PID) must not be ended")
	}
	select {
	case <-exited:
		t.Fatal("the other process was ended")
	case <-time.After(200 * time.Millisecond):
	}
	if err := terminateHostProcess(cmd.Process.Pid, started.UnixMilli(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, ok := screenProcessStart(cmd.Process.Pid); ok {
		select {
		case <-exited:
		case <-time.After(time.Second):
			t.Fatal("quit returned before the process exited")
		}
	}
}

// Windows refuses to rename a folder while a file in it is open; the swap
// retries for a few seconds (the old exe image, a scanner).
func TestAppRenameRetriesWhileAFileInsideIsOpen(t *testing.T) {
	root := privateTemp(t)
	from, to := filepath.Join(root, "app"), filepath.Join(root, "old")
	os.Mkdir(from, 0700)
	f, err := os.Create(filepath.Join(from, "held.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if os.Rename(from, to) == nil {
		t.Skip("this file system renames folders with open files")
	}
	go func() { time.Sleep(500 * time.Millisecond); f.Close() }()
	if err := renameRetry(from, to); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(to, "held.bin")); err != nil {
		t.Fatal(err)
	}
}

// The same against a process in another session (the console) than this one
// (SSH): opt in with SHINPHONY_LIVE_TERMINATE=<pid>:<start, Unix ms> of a
// throwaway process.
func TestAppTerminateHostInAnotherSessionLive(t *testing.T) {
	spec := os.Getenv("SHINPHONY_LIVE_TERMINATE")
	if spec == "" {
		t.Skip("set SHINPHONY_LIVE_TERMINATE=<pid>:<start ms> of a throwaway process in another session")
	}
	var pid int
	var started int64
	if _, err := fmt.Sscanf(spec, "%d:%d", &pid, &started); err != nil {
		t.Fatal(err)
	}
	if err := terminateHostProcess(pid, started, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code == 259 {
		t.Fatal("still running")
	}
}

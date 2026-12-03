//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUninstallServiceStopsAnOrphanedReleaseSupervisor(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "state")
	creds := filepath.Join(root, "creds")
	for _, d := range []string{dir, creds} {
		if err := prepareDir(d); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, managedPrefix+strings.Repeat("ab", 32)+".exe")
	if err = os.WriteFile(old, data, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(old, "--state-dir", dir, "--credentials-dir", creds, "supervise")
	cmd.Env = append(os.Environ(), labReplayHookEnv+"=1")
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	deadline := time.Now().Add(15 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		conn, e := dialLocal(ctx, dir)
		cancel()
		if e == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("orphaned supervisor never served: %v", e)
		}
		time.Sleep(200 * time.Millisecond)
	}

	if err = uninstallService(dir); err != nil {
		t.Fatalf("uninstall with no task and an orphaned release supervisor: %v", err)
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the orphaned release supervisor is still running")
	}
}

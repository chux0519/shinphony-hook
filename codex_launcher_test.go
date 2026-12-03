//go:build !windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// testManagedBinary writes a managed binary (its name is the digest of its
// bytes) into dir, as serviceExecutable does on an update.
func testManagedBinary(t *testing.T, dir, script string) string {
	t.Helper()
	data := []byte("#!/bin/sh\n" + script + "\n")
	sum := sha256.Sum256(data)
	path := filepath.Join(dir, managedPrefix+hex.EncodeToString(sum[:]))
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

// Round 04 (user decision): Codex trusts a hook by a hash of its command, so
// a Hook update (a new managed binary path) must leave the installed codex
// hook commands byte-identical; then one /hooks review lasts across updates.
func TestCodexHooksSurviveAnUpdate(t *testing.T) {
	home, _, _, m := agentTestHome(t)
	state := filepath.Join(home, "state")
	if err := prepareDir(state); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "codex"), 0700); err != nil {
		t.Fatal(err)
	}
	hooksPath := filepath.Join(home, "codex", "hooks.json")
	v1 := testManagedBinary(t, state, `echo v1 "$@"`)
	if err := m.Configure("codex", v1, true); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	v2 := testManagedBinary(t, state, `echo v2 "$@"`)
	if err := m.Configure("codex", v2, true); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(hooksPath)
	if string(after) != string(before) {
		t.Fatalf("an update changed the codex hook commands:\n%s\n%s", before, after)
	}
	if strings.Contains(string(after), managedPrefix) {
		t.Fatalf("the hooks name a managed binary, not the launcher:\n%s", after)
	}
	// notify (config.toml, not trust-hashed) still names the managed binary.
	if config, _ := os.ReadFile(filepath.Join(home, "codex", "config.toml")); !strings.Contains(string(config), v2) {
		t.Fatalf("notify does not follow the update:\n%s", config)
	}
	// The launcher runs the current managed binary with the hook's args.
	launcher := filepath.Join(state, codexLauncherName)
	if err := privatePath(launcher, false); err != nil {
		t.Fatal("launcher:", err)
	}
	out, err := exec.Command(launcher, "codex-hook-all").Output()
	if err != nil || strings.TrimSpace(string(out)) != "v2 codex-hook-all" {
		t.Fatalf("launcher ran %q, %v", out, err)
	}
}

// The launcher is as tight as the managed path it replaces: it is written
// only for a binary whose bytes match the digest in its name, in a private
// dir; a dry run writes nothing; at run time it refuses a target that is not
// the user's own regular file.
func TestCodexLauncherRefusesAnythingButTheManagedBinary(t *testing.T) {
	state := privateTemp(t)
	launcher := filepath.Join(state, codexLauncherName)
	good := testManagedBinary(t, state, `echo ok`)
	if path, err := codexLauncher(good, false); err != nil || path != launcher {
		t.Fatal(path, err)
	}
	if _, err := os.Lstat(launcher); !os.IsNotExist(err) {
		t.Fatal("a dry run wrote the launcher")
	}
	// Bytes that do not match the name's digest.
	bad := filepath.Join(state, managedPrefix+strings.Repeat("b", 64))
	os.WriteFile(bad, []byte("#!/bin/sh\necho evil\n"), 0700)
	if _, err := codexLauncher(bad, true); err == nil {
		t.Fatal("a binary whose bytes do not match its name got a launcher")
	}
	// Not private.
	loose := testManagedBinary(t, state, `echo loose`)
	os.Chmod(loose, 0755)
	if _, err := codexLauncher(loose, true); err == nil {
		t.Fatal("a group-readable binary got a launcher")
	}
	// Not a managed name: the binary itself, as before (development builds).
	dev := filepath.Join(state, "shinphony-hook-dev")
	if path, err := codexLauncher(dev, true); err != nil || path != dev {
		t.Fatal(path, err)
	}
	if _, err := codexLauncher(good, true); err != nil {
		t.Fatal(err)
	}
	// A launcher someone else could write is refused, not rewritten.
	os.Chmod(launcher, 0777)
	if _, err := codexLauncher(good, true); err == nil {
		t.Fatal("an unsafe launcher was accepted")
	}
	os.Chmod(launcher, 0700)
	// At run time: the target replaced by a symlink is refused.
	os.Remove(good)
	os.Symlink(dev, good)
	if out, err := exec.Command(launcher, "codex-hook-all").Output(); err != nil || strings.TrimSpace(string(out)) != "{}" {
		t.Fatalf("launcher ran a symlinked target: %q %v", out, err)
	}
}

// Uninstall removes our launcher, and only ours.
func TestRemoveCodexLauncher(t *testing.T) {
	state := privateTemp(t)
	launcher := filepath.Join(state, codexLauncherName)
	os.WriteFile(launcher, []byte("#!/bin/sh\necho someone else's\n"), 0700)
	removeCodexLauncher(state)
	if _, err := os.Lstat(launcher); err != nil {
		t.Fatal("removed a file that is not our launcher")
	}
	os.Remove(launcher)
	if _, err := codexLauncher(testManagedBinary(t, state, `echo ok`), true); err != nil {
		t.Fatal(err)
	}
	removeCodexLauncher(state)
	if _, err := os.Lstat(launcher); !os.IsNotExist(err) {
		t.Fatal("our launcher survived the uninstall")
	}
}

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"net.potafree/shinphony/hook/internal/notifier"
)

// Codex runs a hook only after the user reviewed it, and it remembers the
// review as a hash of the hook's command and matcher, not of the file the
// command names (checked against codex 0.169 with a throwaway CODEX_HOME,
// round 04). Every Hook update installs a new managed binary
// (shinphony-hook-<sha256>), so hooks that name it directly lose their review
// on each update. Codex's hooks therefore run a launcher at a fixed path in
// the state dir, which execs the current managed binary: one review lasts
// across updates. config.toml's notify is not reviewed and keeps naming the
// managed binary.
//
// The launcher widens nothing. The Hook writes it (0700, owned by the user,
// in the private state dir next to the managed binaries) only for a binary
// whose name is a managed digest, that is private, and whose bytes hash to
// that digest. It names that one binary, and at run time refuses a target that
// is not the user's own regular file. Anyone who could rewrite it could
// already replace the managed binaries in the same dir.

const codexLauncherName = "codex-hook"

func init() { notifier.CodexHookExecutable = codexLauncher }

// codexLauncher returns the path Codex's hooks run for exe, and with apply
// writes the launcher there when it does not already name exe. Windows, a
// development build (not a managed name) and a managed name with no file keep
// exe itself, as before.
func codexLauncher(exe string, apply bool) (string, error) {
	if runtime.GOOS == "windows" || !filepath.IsAbs(exe) {
		return exe, nil
	}
	if _, ok := managedBinaryDigest(exe); !ok {
		return exe, nil
	}
	if _, err := os.Lstat(exe); os.IsNotExist(err) {
		return exe, nil
	}
	dir := filepath.Dir(exe)
	path := filepath.Join(dir, codexLauncherName)
	if !apply {
		return path, nil
	}
	if strings.ContainsAny(exe, "'\n\r\x00") {
		return "", errors.New("unsafe_launcher_target")
	}
	if err := privatePath(dir, true); err != nil {
		return "", err
	}
	if err := privatePath(exe, false); err != nil {
		return "", err
	}
	f, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, 64*1024*1024+1))
	f.Close()
	if err != nil || len(data) > 64*1024*1024 || !matchesManagedBinary(exe, data) {
		return "", errors.New("binary_digest_mismatch")
	}
	want := []byte(codexLauncherScript(exe))
	if old, err := os.ReadFile(path); err == nil {
		if err := privatePath(path, false); err != nil {
			return "", errors.New("unsafe_launcher")
		}
		if bytes.Equal(old, want) {
			return path, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".codex-hook-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Chmod(0700); err == nil {
		_, err = tmp.Write(want)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	return path, privatePath(path, false)
}

// removeCodexLauncher removes the launcher after Codex's hooks were
// uninstalled: only our own (private, with our header), never anything else
// at that path.
func removeCodexLauncher(dir string) {
	path := filepath.Join(dir, codexLauncherName)
	if privatePath(path, false) != nil {
		return
	}
	if b, err := os.ReadFile(path); err == nil && bytes.HasPrefix(b, []byte(codexLauncherScript("")[:60])) {
		os.Remove(path)
	}
}

// codexLauncherScript runs exe with the hook's arguments, stdin and
// environment (exec keeps the pid, so codexOwner still sees Codex as the
// parent). A target that is missing, a symlink or not the user's own gets the
// neutral hook answer instead.
func codexLauncherScript(exe string) string {
	return "#!/bin/sh\n" +
		"# Shinphony Hook: Codex's hooks run this fixed path, so one /hooks review\n" +
		"# lasts across Hook updates. Each update points it at the new managed binary.\n" +
		"exe='" + exe + "'\n" +
		"if [ ! -f \"$exe\" ] || [ -L \"$exe\" ] || [ ! -O \"$exe\" ]; then echo '{}'; exit 0; fi\n" +
		"exec \"$exe\" \"$@\"\n"
}

//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeHome is a "real" home with the dirs the lab must never write: the agent
// configs and the Hook's own state and pairings.
func fakeHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{".claude", ".codex", ".gemini/config", ".shinphony-agent", ".shinphony-notify"} {
		if err = os.MkdirAll(filepath.Join(home, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestLabGuardRealRoots(t *testing.T) {
	home := fakeHome(t)
	other := fakeHome(t)
	roots := labRealRoots(home, other)
	for _, h := range []string{home, other} {
		for _, d := range []string{".claude", ".codex", ".gemini", ".shinphony-agent", ".shinphony-notify"} {
			found := false
			for _, r := range roots {
				if r == filepath.Join(h, d) {
					found = true
				}
			}
			if !found {
				t.Errorf("real roots %v miss %s", roots, filepath.Join(h, d))
			}
		}
	}
}

func TestLabGuardRefusesRealPaths(t *testing.T) {
	home := fakeHome(t)
	roots := labRealRoots(home)
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Symlinks inside the scratch area that lead into the real dirs.
	os.Symlink(filepath.Join(home, ".codex"), filepath.Join(scratch, "codex-link"))
	os.Symlink(filepath.Join(scratch, "codex-link"), filepath.Join(scratch, "chain"))
	os.Symlink(filepath.Join(home, ".shinphony-agent"), filepath.Join(scratch, "state-link"))
	os.Symlink(home, filepath.Join(scratch, "home-link"))

	ok := []string{
		filepath.Join(scratch, "sandbox", "claude"),
		filepath.Join(scratch, "sandbox", "state"),
		filepath.Join(scratch, "not", "yet", "there"),
		filepath.Join(home, "not-a-real-root", "x"),
		filepath.Join(home, ".claudex"), // a sibling with a shared prefix is not under .claude
	}
	for _, p := range ok {
		if err := labGuard(roots, map[string]string{"p": p}); err != nil {
			t.Errorf("%s refused: %v", p, err)
		}
	}
	refused := map[string]string{
		"under .claude":            filepath.Join(home, ".claude", "settings.json"),
		"the root itself":          filepath.Join(home, ".shinphony-notify"),
		"agy config":               filepath.Join(home, ".gemini", "config", "hooks.json"),
		"symlink to .codex":        filepath.Join(scratch, "codex-link", "config.toml"),
		"symlink chain":            filepath.Join(scratch, "chain"),
		"missing under a symlink":  filepath.Join(scratch, "state-link", "new", "state.db"),
		"via a symlinked home":     filepath.Join(scratch, "home-link", ".claude", "hooks"),
		"dotdot into a real root":  filepath.Join(scratch, "sandbox", "..", "home-link", ".shinphony-agent"),
		"an ancestor of real dirs": home,
		"home through a symlink":   filepath.Join(scratch, "home-link"),
		"relative path":            "sandbox/state",
	}
	if runtime.GOOS == "darwin" {
		// APFS is case-insensitive by default: .CLAUDE is .claude.
		refused["case variant"] = filepath.Join(home, ".CLAUDE", "settings.json")
	}
	for name, p := range refused {
		err := labGuard(roots, map[string]string{"state": p})
		if err == nil {
			t.Errorf("%s: %s accepted", name, p)
			continue
		}
		if !strings.Contains(err.Error(), "state") {
			t.Errorf("%s: error %q does not name the path's role", name, err)
		}
	}
}

// The one exception (Astra, 2026-11-20): Claude may read its real config dir
// for the login only. Everything the lab writes stays outside it, and the
// lab-owned logins of the other agents must be outside every real root.
func TestLabGuardAuthOnlyException(t *testing.T) {
	home := fakeHome(t)
	roots := labRealRoots(home)
	scratch, _ := filepath.EvalSymlinks(t.TempDir())
	s := labSandboxPaths{
		Root:       filepath.Join(scratch, "run"),
		Writes:     map[string]string{"claude settings": filepath.Join(scratch, "run", "claude", "settings.json")},
		ClaudeAuth: filepath.Join(home, ".claude"),
		LabAuth:    map[string]string{"codex": filepath.Join(scratch, "auth", "codex")},
	}
	if err := s.check(roots, filepath.Join(home, ".claude")); err != nil {
		t.Fatalf("valid sandbox refused: %v", err)
	}
	bad := s
	bad.ClaudeAuth = filepath.Join(home, ".codex")
	if bad.check(roots, filepath.Join(home, ".claude")) == nil {
		t.Error("Claude auth dir other than the real Claude dir accepted")
	}
	bad = s
	bad.LabAuth = map[string]string{"codex": filepath.Join(home, ".codex")}
	if bad.check(roots, filepath.Join(home, ".claude")) == nil {
		t.Error("a lab-owned login inside the real ~/.codex accepted")
	}
	bad = s
	bad.Writes = map[string]string{"claude settings": filepath.Join(home, ".claude", "settings.json")}
	if bad.check(roots, filepath.Join(home, ".claude")) == nil {
		t.Error("a write into the real Claude dir accepted because Claude auth may read it")
	}
	bad = s
	bad.Root = filepath.Join(home, ".claude", "lab")
	if bad.check(roots, filepath.Join(home, ".claude")) == nil {
		t.Error("a sandbox root inside the real Claude dir accepted")
	}
}

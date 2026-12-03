//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// The lab's safety rule (P3 plan, part 1): nothing the lab creates, installs
// or writes may resolve under the user's real agent configs (~/.claude,
// ~/.codex, agy's ~/.gemini) or the Hook's real state and pairings
// (~/.shinphony-agent, ~/.shinphony-notify), whatever symlinks, "..", or case
// variants lead there. The only exception: Claude keeps its login in its real
// config dir, so the Claude process may read that dir; the lab never writes it.

// labRealRootNames are the dirs under a home the lab must never write.
var labRealRootNames = []string{".claude", ".codex", ".gemini", stateDirectoryName, credentialsDirectoryName}

// labRealRoots lists the real dirs under every home that may be the user's:
// $HOME at start and the passwd entry's home (they differ when HOME was
// changed before the lab started).
func labRealRoots(homes ...string) []string {
	var roots []string
	seen := map[string]bool{}
	for _, h := range homes {
		if h == "" || !filepath.IsAbs(h) {
			continue
		}
		for _, name := range labRealRootNames {
			r := filepath.Join(filepath.Clean(h), name)
			if !seen[r] {
				seen[r] = true
				roots = append(roots, r)
			}
		}
	}
	return roots
}

// labResolve follows every symlink on the path, one component at a time, so a
// ".." applies to the resolved parent as the kernel does. The first missing
// component ends the walk: the rest will be created under what exists.
func labResolve(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", errors.New("not an absolute path")
	}
	parts := strings.Split(strings.TrimPrefix(p, string(filepath.Separator)), string(filepath.Separator))
	cur := string(filepath.Separator)
	for i, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		resolved, err := filepath.EvalSymlinks(next)
		if err != nil {
			if os.IsNotExist(err) {
				// The rest does not exist yet: it will be created under cur.
				rest := filepath.Join(append([]string{next}, parts[i+1:]...)...)
				return filepath.Clean(rest), nil
			}
			return "", err
		}
		cur = resolved
	}
	return cur, nil
}

// labUnder reports whether p is root or inside it. Darwin's default volume is
// case-insensitive, so there the comparison is too.
func labUnder(p, root string) bool {
	if runtime.GOOS == "darwin" {
		p, root = strings.ToLower(p), strings.ToLower(root)
	}
	if p == root {
		return true
	}
	return strings.HasPrefix(p, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator))
}

// labResolvedRoots resolves the real roots once (a real root may itself be a
// symlink, e.g. ~/.claude -> a synced folder); both forms count.
func labResolvedRoots(roots []string) []string {
	var out []string
	for _, r := range roots {
		out = append(out, r)
		if resolved, err := labResolve(r); err == nil && resolved != r {
			out = append(out, resolved)
		}
	}
	return out
}

// labGuard refuses when any path (role -> path) is relative, or resolves under
// a real root, or is an ancestor of one (writing there could reach it).
func labGuard(realRoots []string, paths map[string]string) error {
	roots := labResolvedRoots(realRoots)
	roles := make([]string, 0, len(paths))
	for role := range paths {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	for _, role := range roles {
		p := paths[role]
		resolved, err := labResolve(p)
		if err != nil {
			return fmt.Errorf("lab refused: %s %q: %v", role, p, err)
		}
		for _, r := range roots {
			if labUnder(resolved, r) {
				return fmt.Errorf("lab refused: %s %q resolves to %q, under the real %s", role, p, resolved, r)
			}
			if labUnder(r, resolved) {
				return fmt.Errorf("lab refused: %s %q resolves to %q, which contains the real %s", role, p, resolved, r)
			}
		}
	}
	return nil
}

// labSandboxPaths is what one run touches.
type labSandboxPaths struct {
	// Root holds everything the run creates.
	Root string
	// Writes are the paths the lab creates or the agents' hooks write: config
	// dirs, Hook state, pairings, the scratch repo.
	Writes map[string]string
	// ClaudeAuth is the dir the Claude process reads its login from: the real
	// Claude config dir and nothing else (read only, never in Writes).
	ClaudeAuth string
	// LabAuth are the lab-owned logins (codex, agy): outside every real root.
	LabAuth map[string]string
}

// check applies the guard to a run: claudeReal is the user's real Claude
// config dir, the only place ClaudeAuth may point.
func (s labSandboxPaths) check(realRoots []string, claudeReal string) error {
	all := map[string]string{"sandbox root": s.Root}
	for role, p := range s.Writes {
		all[role] = p
	}
	for agent, p := range s.LabAuth {
		all[agent+" lab login"] = p
	}
	if err := labGuard(realRoots, all); err != nil {
		return err
	}
	if s.ClaudeAuth != "" {
		got, err1 := labResolve(s.ClaudeAuth)
		want, err2 := labResolve(claudeReal)
		if err1 != nil || err2 != nil || !labUnder(got, want) || !labUnder(want, got) {
			return fmt.Errorf("lab refused: Claude auth dir %q is not the real Claude config dir %q", s.ClaudeAuth, claudeReal)
		}
	}
	return nil
}

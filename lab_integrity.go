//go:build !windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The real-world integrity check (round 03, Astra), on top of sandbox-exec:
// the lab hashes the user's real agent configs and Hook config/credentials
// before and after the run, and reads the real Hook's trace (read only) for
// any record of the run's sessions or events. Any change fails the run
// loudly.

// labWorld is the hashed state of the user's real configs.
type labWorld map[string]string

// labRealFiles: the real ~/.codex config.toml and hooks.json, every
// ~/.claude/settings*.json, everything under the Hook's credentials dir and
// its lifecycle/updates dirs, and the names in its state dir (a new managed
// binary or file shows; the busy state.db and trace are not hashed).
func labSnapshot(homes []string) labWorld {
	w := labWorld{}
	hash := func(p string) {
		raw, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				w[p] = "absent"
			} else {
				w[p] = "unreadable"
			}
			return
		}
		sum := sha256.Sum256(raw)
		w[p] = hex.EncodeToString(sum[:])
	}
	walk := func(dir string) {
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				hash(p)
			}
			return nil
		})
	}
	for _, home := range homes {
		hash(filepath.Join(home, ".codex", "config.toml"))
		hash(filepath.Join(home, ".codex", "hooks.json"))
		settings, _ := filepath.Glob(filepath.Join(home, ".claude", "settings*.json"))
		for _, p := range settings {
			hash(p)
		}
		walk(filepath.Join(home, credentialsDirectoryName))
		state := filepath.Join(home, stateDirectoryName)
		walk(filepath.Join(state, "lifecycle"))
		walk(filepath.Join(state, "updates"))
		if entries, err := os.ReadDir(state); err == nil {
			var names []string
			for _, e := range entries {
				// SQLite's side files come and go with the real Hook's
				// own writes.
				if n := e.Name(); n != "state.db-shm" && n != "state.db-wal" && n != "state.db-journal" {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			w[state+" (names)"] = strings.Join(names, "\n")
		}
	}
	return w
}

// labUntouched compares two snapshots and reads the real Hook's trace for
// records of this run's sessions or events since `since`.
func labUntouched(before, after labWorld, homes []string, lab []traceRecord, since time.Time) []string {
	var out []string
	for p, h := range before {
		if after[p] != h {
			if strings.HasSuffix(p, " (names)") {
				out = append(out, fmt.Sprintf("%s changed during the run: %s", p, labNamesDiff(h, after[p])))
				continue
			}
			out = append(out, fmt.Sprintf("%s changed during the run", p))
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			out = append(out, fmt.Sprintf("%s appeared during the run", p))
		}
	}
	ids := map[string]bool{}
	for _, r := range lab {
		if r.Event != "" {
			ids[r.Event] = true
		}
		if r.Session != "" {
			ids[r.Session] = true
		}
	}
	for _, home := range homes {
		recs, _ := readTraceRing(filepath.Join(home, stateDirectoryName))
		for _, r := range recs {
			at, err := time.Parse(time.RFC3339Nano, r.At)
			if err != nil || at.Before(since) {
				continue
			}
			if ids[r.Event] || ids[r.Session] {
				out = append(out, fmt.Sprintf("the real Hook traced %s %s of this run (%s)", r.Step, shortTraceID(r.Event), home))
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// labNamesDiff names what appeared (+) and went (-) between two name lists.
func labNamesDiff(before, after string) string {
	had := map[string]bool{}
	for _, n := range strings.Split(before, "\n") {
		had[n] = true
	}
	has := map[string]bool{}
	var diff []string
	for _, n := range strings.Split(after, "\n") {
		has[n] = true
		if !had[n] {
			diff = append(diff, "+"+n)
		}
	}
	for n := range had {
		if !has[n] {
			diff = append(diff, "-"+n)
		}
	}
	sort.Strings(diff)
	return strings.Join(diff, " ")
}

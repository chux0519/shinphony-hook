//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A lab run that is stopped (a signal, a crash, its own terminal killed) must
// leave a record of exactly what it made, so that a later `lab --cleanup DIR`
// removes those and nothing else (incident 2026-11-20 17:11: a cleanup picked
// hc addresses by grepping `hc ls` text and killed terminals it did not make).
//
// The manifest is DIR/lab-cleanup-<pid>-<run>.json. It is written before the
// lab writes anything else of the run, rewritten at each terminal the lab
// creates, and removed when the run cleaned up after itself.

const labManifestPrefix = "lab-cleanup-"

// labCreated is one terminal the lab made, as hc answered it. CreatedMS and
// Name tell a reused address from ours.
type labCreated struct {
	Address   string `json:"address"`
	Name      string `json:"name"`
	Parent    string `json:"parent"`
	CreatedMS int64  `json:"created_ms"`
}

type labManifestData struct {
	PID       int          `json:"pid"`
	Run       string       `json:"run"`
	Started   time.Time    `json:"started"`
	Terminals []labCreated `json:"terminals"`
	// Dirs are the run's sandbox dirs (its root, and the Hook's dirs when
	// they live elsewhere): removed by the run unless --keep.
	Dirs []string `json:"dirs,omitempty"`
}

// labManifest is the run's manifest file ("" path: none is kept).
type labManifest struct {
	mu   sync.Mutex
	path string
	data labManifestData
}

func newLabManifest(dir, run string) (*labManifest, error) {
	if dir == "" {
		return &labManifest{}, nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	m := &labManifest{
		path: filepath.Join(dir, fmt.Sprintf("%s%d-%s.json", labManifestPrefix, os.Getpid(), run)),
		data: labManifestData{PID: os.Getpid(), Run: run, Started: time.Now().UTC()},
	}
	return m, m.write()
}

// write replaces the file atomically (a reader never sees half a manifest).
func (m *labManifest) write() error {
	if m == nil || m.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(m.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	if err = os.WriteFile(tmp, append(raw, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}

func (m *labManifest) addTerminal(t labCreated) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data.Terminals = append(m.data.Terminals, t)
	return m.write()
}

func (m *labManifest) setDirs(dirs ...string) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data.Dirs = nil
	for _, d := range dirs {
		if d != "" {
			m.data.Dirs = append(m.data.Dirs, d)
		}
	}
	return m.write()
}

// done removes the manifest: the run cleaned up after itself.
func (m *labManifest) done() {
	if m == nil || m.path == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	os.Remove(m.path)
}

// labHcRow is what the cleanup reads of a terminal.
type labHcRow struct {
	Address   string  `json:"address"`
	Name      *string `json:"name"`
	Parent    *string `json:"parent"`
	State     string  `json:"state"`
	CreatedMS int64   `json:"created_ms"`
}

func (m *labMux) get(ctx context.Context, address string) (labHcRow, error) {
	var r labHcRow
	out, err := m.run(ctx, "get", address, "--json")
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal(out, &r); err != nil {
		return r, err
	}
	if r.Address != address {
		return r, fmt.Errorf("hc get %s answered %q", address, r.Address)
	}
	return r, nil
}

// ours: the row is the terminal the lab made (same address, name and
// creation time). A missing name or time in the record never matches.
func (c labCreated) ours(r labHcRow) bool {
	return c.Address != "" && r.Address == c.Address && c.CreatedMS > 0 && r.CreatedMS == c.CreatedMS &&
		r.Name != nil && *r.Name == c.Name
}

// labCleanupCLI is `lab --cleanup DIR...`: it removes what stopped runs left,
// as their manifests in DIR list it, and nothing else.
func labCleanupCLI(dirs []string, stdout, stderr io.Writer) int {
	if len(dirs) == 0 {
		fmt.Fprintln(stderr, labUsage())
		return 2
	}
	mux, err := newLabMux(os.Getenv("HOME"))
	if err != nil && !strings.Contains(err.Error(), "HC_TERMINAL_ID") {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if mux == nil {
		// Cleanup does not start terminals: no parent is needed.
		hc, lerr := labLookHc()
		if lerr != nil {
			fmt.Fprintln(stderr, lerr)
			return 2
		}
		mux = &labMux{hc: hc, env: os.Environ()}
	}
	code := 0
	for _, d := range dirs {
		if err := labCleanup(d, mux, labRealRoots(labRealHomes()...), stdout); err != nil {
			fmt.Fprintln(stderr, err)
			code = 1
		}
	}
	return code
}

// labPIDAlive: the process exists (it may be another's after a reuse; the
// cleanup then waits, which is the safe side).
func labPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// labCleanup handles every manifest in dir. It prints each terminal and dir
// with what it does to it before it acts.
func labCleanup(dir string, mux *labMux, realRoots []string, out io.Writer) error {
	files, err := filepath.Glob(filepath.Join(dir, labManifestPrefix+"*.json"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	if len(files) == 0 {
		fmt.Fprintf(out, "lab cleanup %s: no manifest, nothing to do\n", dir)
		return nil
	}
	var failed []string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			failed = append(failed, f+": "+err.Error())
			continue
		}
		var data labManifestData
		if err = json.Unmarshal(raw, &data); err != nil {
			failed = append(failed, f+": "+err.Error())
			continue
		}
		if data.PID != os.Getpid() && labPIDAlive(data.PID) {
			fmt.Fprintf(out, "%s: the lab (pid %d) is still running and cleans up itself: left alone\n", f, data.PID)
			continue
		}
		ctx := context.Background()
		type step struct {
			t      labCreated
			action string
		}
		var steps []step
		for i := len(data.Terminals) - 1; i >= 0; i-- {
			t := data.Terminals[i]
			r, gerr := mux.get(ctx, t.Address)
			switch {
			case gerr != nil:
				steps = append(steps, step{t, "gone"})
			case !t.ours(r):
				steps = append(steps, step{t, "not ours (address reused): left alone"})
			case r.State == "live":
				steps = append(steps, step{t, "kill, rm"})
			default:
				steps = append(steps, step{t, "rm"})
			}
		}
		fmt.Fprintf(out, "%s (run %s, pid %d):\n", f, data.Run, data.PID)
		for _, s := range steps {
			fmt.Fprintf(out, "  terminal %s (%s, parent %s): %s\n", s.t.Address, s.t.Name, s.t.Parent, s.action)
		}
		ok := true
		var dirs []string
		for _, d := range data.Dirs {
			if !filepath.IsAbs(d) || !strings.HasPrefix(filepath.Base(d), "lab-") && !strings.HasPrefix(filepath.Base(d), "replay-") {
				fmt.Fprintf(out, "  dir %s: not a lab sandbox: left alone\n", d)
				ok = false
				failed = append(failed, d+": not a lab sandbox")
				continue
			}
			if gerr := labGuard(realRoots, map[string]string{"removed": d}); gerr != nil {
				fmt.Fprintf(out, "  dir %s: refused by the guard (%v)\n", d, gerr)
				ok = false
				failed = append(failed, d+": "+gerr.Error())
				continue
			}
			fmt.Fprintf(out, "  dir %s: remove\n", d)
			dirs = append(dirs, d)
		}
		for _, s := range steps {
			switch s.action {
			case "kill, rm":
				if !mux.kill(s.t.Address) {
					ok = false
					failed = append(failed, s.t.Address+": still live after kill")
					continue
				}
				fallthrough
			case "rm":
				mux.run(ctx, "rm", s.t.Address)
			}
		}
		for _, p := range labStopProcs(dirs) {
			fmt.Fprintf(out, "  ended process %s (it ran from the run's sandbox)\n", p)
		}
		for _, d := range dirs {
			if rerr := os.RemoveAll(d); rerr != nil {
				ok = false
				failed = append(failed, d+": "+rerr.Error())
			}
		}
		if ok {
			os.Remove(f)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("lab cleanup %s: %s", dir, strings.Join(failed, "; "))
	}
	return nil
}

// labStopProcs ends every process whose executable lives under one of dirs
// (a run's sandbox): an agent's helper that outlived the run, such as codex's
// background app-server, which runs from CODEX_HOME. Nothing outside the
// run's own dirs is touched. It answers what it ended.
func labStopProcs(dirs []string) []string {
	var roots []string
	for _, d := range dirs {
		if d != "" && filepath.IsAbs(d) && len(d) > 8 {
			roots = append(roots, labPathForms(d)...)
		}
	}
	if len(roots) == 0 {
		return nil
	}
	out, err := exec.Command("/bin/ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return nil
	}
	var pids []int
	var ended []string
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || pid == os.Getpid() || pid <= 1 {
			continue
		}
		for _, r := range roots {
			if labUnder(f[1], r) && f[1] != r {
				pids = append(pids, pid)
				ended = append(ended, fmt.Sprintf("%d %s", pid, f[1]))
				break
			}
		}
	}
	for _, p := range pids {
		syscall.Kill(p, syscall.SIGTERM)
	}
	for n := 0; n < 20 && len(pids) > 0; n++ {
		time.Sleep(150 * time.Millisecond)
		live := pids[:0]
		for _, p := range pids {
			if syscall.Kill(p, 0) == nil {
				live = append(live, p)
			}
		}
		pids = live
	}
	for _, p := range pids {
		syscall.Kill(p, syscall.SIGKILL)
	}
	return ended
}

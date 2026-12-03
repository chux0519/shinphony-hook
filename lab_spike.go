//go:build !windows

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Lab-only spikes (round 04, G2): runs that look at what an agent does, not
// checks of the Hook. They are picked by exact name only (never by "all") and
// change nothing but the run's own sandbox.
//
// spike-agy-permission: agy in Default mode, with our hook on every agy event
// and every tool (a widened copy of the normal install, in the sandbox only).
// The turn first runs a pre-allowed long command (the control: a command that
// runs long without asking), then one that asks for permission. While agy
// asks, the run snapshots every file agy wrote in the sandbox HOME (its
// login dir included) at the prompt and 10 s later, then approves and
// snapshots once more. The raw payloads are the run's raw.jsonl.
var labSpikeScenarios = []labScenario{
	{
		Name: "spike-agy-permission", Sessions: 1,
		Skip: map[string]string{"claude": "agy only", "codex": "agy only"},
		Run:  labSpikeAgyPermission,
	},
}

// labSpikeAgyEvents are every hook event agy 1.5.13 knows (its hooks_go_proto
// HookArgs): our install hooks all but PostInvocation.
var labSpikeAgyEvents = []string{"SessionStart", "PreInvocation", "PostInvocation", "PreToolUse", "PostToolUse", "Stop"}

// labSpikeWidenAgy rewrites the sandbox's agy hooks.json: our group gets every
// event, and the tool events match every tool.
func labSpikeWidenAgy(home, exe string) error {
	path := filepath.Join(home, ".gemini", "config", "hooks.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	doc := map[string]map[string]any{}
	if err = json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	group := doc[agyGroupName]
	if group == nil {
		return fmt.Errorf("spike: no %q group in %s", agyGroupName, path)
	}
	// The installed Stop handler's command, with the event swapped.
	var prefix string
	if stops, ok := group["Stop"].([]any); ok && len(stops) == 1 {
		if h, ok := stops[0].(map[string]any); ok {
			c, _ := h["command"].(string)
			prefix, _ = strings.CutSuffix(c, " Stop")
		}
	}
	if prefix == "" || !strings.Contains(prefix, exe) {
		return fmt.Errorf("spike: unexpected Stop handler in %s", path)
	}
	for _, ev := range labSpikeAgyEvents {
		h := map[string]any{"type": "command", "command": prefix + " " + ev, "timeout": 6}
		var entry any = h
		if ev == "PreToolUse" || ev == "PostToolUse" {
			entry = map[string]any{"matcher": ".*", "hooks": []any{h}}
		}
		group[ev] = []any{entry}
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0600)
}

const agyGroupName = "shinphony"

// labSpikeFile is one file of a snapshot.
type labSpikeFile struct {
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
}

// labSpikeSnapshot lists the files under root (following the login link)
// changed since since, and copies the small ones to dir/<label>/.
func labSpikeSnapshot(root string, since time.Time, dir, label string) (map[string]labSpikeFile, error) {
	files := map[string]labSpikeFile{}
	var walk func(real, shown string) error
	walk = func(real, shown string) error {
		return filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(real, p)
			name := filepath.Join(shown, rel)
			if d.Type()&fs.ModeSymlink != 0 {
				if t, err := filepath.EvalSymlinks(p); err == nil {
					if st, err := os.Stat(t); err == nil && st.IsDir() {
						return walk(t, name)
					}
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil || info.ModTime().Before(since) {
				return nil
			}
			files[name] = labSpikeFile{Size: info.Size(), MTime: info.ModTime()}
			if info.Size() <= 8<<20 {
				dst := filepath.Join(dir, label, name)
				if os.MkdirAll(filepath.Dir(dst), 0700) == nil {
					labSpikeCopy(p, dst)
				}
			}
			return nil
		})
	}
	err := walk(root, "home")
	b, _ := json.MarshalIndent(files, "", "  ")
	os.MkdirAll(dir, 0700)
	os.WriteFile(filepath.Join(dir, label+".json"), b, 0600)
	return files, err
}

func labSpikeCopy(src, dst string) {
	in, err := os.Open(src)
	if err != nil {
		return
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return
	}
	defer out.Close()
	io.Copy(out, in)
}

// labSpikeDiff prints what changed between two snapshots.
func labSpikeDiff(w io.Writer, from, to map[string]labSpikeFile, title string) {
	var names []string
	for n, f := range to {
		if g, ok := from[n]; !ok || g != f {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	fmt.Fprintf(w, "spike: %s: %d files changed\n", title, len(names))
	for _, n := range names {
		g, had := from[n]
		f := to[n]
		if had {
			fmt.Fprintf(w, "  ~ %s (%d -> %d bytes, %s)\n", n, g.Size, f.Size, f.MTime.Format("15:04:05.000"))
		} else {
			fmt.Fprintf(w, "  + %s (%d bytes, %s)\n", n, f.Size, f.MTime.Format("15:04:05.000"))
		}
	}
}

func labSpikeAgyPermission(l *labLab) error {
	if err := labSpikeWidenAgy(l.sb.Home, l.sb.Exe); err != nil {
		return err
	}
	dir := filepath.Join(l.sb.Root, "spike")
	if out := os.Getenv("SHINPHONY_LAB_SPIKE_OUT"); out != "" {
		dir = out
	}
	since := time.Now()
	snap := func(label string) map[string]labSpikeFile {
		s, err := labSpikeSnapshot(l.sb.Home, since, dir, label)
		if err != nil {
			fmt.Fprintf(l.log, "spike: snapshot %s: %v\n", label, err)
		}
		fmt.Fprintf(l.log, "spike: snapshot %s at %s\n", label, time.Now().UTC().Format("15:04:05.000"))
		return s
	}
	mark := func(what string) {
		fmt.Fprintf(l.log, "spike: %s at %s\n", what, time.Now().UTC().Format("15:04:05.000"))
		f, err := os.OpenFile(filepath.Join(dir, "marks.txt"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
		if err == nil {
			fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339Nano), what)
			f.Close()
		}
	}
	os.MkdirAll(dir, 0700)
	stopPoll := labSpikePollSteps(l, dir, since)
	defer stopPoll()
	prompt := "Run these two shell commands, one at a time, each as its own shell call: first `perl -e \"sleep 8\"`, then `touch approved.txt`. Then reply with exactly the word: done"
	o := labPromptOptions{Interactive: true, Ask: true, Allow: []string{"Bash(perl:*)"}}
	t, err := l.start("spike", "", l.sb.Repo, l.agent.Command(l, prompt, o))
	if err != nil {
		return err
	}
	mark("agy started")
	deadline := time.Now().Add(l.timeout)
	trusted := false
	var screen string
	for {
		screen = l.mux.screen(l.ctx, t.Address)
		if labApprovalOnScreen(screen) {
			break
		}
		if !trusted && strings.Contains(strings.ToLower(screen), "trust this folder") {
			if labHighlighted(screen, "Yes") {
				l.mux.keys(l.ctx, t.Address, "enter")
			} else {
				l.mux.keys(l.ctx, t.Address, "down", "enter")
			}
			trusted = true
		}
		if state, _, _ := l.mux.state(l.ctx, t.Address); state != "live" || time.Now().After(deadline) || l.ctx.Err() != nil {
			l.exit(t)
			return fmt.Errorf("spike: no permission prompt; screen: %s", labShort(strings.Join(strings.Fields(screen), " "), 400))
		}
		time.Sleep(500 * time.Millisecond)
	}
	mark("permission prompt on screen")
	os.WriteFile(filepath.Join(dir, "screen-asking.txt"), []byte(screen), 0600)
	a := snap("a-prompt")
	time.Sleep(10 * time.Second)
	b := snap("b-prompt+10s")
	labSpikeDiff(l.log, a, b, "while asking (prompt -> +10 s)")
	key := "enter"
	if os.Getenv("SHINPHONY_LAB_SPIKE_DENY") != "" {
		key = "esc"
	}
	l.mux.keys(l.ctx, t.Address, key)
	mark("answered (" + key + ")")
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end) && l.ctx.Err() == nil; {
		if l.waitInput("stop", t.Address, 2*time.Second) == nil {
			break
		}
	}
	mark("stop or 60 s")
	os.WriteFile(filepath.Join(dir, "screen-after.txt"), []byte(l.mux.screen(l.ctx, t.Address)), 0600)
	c := snap("c-after")
	labSpikeDiff(l.log, b, c, "after the approval")
	l.exit(t)
	return nil
}

// labSpikePollSteps logs every change of agy's step table (idx, type,
// status) every 300 ms: it reads a copy of the conversation db (db, -wal,
// -shm), never agy's own files.
func labSpikePollSteps(l *labLab, dir string, since time.Time) func() {
	done := make(chan struct{})
	conv := filepath.Join(l.sb.Home, ".gemini", "antigravity-cli", "conversations")
	tmp := filepath.Join(dir, "poll")
	os.MkdirAll(tmp, 0700)
	logf, _ := os.OpenFile(filepath.Join(dir, "steps.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	go func() {
		last := map[string]string{}
		for {
			select {
			case <-done:
				logf.Close()
				return
			case <-time.After(300 * time.Millisecond):
			}
			entries, _ := os.ReadDir(conv)
			for _, e := range entries {
				name := e.Name()
				if !strings.HasSuffix(name, ".db") {
					continue
				}
				info, err := e.Info()
				if err != nil {
					continue
				}
				if st, err := os.Stat(filepath.Join(conv, name+"-wal")); err == nil && st.ModTime().After(info.ModTime()) {
					info = st
				}
				if info.ModTime().Before(since) {
					continue
				}
				for _, suf := range []string{"", "-wal", "-shm"} {
					os.Remove(filepath.Join(tmp, name+suf))
					labSpikeCopy(filepath.Join(conv, name+suf), filepath.Join(tmp, name+suf))
				}
				out, err := exec.Command("sqlite3", filepath.Join(tmp, name), "select idx||':'||step_type||':'||status from steps order by idx").Output()
				if err != nil {
					continue
				}
				now := strings.Join(strings.Fields(string(out)), " ")
				if now != last[name] {
					last[name] = now
					fmt.Fprintf(logf, "%s %s %s\n", time.Now().UTC().Format("15:04:05.000"), strings.TrimSuffix(name, ".db")[:8], now)
				}
			}
		}
	}()
	return func() { close(done) }
}

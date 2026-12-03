//go:build !windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The lab's recorded set (P3, part 9). `lab --record DIR` keeps a passing
// run as DIR/<agent>/<scenario>/: run.json (the lab's terminals with the hc
// rows the Hook read, the faults, the outcome) and payloads.jsonl (every raw
// hook payload the agent gave our hook, with the hook's env and cwd, in
// order). Both are redacted (review rule M84): no real home, user, host or
// path survives; the sandbox paths become placeholders that `lab --replay`
// maps onto its own sandbox. testdata/lab is the committed set.

const labRecordSchema = 1

// labRecording is run.json.
type labRecording struct {
	Schema   int    `json:"schema"`
	Agent    string `json:"agent"`
	Scenario string `json:"scenario"`
	// Recorded is the day of the run; Model the agent's model.
	Recorded  string             `json:"recorded"`
	Model     string             `json:"model,omitempty"`
	Pairing   string             `json:"pairing"`
	Faults    labFaults          `json:"faults"`
	Terminals []labRecTerminal   `json:"terminals"`
	Outcome   labRecordedOutcome `json:"outcome"`
	// AgySteps: agy's step-status timeline, offsets from the first payload
	// (lab_agy_steps.go).
	AgySteps []labAgyStep `json:"agySteps,omitempty"`
	// Payloads is payloads.jsonl, not part of run.json.
	Payloads []labRecPayload `json:"-"`
}

// labRecTerminal is one terminal the lab made, with the hc row the Hook read
// for it (display fields only, redacted).
type labRecTerminal struct {
	labTerminal
	Row *hcTerminal `json:"row,omitempty"`
}

// labRecordedOutcome is what the real run ended with: each check, and the
// pushes the phone got in order (category per push). A replay must match.
type labRecordedOutcome struct {
	Checks []labCheck `json:"checks"`
	Pushes []string   `json:"pushes"`
}

// labRecPayload is one line of payloads.jsonl: lab-raw.jsonl with the time
// as an offset from the first payload.
type labRecPayload struct {
	OffsetMS int64             `json:"offsetMs"`
	Kind     string            `json:"kind"`
	Args     []string          `json:"args,omitempty"`
	Raw      string            `json:"raw"`
	Env      map[string]string `json:"env,omitempty"`
	Cwd      string            `json:"cwd,omitempty"`
}

// The placeholders a recording holds instead of the sandbox's paths.
const (
	labPhRepo    = "<repo>"
	labPhSandbox = "<sandbox>"
	labPhHome    = "<home>"
	labPhDashed  = "<sandbox-dashed>"
	labPhTmp     = "<tmp>"
	labPhSocket  = "<hc-socket>"
	labPhUser    = "<user>"
	labPhHost    = "<host>"
)

// labRedactor replaces every known real string with its placeholder.
type labRedactor struct{ pairs [][2]string }

// labDashed is a path the way Claude names its per-project dirs: every
// character that is not a letter or digit becomes '-'.
func labDashed(p string) string {
	return regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(p, "-")
}

func newLabRedactor(sb *labSandbox, sockets []string) *labRedactor {
	r := &labRedactor{}
	add := func(from, to string) {
		if from != "" && len(from) > 2 {
			r.pairs = append(r.pairs, [2]string{from, to})
		}
	}
	for _, s := range sockets {
		add(s, labPhSocket)
	}
	// The repo is under the root: the longer path goes first.
	for _, form := range labPathForms(sb.Repo) {
		add(form, labPhRepo)
		add(labDashed(form), labPhDashed+"-repo")
	}
	// The Hook's dirs and HOME keep their place in the sandbox's layout
	// (<sandbox>/state, <sandbox>/pairings, <sandbox>/home) wherever the run
	// put them.
	if sb.HookRoot != "" {
		for _, form := range labPathForms(sb.HookRoot) {
			add(form, labPhSandbox)
		}
	}
	for _, form := range labPathForms(sb.Root) {
		add(form, labPhSandbox)
		add(labDashed(form), labPhDashed)
	}
	for _, h := range sb.RealHomes {
		for _, form := range labPathForms(h) {
			add(form, labPhHome)
			add(labDashed(form), labPhDashed+"-home")
		}
	}
	for _, t := range []string{"/private/tmp", "/tmp", os.TempDir()} {
		add(strings.TrimSuffix(t, "/"), labPhTmp)
	}
	if u, err := user.Current(); err == nil {
		add(u.Username, labPhUser)
	}
	if h, err := os.Hostname(); err == nil {
		add(strings.TrimSuffix(h, ".local"), labPhHost)
	}
	// Longest first, so a path wins over any part of it.
	sort.SliceStable(r.pairs, func(i, j int) bool { return len(r.pairs[i][0]) > len(r.pairs[j][0]) })
	return r
}

// labPathForms: a path as given and resolved, with and without darwin's
// /private prefix.
func labPathForms(p string) []string {
	forms := map[string]bool{p: true}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		forms[r] = true
	}
	for f := range forms {
		if rest, ok := strings.CutPrefix(f, "/private/"); ok {
			forms["/"+rest] = true
		} else if strings.HasPrefix(f, "/var/") || strings.HasPrefix(f, "/tmp/") {
			forms["/private"+f] = true
		}
	}
	var out []string
	for f := range forms {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

func (r *labRedactor) text(s string) string {
	for _, p := range r.pairs {
		s = strings.ReplaceAll(s, p[0], p[1])
	}
	return s
}

// labRedactionProblems finds what the redaction must never leave: absolute
// paths under a user's or the system's dirs, and the extra strings given (the
// user and host names of the machine that checks).
var labRealPathRE = regexp.MustCompile(`(^|[^A-Za-z0-9_<>.-])(/Users/|/home/|/root/|/var/|/private/|/Volumes/|/tmp/|/opt/|/mnt/|[A-Za-z]:\\\\Users)`)

func labRedactionProblems(name string, body []byte, extra []string) []string {
	var out []string
	for n, line := range strings.Split(string(body), "\n") {
		if m := labRealPathRE.FindString(line); m != "" {
			out = append(out, fmt.Sprintf("%s:%d: a real path (%s…)", name, n+1, strings.TrimSpace(m)))
		}
		for _, x := range extra {
			if len(x) >= 3 && regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])`+regexp.QuoteMeta(x)+`($|[^A-Za-z0-9])`).MatchString(line) {
				out = append(out, fmt.Sprintf("%s:%d: names %q", name, n+1, x))
			}
		}
	}
	return out
}

// labLocalNames are this machine's user and host names, for the check.
func labLocalNames() []string {
	var out []string
	if u, err := user.Current(); err == nil {
		out = append(out, u.Username)
		if u.Name != "" {
			out = append(out, strings.Fields(u.Name)...)
		}
	}
	if h, err := os.Hostname(); err == nil {
		out = append(out, strings.TrimSuffix(h, ".local"))
	}
	return out
}

// labRecord builds the recording of a run.
func labRecord(run *labRun, checks []labCheck, phone labPhone, rows map[string]hcTerminal, model string) *labRecording {
	var sockets []string
	for _, p := range run.Raw {
		if s := p.Env["HC_TERMINAL_SOCKET"]; s != "" {
			sockets = append(sockets, s)
		}
	}
	red := newLabRedactor(run.Sandbox, sockets)
	rec := &labRecording{Schema: labRecordSchema, Agent: run.Agent, Scenario: run.Scenario.Name, Recorded: run.Started.UTC().Format("2006-01-02"),
		Model: model, Pairing: run.Sandbox.Pairing, Faults: run.Faults}
	for _, t := range run.Terminals {
		rt := labRecTerminal{labTerminal: t}
		if row, ok := rows[t.Address]; ok {
			rt.Row = labRecRow(row, red)
		}
		rec.Terminals = append(rec.Terminals, rt)
	}
	for _, c := range checks {
		c.Detail = red.text(c.Detail)
		rec.Outcome.Checks = append(rec.Outcome.Checks, c)
	}
	rec.Outcome.Pushes = []string{}
	for _, id := range phone.Order {
		rec.Outcome.Pushes = append(rec.Outcome.Pushes, pushString(phone.Pushes[id], "category"))
	}
	var first time.Time
	for n, p := range run.Raw {
		at, _ := time.Parse(time.RFC3339Nano, p.At)
		if n == 0 {
			first = at
		}
		rp := labRecPayload{OffsetMS: at.Sub(first).Milliseconds(), Kind: p.Kind, Raw: red.text(p.Raw), Cwd: red.text(p.Cwd), Env: map[string]string{}}
		for _, a := range p.Args {
			rp.Args = append(rp.Args, red.text(a))
		}
		for k, v := range p.Env {
			rp.Env[k] = red.text(v)
		}
		rec.Payloads = append(rec.Payloads, rp)
	}
	for _, s := range run.AgySteps {
		s.OffsetMS = s.At.Sub(first).Milliseconds()
		rec.AgySteps = append(rec.AgySteps, s)
	}
	return rec
}

// labRecRow keeps an hc row's identity and display fields, redacted: what
// the Hook reads to title and place a pane, nothing about the user's screen.
func labRecRow(t hcTerminal, red *labRedactor) *hcTerminal {
	row := &hcTerminal{Address: t.Address, Name: red.text(t.Name), State: "live", CreatedMS: t.CreatedMS, Cwd: red.text(t.Cwd), Parent: t.Parent}
	if where := hcString(t.Labels, "where"); where != "" {
		row.Labels = map[string]any{"where": red.text(where)}
	}
	if app := hcString(t.Status, "app"); app != "" {
		row.Status = map[string]any{"app": app}
	}
	if t.Foreground != nil {
		fg := map[string]any{}
		if name := hcString(t.Foreground, "name"); name != "" {
			fg["name"] = red.text(name)
		}
		if cwd := hcString(t.Foreground, "cwd"); cwd != "" {
			fg["cwd"] = red.text(cwd)
		}
		if argv, ok := t.Foreground["argv"].([]any); ok && len(argv) > 0 {
			// The program only: the rest of the command line is the lab's.
			fg["argv"] = []any{red.text(filepath.Base(fmt.Sprint(argv[0])))}
		}
		row.Foreground = fg
	}
	return row
}

// write saves the recording as dir/<agent>/<scenario>/ and checks it holds
// nothing real.
func (rec *labRecording) write(dir string) (string, error) {
	out := filepath.Join(dir, rec.Agent, rec.Scenario)
	// Placeholders stay readable (<repo>, not \u003crepo\u003e).
	var runBuf bytes.Buffer
	enc := json.NewEncoder(&runBuf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rec); err != nil {
		return "", err
	}
	runJSON := bytes.TrimSuffix(runBuf.Bytes(), []byte("\n"))
	var payloads bytes.Buffer
	penc := json.NewEncoder(&payloads)
	penc.SetEscapeHTML(false)
	for _, p := range rec.Payloads {
		if err := penc.Encode(p); err != nil {
			return "", err
		}
	}
	var problems []string
	problems = append(problems, labRedactionProblems("run.json", runJSON, labLocalNames())...)
	problems = append(problems, labRedactionProblems("payloads.jsonl", payloads.Bytes(), labLocalNames())...)
	if len(problems) > 0 {
		return "", fmt.Errorf("lab: the recording is not redacted, not written: %s", strings.Join(problems, "; "))
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(out, "run.json"), append(runJSON, '\n'), 0644); err != nil {
		return "", err
	}
	return out, os.WriteFile(filepath.Join(out, "payloads.jsonl"), payloads.Bytes(), 0644)
}

// readLabRecording loads dir (one <agent>/<scenario> recording).
func readLabRecording(dir string) (*labRecording, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		return nil, err
	}
	rec := &labRecording{}
	if err = json.Unmarshal(raw, rec); err != nil {
		return nil, fmt.Errorf("%s: %v", dir, err)
	}
	if rec.Schema != labRecordSchema {
		return nil, fmt.Errorf("%s: schema %d, want %d", dir, rec.Schema, labRecordSchema)
	}
	f, err := os.Open(filepath.Join(dir, "payloads.jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 4<<20)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var p labRecPayload
		if err = json.Unmarshal(sc.Bytes(), &p); err != nil {
			return nil, fmt.Errorf("%s/payloads.jsonl: %v", dir, err)
		}
		rec.Payloads = append(rec.Payloads, p)
	}
	if len(rec.Payloads) == 0 {
		return nil, fmt.Errorf("%s: no payloads", dir)
	}
	return rec, sc.Err()
}

// labRecordings lists the recordings under root (<agent>/<scenario>/run.json).
func labRecordings(root string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(root, "*", "*", "run.json"))
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		if _, serr := os.Stat(filepath.Join(root, "run.json")); serr == nil {
			return []string{root}, nil
		}
		return nil, errors.New("lab: no recordings under " + root)
	}
	var dirs []string
	for _, m := range matches {
		dirs = append(dirs, filepath.Dir(m))
	}
	sort.Strings(dirs)
	return dirs, nil
}

// labHcRows reads the hc rows of the lab's terminals (before cleanup).
func (l *labLab) hcRows() map[string]hcTerminal {
	rows := map[string]hcTerminal{}
	for _, t := range l.terminals {
		out, err := l.mux.run(context.Background(), "get", t.Address, "--json")
		if err != nil {
			continue
		}
		var row hcTerminal
		if json.Unmarshal(out, &row) == nil && row.Address == t.Address {
			rows[t.Address] = row
		}
	}
	return rows
}

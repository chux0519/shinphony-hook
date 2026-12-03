//go:build !windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// `lab --replay DIR` (P3, part 9): a recorded run through the real Hook, the
// real relay code and the phone sink, with no agent. Each payload goes, in
// order, to the managed hook binary exactly as the agent gave it (stdin,
// args, env, cwd), mapped onto a fresh sandbox; a fake hc core answers for the
// recorded terminals. The judge is the lab's own, plus one row: the phone got
// the pushes the real run got.

// labReplayGap is the longest wait between two payloads in a replay. The
// handler's clock (agentEventsNow) still moves by the recorded gap, so a turn
// lasts as long as it did.
const labReplayGap = 300 * time.Millisecond

// labReplayStepWait follows each agy step status a replay writes: longer than
// two of the Hook's watch looks (agyWatchEvery).
const labReplayStepWait = 700 * time.Millisecond

// labReplayOptions are the knobs of one replay.
type labReplayOptions struct {
	work, repo string
	// update rewrites the recorded outcome with the replay's.
	update bool
	log    io.Writer
}

// labReplay replays one recording and prints its table. It answers whether
// every check passed.
func labReplay(dir string, o labReplayOptions, stdout io.Writer) (bool, error) {
	rec, err := readLabRecording(dir)
	if err != nil {
		return false, err
	}
	agent, ok := labAgents[rec.Agent]
	if !ok {
		return false, fmt.Errorf("%s: unknown agent %q", dir, rec.Agent)
	}
	var scenario labScenario
	for _, s := range labScenarios {
		if s.Name == rec.Scenario {
			scenario = s
		}
	}
	if scenario.Name == "" {
		return false, fmt.Errorf("%s: unknown scenario %q", dir, rec.Scenario)
	}
	checks, phone, err := labReplayRun(rec, agent, scenario, o)
	if err != nil {
		return false, err
	}
	ok = labTable(stdout, fmt.Sprintf("lab replay %s %s (recorded %s, pairing %s)", rec.Agent, rec.Scenario, rec.Recorded, rec.Pairing), checks)
	if !o.update {
		return ok, nil
	}
	// --update: after a fix, the pushes the phone gets now become the
	// recorded ones, once every other check passes.
	for _, c := range checks[:len(checks)-1] {
		if c.Result == "FAIL" {
			fmt.Fprintf(stdout, "update: not updated (%s fails)\n", c.Name)
			return false, nil
		}
	}
	rec.Outcome.Pushes = phone
	rec.Outcome.Checks = checks[:len(checks)-1]
	if _, err = rec.write(filepath.Dir(filepath.Dir(dir))); err != nil {
		return false, err
	}
	fmt.Fprintf(stdout, "update: %s now expects %s\n", dir, strings.Join(phone, " "))
	return true, nil
}

// labReplayRun is the replay itself: it restores every process-wide setting
// it changes (HOME, the HTTP transport, the binary digest, the clock), so a Go
// test may run it between other tests.
func labReplayRun(rec *labRecording, agent labAgent, scenario labScenario, o labReplayOptions) ([]labCheck, []string, error) {
	if o.log == nil {
		o.log = io.Discard
	}
	homes := labRealHomes()
	if len(homes) == 0 {
		return nil, nil, errors.New("lab: no home directory")
	}
	saved := map[string]*string{}
	for _, k := range []string{"HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		if v, ok := os.LookupEnv(k); ok {
			saved[k] = &v
		} else {
			saved[k] = nil
		}
	}
	oldTransport, oldClient, oldDigest, oldNow := http.DefaultTransport, http.DefaultClient, runningBinaryDigest, agentEventsNow
	defer func() {
		for k, v := range saved {
			if v == nil {
				os.Unsetenv(k)
			} else {
				os.Setenv(k, *v)
			}
		}
		http.DefaultTransport, http.DefaultClient, runningBinaryDigest, agentEventsNow = oldTransport, oldClient, oldDigest, oldNow
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hookWork, _ := labWorkDir(o.work)
	sb, err := newLabSandbox(o.work, hookWork, "replay-"+rec.Agent+"-"+rec.Scenario, homes)
	if err != nil {
		return nil, nil, err
	}
	defer sb.remove()
	sb.Pairing = rec.Pairing
	sb.HostID = labHostID(sb.Root)
	l := &labLab{ctx: ctx, agent: agent, scenario: scenario, sb: sb, log: o.log, quiet: time.Second}
	if l.relay, err = startLabRelay(o.repo, o.log); err != nil {
		return nil, nil, err
	}
	defer l.relay.close()
	sb.enter()
	http.DefaultTransport = newLabTransport(l.relay.port)
	http.DefaultClient = &http.Client{Transport: http.DefaultTransport}
	if err = sb.scratchRepo(); err != nil {
		return nil, nil, err
	}
	// The managed binary only: no agent runs, so no agent config is written.
	if sb.Exe, err = serviceExecutable(sb.State); err != nil {
		return nil, nil, fmt.Errorf("lab: managed binary: %v", err)
	}
	digest, managed := managedBinaryDigest(sb.Exe)
	if !managed {
		return nil, nil, fmt.Errorf("lab: %s is not a managed binary", sb.Exe)
	}
	runningBinaryDigest = func() (string, bool) { return digest, true }
	if err = sb.paths().check(sb.RealRoots, sb.ClaudeReal); err != nil {
		return nil, nil, err
	}
	tokens, err := l.relay.setup([]labHost{{Name: sb.HostID, Active: true}}, sb.HostID)
	if err != nil {
		return nil, nil, err
	}
	if err = sb.pair(tokens[sb.HostID]); err != nil {
		return nil, nil, err
	}
	if rec.Faults != (labFaults{}) {
		if err = l.relay.faults(rec.Faults); err != nil {
			return nil, nil, err
		}
	}
	hc, err := startLabHc(rec.Terminals, sb)
	if err != nil {
		return nil, nil, err
	}
	defer hc.close()

	// The clock: the recorded gaps, shortened in real time and kept in the
	// handler's time. It starts as far back as the replay saves, so it ends at
	// now and never runs ahead of the relay's.
	// agy's step statuses (lab_agy_steps.go) go between the payloads; after
	// each one the replay waits long enough for the Hook's watch to read it.
	items := labReplayItems(rec.Payloads, rec.AgySteps)
	wait := func(n int) (gap, wait time.Duration) {
		if n == 0 {
			return 0, 0
		}
		gap = time.Duration(max(0, items[n].offset-items[n-1].offset)) * time.Millisecond
		wait = min(gap, labReplayGap)
		if items[n-1].step != nil {
			wait = labReplayStepWait
		}
		return gap, wait
	}
	var saving time.Duration
	for n := range items {
		gap, w := wait(n)
		saving += gap - w
	}
	var clockMu sync.Mutex
	skew := -saving
	agentEventsNow = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return time.Now().Add(skew)
	}
	stop, err := l.startDaemon()
	if err != nil {
		return nil, nil, err
	}
	started := time.Now()
	fmt.Fprintf(o.log, "lab replay %s %s: sandbox %s, relay 127.0.0.1:%d, %d payloads\n", rec.Agent, rec.Scenario, sb.Root, l.relay.port, len(rec.Payloads))
	var hookProblems []string
	for n, it := range items {
		if gap, w := wait(n); n > 0 {
			time.Sleep(w)
			clockMu.Lock()
			skew += gap - w
			clockMu.Unlock()
		}
		if it.step != nil {
			if err := labAgyReplayDB(sb.Home, *it.step); err != nil {
				hookProblems = append(hookProblems, fmt.Sprintf("agy step %d: %v", it.step.Step, err))
			}
			continue
		}
		p := rec.Payloads[it.payload]
		if err := l.replayHook(p, hc.socket); err != nil {
			hookProblems = append(hookProblems, fmt.Sprintf("payload %d (%s): %v", it.payload+1, p.Kind, err))
		}
	}
	if len(items) > 0 && items[len(items)-1].step != nil {
		time.Sleep(labReplayStepWait)
	}
	l.settle(rec.Faults)
	stop()

	run := &labRun{Agent: rec.Agent, Scenario: scenario, Sandbox: sb, Started: started, Faults: rec.Faults, AgySteps: rec.AgySteps}
	for _, t := range rec.Terminals {
		run.Terminals = append(run.Terminals, t.labTerminal)
	}
	for _, p := range rec.Payloads {
		run.Raw = append(run.Raw, labRawPayload{Kind: p.Kind, Args: p.Args, Raw: p.Raw, Env: p.Env, Cwd: p.Cwd})
	}
	run.Trace, _ = readTraceRing(sb.State)
	run.Events, run.APNs, _ = l.relay.snapshot()
	checks, _, _, _ := labJudge(run)
	if len(hookProblems) > 0 {
		checks = append([]labCheck{{Name: "every recorded payload ran through the hook", Result: "FAIL", Detail: strings.Join(hookProblems, "; ")}}, checks...)
	}
	phone := labPhoneOf(sb, run.Events, run.APNs)
	pushes := []string{}
	for _, id := range phone.Order {
		pushes = append(pushes, pushString(phone.Pushes[id], "category"))
	}
	same := labCheck{Name: "the phone got the recorded pushes: " + labShort(strings.Join(rec.Outcome.Pushes, " "), 70), Result: "PASS"}
	if strings.Join(pushes, " ") != strings.Join(rec.Outcome.Pushes, " ") {
		same.Result, same.Detail = "FAIL", "replay: "+strings.Join(pushes, " ")
	}
	checks = append(checks, same)
	return checks, pushes, nil
}

// replayHook runs the managed hook binary on one recorded payload.
func (l *labLab) replayHook(p labRecPayload, socket string) error {
	m := l.replayMap(socket)
	cwd := m(p.Cwd)
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		cwd = l.sb.Repo
	}
	args := []string{p.Kind}
	for _, a := range p.Args {
		args = append(args, m(a))
	}
	ctx, cancel := context.WithTimeout(l.ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, l.sb.Exe, args...)
	cmd.Dir = cwd
	cmd.Stdin = strings.NewReader(m(p.Raw))
	cmd.Env = []string{"HOME=" + l.sb.Home, "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "TMPDIR=" + os.TempDir(), labReplayHookEnv + "=1"}
	for k, v := range p.Env {
		cmd.Env = append(cmd.Env, k+"="+m(v))
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = io.Discard
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%v %s", err, labShort(strings.TrimSpace(stderr.String()), 200))
	}
	return nil
}

// replayMap puts the replay's own paths in place of a recording's
// placeholders.
func (l *labLab) replayMap(socket string) func(string) string {
	r := strings.NewReplacer(
		labPhDashed+"-repo", labDashed(l.sb.Repo),
		labPhDashed+"-home", labDashed(l.sb.Home),
		labPhDashed, labDashed(l.sb.Root),
		labPhRepo, l.sb.Repo,
		labPhSandbox+"/home", l.sb.Home,
		labPhSandbox+"/state", l.sb.State,
		labPhSandbox+"/pairings", l.sb.Creds,
		labPhSandbox, l.sb.Root,
		labPhHome, l.sb.Home,
		labPhTmp, strings.TrimSuffix(os.TempDir(), "/"),
		labPhSocket, socket,
	)
	return r.Replace
}

// labHc is a fake hc core: hello, terminal.get and terminal.list for the
// recorded terminals, each live and owned by this process (the hook's parent
// in a replay), so the Hook's process checks hold.
type labHc struct {
	socket string
	dir    string
	ln     net.Listener
	rows   map[string]hcTerminal
}

func startLabHc(terminals []labRecTerminal, sb *labSandbox) (*labHc, error) {
	// A Unix socket path is short (104 bytes): not under the sandbox.
	dir, err := os.MkdirTemp("", "lab-hc-")
	if err != nil || len(filepath.Join(dir, "c.sock")) > 100 {
		if dir != "" {
			os.RemoveAll(dir)
		}
		if dir, err = os.MkdirTemp("/tmp", "lab-hc-"); err != nil {
			return nil, err
		}
	}
	h := &labHc{socket: filepath.Join(dir, "c.sock"), dir: dir, rows: map[string]hcTerminal{}}
	repl := strings.NewReplacer(labPhRepo, sb.Repo, labPhSandbox+"/home", sb.Home, labPhSandbox+"/state", sb.State, labPhSandbox, sb.Root, labPhHome, sb.Home)
	for _, t := range terminals {
		row := hcTerminal{Address: t.Address, Name: t.Name, Parent: t.Parent, CreatedMS: 1}
		if t.Row != nil {
			row = *t.Row
		}
		row.State, row.Reason, row.PID = "live", nil, os.Getpid()
		if row.CreatedMS <= 0 {
			row.CreatedMS = 1
		}
		row.Cwd = repl.Replace(row.Cwd)
		if row.Foreground != nil {
			fg := map[string]any{}
			for k, v := range row.Foreground {
				if s, ok := v.(string); ok {
					v = repl.Replace(s)
				}
				fg[k] = v
			}
			row.Foreground = fg
		}
		h.rows[t.Address] = row
	}
	if h.ln, err = net.Listen("unix", h.socket); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	go h.serve()
	return h, nil
}

func (h *labHc) close() {
	h.ln.Close()
	os.RemoveAll(h.dir)
}

func (h *labHc) serve() {
	for {
		conn, err := h.ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			sc := bufio.NewScanner(conn)
			enc := json.NewEncoder(conn)
			for sc.Scan() {
				var req struct {
					ID     int             `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					return
				}
				var result any
				switch req.Method {
				case "hello":
					result = map[string]any{"generation": 1, "core": map[string]string{"id": "lab-replay"}, "methods": []string{"terminal.get", "terminal.attach", "terminal.list"}}
				case "terminal.get":
					var p struct {
						Terminal string `json:"terminal"`
					}
					json.Unmarshal(req.Params, &p)
					if t, ok := h.rows[p.Terminal]; ok {
						result = t
					}
				case "terminal.list":
					var all []hcTerminal
					for _, t := range h.rows {
						all = append(all, t)
					}
					result = map[string]any{"terminals": all}
				}
				if result == nil {
					enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "unknown_terminal"}})
					continue
				}
				enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
			}
		}()
	}
}

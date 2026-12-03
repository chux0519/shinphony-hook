//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// `shinphony-hook lab <agent> <scenario>` (P3, iter-20261120-p3-lab): a real
// agent, headless in an hc terminal, through our real hooks (installed by the
// normal setup code into a sandbox), the real Hook daemon (in this process)
// and the real relay code (tool/lab_relay.mjs, local, fake APNs), to a phone
// sink with the run's E2E test key. It prints a table with one row per check
// and writes lab-<agent>-<scenario>.json, a trace-v1 bundle with `expect`.

// labLab is one run.
type labLab struct {
	ctx       context.Context
	agent     labAgent
	scenario  labScenario
	sb        *labSandbox
	relay     *labRelay
	mux       *labMux
	profile   string
	shellInit string
	timeout   time.Duration
	terminals []*labTerminal
	log       io.Writer
	// quiet is how long the Hook and relay must be still before settle ends
	// (default 3 s).
	quiet time.Duration
	// seatbeltOnly: this run's agent commands run without the lab's
	// sandbox-exec (Astra, round 03): codex runs every command in its own
	// seatbelt, which cannot start inside another sandbox. The run is
	// guarded by codex's workspace-write seatbelt, the integrity check and the
	// path guard.
	seatbeltOnly bool
}

type labOptions struct {
	work, out, repo, shellInit, pairing string
	timeout                             time.Duration
	keep                                bool
	faults                              labFaults
	// record: write each passing run to record/<agent>/<scenario>/ (part 9).
	record string
}

func labUsage() string {
	var agents, scenarios []string
	for a := range labAgents {
		agents = append(agents, a)
	}
	sort.Strings(agents)
	for _, s := range labScenarios {
		scenarios = append(scenarios, s.Name)
	}
	return "usage: " + commandName + " lab [--work DIR] [--out DIR] [--timeout 3m] [--shell-init CMDS] [--pairing private|private+lines|plain]\n" +
		"         [--relay-delay MS] [--relay-5xx N] [--apns-delay MS] [--apns-fail N] [--keep] [--record DIR] <agent|all> <scenario|all>\n" +
		"       " + commandName + " lab --replay [--update] [--work DIR] DIR...   (a recording, or a set: testdata/lab)\n" +
		"       " + commandName + " lab --cleanup OUT...   (what stopped runs left, as their manifests in OUT list it)\n" +
		"  agents: " + strings.Join(agents, " ") + "\n  scenarios: " + strings.Join(scenarios, " ")
}

// labCLI runs the lab and answers the exit code: 0 all passed (skips count as
// passed), 1 a check failed, 2 the lab could not run.
func labCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lab", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	tmp := os.Getenv("TMPDIR")
	if tmp == "" {
		tmp = os.TempDir()
	}
	o := labOptions{}
	fs.StringVar(&o.work, "work", filepath.Join(tmp, "shinphony-lab"), "where each run's sandbox is made")
	fs.StringVar(&o.out, "out", ".", "where lab-<agent>-<scenario>.json is written")
	fs.StringVar(&o.repo, "repo", "", "the ShinphonyHook checkout (for tool/lab_relay.mjs; default: found from the working dir)")
	fs.StringVar(&o.shellInit, "shell-init", os.Getenv("SHINPHONY_LAB_SHELL_INIT"), "shell commands each agent's shell runs first (e.g. a proxy)")
	fs.StringVar(&o.pairing, "pairing", "private", "the phone's pairing: private, private+lines or plain")
	fs.DurationVar(&o.timeout, "timeout", 3*time.Minute, "per agent process")
	fs.BoolVar(&o.keep, "keep", false, "keep the sandbox dir after the run")
	fs.IntVar(&o.faults.EventsDelayMs, "relay-delay", 0, "the relay answers each event this late (ms)")
	fs.IntVar(&o.faults.Events5xx, "relay-5xx", 0, "the relay answers the first N events 503")
	fs.IntVar(&o.faults.APNsDelayMs, "apns-delay", 0, "APNs answers this late (ms)")
	fs.IntVar(&o.faults.APNsFail, "apns-fail", 0, "APNs fails the first N requests")
	fs.StringVar(&o.record, "record", "", "write each passing run to DIR/<agent>/<scenario>/ (redacted raw payloads + outcome)")
	replay := fs.Bool("replay", false, "replay recordings (no agent): the args are recording dirs")
	update := fs.Bool("update", false, "with --replay: rewrite each recording's outcome with the replay's")
	cleanup := fs.Bool("cleanup", false, "remove what stopped runs left, as the manifests in the given --out dirs list it (and nothing else)")
	if err := fs.Parse(args); err == nil && *cleanup {
		return labCleanupCLI(fs.Args(), stdout, stderr)
	}
	if err := fs.Parse(args); err == nil && *replay {
		if o.repo == "" {
			o.repo = labFindRepo()
		}
		return labReplayCLI(fs.Args(), labReplayOptions{work: o.work, repo: o.repo, update: *update, log: stderr}, stdout, stderr)
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 2 {
		fmt.Fprintln(stderr, labUsage())
		return 2
	}
	if o.pairing != "private" && o.pairing != "private+lines" && o.pairing != "plain" {
		fmt.Fprintln(stderr, labUsage())
		return 2
	}
	if o.repo == "" {
		o.repo = labFindRepo()
	}
	var agents []string
	if fs.Arg(0) == "all" {
		agents = []string{"claude", "codex", "agy"}
	} else if _, ok := labAgents[fs.Arg(0)]; ok {
		agents = []string{fs.Arg(0)}
	} else {
		fmt.Fprintln(stderr, labUsage())
		return 2
	}
	var scenarios []labScenario
	for _, s := range labScenarios {
		if fs.Arg(1) == "all" || fs.Arg(1) == s.Name {
			scenarios = append(scenarios, s)
		}
	}
	for _, s := range labSpikeScenarios {
		if fs.Arg(1) == s.Name {
			scenarios = append(scenarios, s)
		}
	}
	if len(scenarios) == 0 {
		fmt.Fprintln(stderr, labUsage())
		return 2
	}
	homes := labRealHomes()
	// A signal stops the run: it cleans up its terminals and dirs. A second
	// one ends the process at once; the manifest in --out then lists what is
	// left for `lab --cleanup`.
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSignals()
	go func() {
		<-ctx.Done()
		stopSignals()
	}()
	code := 0
	var summary []labCheck
	for _, a := range agents {
		for _, s := range scenarios {
			if ctx.Err() != nil {
				fmt.Fprintf(stderr, "lab: stopped by a signal\n")
				return max(code, 2)
			}
			ok, skip, err := labRunOne(ctx, labAgents[a], s, o, homes, stdout, stderr)
			c := labCheck{Name: "lab " + a + " " + s.Name, Result: "PASS"}
			switch {
			case err != nil:
				c.Result, c.Detail = "FAIL", err.Error()
				fmt.Fprintf(stderr, "lab %s %s: %v\n", a, s.Name, err)
				code = max(code, 2)
			case skip != "":
				c.Result, c.Detail = "SKIP", skip
				fmt.Fprintf(stdout, "lab %s %s: SKIP: %s\n", a, s.Name, skip)
			case !ok:
				c.Result = "FAIL"
				code = max(code, 1)
			}
			summary = append(summary, c)
		}
	}
	if len(summary) > 1 {
		labTable(stdout, "lab summary", summary)
	}
	return code
}

// labFindRepo walks up from the working dir to the ShinphonyHook checkout.
func labFindRepo() string {
	dir, _ := os.Getwd()
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "tool", "lab_relay.mjs")); err == nil {
			return d
		}
		if filepath.Dir(d) == d {
			return dir
		}
	}
}

// labRunOne runs one agent through one scenario.
func labRunOne(parent context.Context, agent labAgent, scenario labScenario, o labOptions, homes []string, stdout, stderr io.Writer) (ok bool, skip string, err error) {
	if len(homes) == 0 {
		return false, "", errors.New("lab: no home directory")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	l := &labLab{ctx: ctx, agent: agent, scenario: scenario, shellInit: o.shellInit, timeout: o.timeout, log: stderr}
	hookWork, why := labWorkDir(o.work)
	if hookWork != "" {
		fmt.Fprintf(stderr, "lab: the Hook refuses a private dir under %s (%v); its state and pairings dirs and the sandbox HOME go to %s\n", o.work, why, hookWork)
	}
	sb, err := newLabSandbox(o.work, hookWork, "lab-"+agent.Name+"-"+scenario.Name, homes)
	if err != nil {
		return false, "", err
	}
	l.sb = sb
	sb.Pairing = o.pairing
	sb.HostID = labHostID(sb.Root)
	// The manifest first: from here on a stopped run leaves a record of what
	// it made (lab_cleanup.go).
	manifest, err := newLabManifest(o.out, agent.Name+"-"+scenario.Name)
	if err != nil {
		sb.remove()
		return false, "", fmt.Errorf("lab: cleanup manifest: %v", err)
	}
	if !o.keep {
		manifest.setDirs(sb.Root, sb.HookRoot)
	}
	termsLeft := false
	defer func() {
		if !termsLeft {
			manifest.done()
		} else {
			fmt.Fprintf(stderr, "lab: some terminals did not end; %s lists them for `lab --cleanup %s`\n", manifest.path, o.out)
		}
	}()
	defer func() {
		if !o.keep {
			for _, p := range sb.remove() {
				fmt.Fprintf(stderr, "lab: ended %s: it ran from the run's sandbox\n", p)
			}
		}
	}()
	if ready, why := agent.Ready(l); !ready {
		return true, why, nil
	}
	if agent.Login != nil {
		sb.LabAuth = filepath.Join(labAuthRoot(), agent.Name)
	}
	if skip := scenario.Skip[agent.Name]; skip != "" {
		return true, skip, nil
	}
	// Everything below writes: the guard has accepted every path of the run.
	if err = sb.paths().check(sb.RealRoots, sb.ClaudeReal); err != nil {
		return false, "", err
	}
	if l.mux, err = newLabMux(homes[0]); err != nil {
		return false, "", err
	}
	l.mux.manifest = manifest
	defer func() { termsLeft = !l.mux.cleanup() }()
	if l.relay, err = startLabRelay(o.repo, stderr); err != nil {
		return false, "", err
	}
	defer l.relay.close()
	// codex runs every command in its own seatbelt, which cannot start inside
	// sandbox-exec (Astra, round 03): codex runs on its seatbelt alone.
	l.seatbeltOnly = agent.Name == "codex"
	sb.enter()
	http.DefaultTransport = newLabTransport(l.relay.port)
	http.DefaultClient = &http.Client{Transport: http.DefaultTransport}
	if err = sb.scratchRepo(); err != nil {
		return false, "", err
	}
	if err = l.sentinel(); err != nil {
		return false, "", err
	}
	if err = l.linkAuth(); err != nil {
		return false, "", err
	}
	if err = sb.install(agent.Name); err != nil {
		return false, "", err
	}
	// The daemon runs in this process, whose bytes are the managed copy the
	// hooks run (serviceExecutable copied this binary): it routes as that copy.
	digest, managed := managedBinaryDigest(sb.Exe)
	if !managed {
		return false, "", fmt.Errorf("lab: %s is not a managed binary", sb.Exe)
	}
	runningBinaryDigest = func() (string, bool) { return digest, true }
	if err = sb.paths().check(sb.RealRoots, sb.ClaudeReal); err != nil {
		return false, "", err
	}
	hosts := []labHost{{Name: sb.HostID, Active: true}}
	if scenario.OldPairing {
		sb.OldHostID = sb.HostID + "-old"
		hosts = append(hosts, labHost{Name: sb.OldHostID, Active: true})
	}
	tokens, err := l.relay.setup(hosts, sb.HostID)
	if err != nil {
		return false, "", err
	}
	if err = sb.pair(tokens[sb.HostID]); err != nil {
		return false, "", err
	}
	if scenario.OldPairing {
		if err = sb.pairOld(tokens[sb.OldHostID]); err != nil {
			return false, "", err
		}
	}
	profile, err := labProfile(homes, agent.Name)
	if err != nil {
		return false, "", err
	}
	l.profile = filepath.Join(sb.Root, "lab.sb")
	if err = os.WriteFile(l.profile, []byte(profile), 0600); err != nil {
		return false, "", err
	}
	faults := o.faults
	if scenario.Faults != (labFaults{}) {
		faults = scenario.Faults
	}
	if faults != (labFaults{}) {
		if err = l.relay.faults(faults); err != nil {
			return false, "", err
		}
	}
	stop, err := l.startDaemon()
	if err != nil {
		return false, "", err
	}
	started := time.Now()
	world := labSnapshot(homes)
	fmt.Fprintf(stderr, "lab %s %s: sandbox %s, relay 127.0.0.1:%d, host %s\n", agent.Name, scenario.Name, sb.Root, l.relay.port, sb.HostID)
	var agySteps *labAgySteps
	if agent.Name == "agy" {
		agySteps = startLabAgySteps(sb.Home, filepath.Join(sb.Root, "agy-steps"))
	}
	runErr := scenario.Run(l)
	l.settle(faults)
	stop()
	var rows map[string]hcTerminal
	if o.record != "" {
		rows = l.hcRows()
	}

	run := &labRun{Agent: agent.Name, Scenario: scenario, Sandbox: sb, Started: started, Faults: faults}
	if agySteps != nil {
		run.AgySteps = agySteps.stop()
		run.AgentVersion = labAgyVersion()
	}
	for _, t := range l.terminals {
		run.Terminals = append(run.Terminals, *t)
	}
	run.Trace, _ = readTraceRing(sb.State)
	run.Raw = labReadRaw(filepath.Join(sb.State, labCaptureFile))
	run.Events, run.APNs, _ = l.relay.snapshot()
	checks, s, m, _ := labJudge(run)
	if agent.Name == "claude" {
		c := labCheck{Name: "the user's settings and hooks are not loaded (sentinel hook never ran)", Result: "PASS"}
		if _, serr := os.Stat(filepath.Join(sb.Root, labSentinelFile)); serr == nil {
			c.Result, c.Detail = "FAIL", "the sentinel in an excluded settings source ran: Claude loaded settings beyond --settings"
		}
		checks = append(checks, c)
	}
	// The user's real configs and Hook: unchanged, and no record of this run.
	untouched := labCheck{Name: "the real agent configs and Hook are untouched", Result: "PASS"}
	if p := labUntouched(world, labSnapshot(homes), homes, run.Trace, started); len(p) > 0 {
		untouched.Result, untouched.Detail = "FAIL", strings.Join(p, "; ")
	}
	checks = append(checks, untouched)
	if agent.Name == "agy" {
		checks = append(checks, labAgyReaderCheck(sb.Home, started))
	}
	if l.seatbeltOnly {
		checks = append(checks, labCheck{Name: "codex seatbelt, no lab kernel sandbox", Result: "PASS",
			Detail: "codex's own sandbox cannot start inside sandbox-exec: its workspace-write seatbelt, the integrity check and the path guard instead"})
	}
	if runErr != nil {
		checks = append([]labCheck{{Name: "scenario ran", Result: "FAIL", Detail: runErr.Error()}}, checks...)
	}
	if gap := scenario.KnownGap[agent.Name]; gap != "" {
		for i := range checks {
			if checks[i].Result == "FAIL" {
				checks[i].Detail = "known gap: " + gap + "; " + checks[i].Detail
			}
		}
	}
	ok = labTable(stdout, fmt.Sprintf("lab %s %s (pairing %s)", agent.Name, scenario.Name, sb.Pairing), checks)
	name := "lab-" + agent.Name + "-" + scenario.Name
	if err = os.MkdirAll(o.out, 0755); err != nil {
		return ok, "", err
	}
	b := labBundle(run, s, m, checks, name)
	if werr := os.WriteFile(filepath.Join(o.out, name+".json"), encodeBundleBytes(b), 0644); werr != nil {
		return ok, "", werr
	}
	// The raw payloads (part 9's record seam) stay next to the bundle: they
	// hold prompt text and paths, so they are not in the redacted bundle.
	if raw, rerr := os.ReadFile(filepath.Join(sb.State, labCaptureFile)); rerr == nil {
		os.WriteFile(filepath.Join(o.out, name+".raw.jsonl"), raw, 0600)
	}
	fmt.Fprintf(stdout, "bundle: %s\n", filepath.Join(o.out, name+".json"))
	if o.record != "" {
		rec := labRecord(run, checks, labPhoneOf(sb, run.Events, run.APNs), rows, agent.Model)
		dir, rerr := rec.write(o.record)
		if rerr != nil {
			return ok, "", rerr
		}
		fmt.Fprintf(stdout, "record: %s (%d payloads)\n", dir, len(rec.Payloads))
		if !ok {
			// A failing run is recorded too: its replay is a red test until
			// the fix (docs/lab.md).
			fmt.Fprintf(stdout, "record: this run FAILED: its replay stays red until the Hook is fixed\n")
		}
	}
	return ok, "", nil
}

// labReplayCLI replays every recording under the given dirs.
func labReplayCLI(dirs []string, o labReplayOptions, stdout, stderr io.Writer) int {
	if len(dirs) == 0 {
		fmt.Fprintln(stderr, labUsage())
		return 2
	}
	code := 0
	var summary []labCheck
	for _, d := range dirs {
		recs, err := labRecordings(d)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		for _, r := range recs {
			c := labCheck{Name: "replay " + r, Result: "PASS"}
			ok, err := labReplay(r, o, stdout)
			switch {
			case err != nil:
				c.Result, c.Detail = "FAIL", err.Error()
				fmt.Fprintf(stderr, "lab replay %s: %v\n", r, err)
				code = max(code, 2)
			case !ok:
				c.Result = "FAIL"
				code = max(code, 1)
			}
			summary = append(summary, c)
		}
	}
	if len(summary) > 1 {
		labTable(stdout, "lab replay summary", summary)
	}
	return code
}

// linkAuth gives the sandbox the lab-owned login of codex or agy: a link to
// the one file or dir that holds it, never a copy (a copied token that
// refreshes would sign the other copy out).
func (l *labLab) linkAuth() error {
	if l.sb.LabAuth == "" {
		return nil
	}
	var from, to string
	switch l.agent.Name {
	case "codex":
		from, to = filepath.Join(l.sb.LabAuth, "auth.json"), filepath.Join(l.sb.Home, ".codex", "auth.json")
	case "agy":
		from, to = filepath.Join(l.sb.LabAuth, ".gemini", "antigravity-cli"), filepath.Join(l.sb.Home, ".gemini", "antigravity-cli")
	default:
		return nil
	}
	if err := labGuard(l.sb.RealRoots, map[string]string{l.agent.Name + " lab login": from, l.agent.Name + " login link": to}); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0700); err != nil {
		return err
	}
	return os.Symlink(from, to)
}

// startDaemon runs the real Hook daemon (serve) on the sandbox state dir, its
// deliveries going to the local relay only.
func (l *labLab) startDaemon() (func(), error) {
	ctx, cancel := context.WithCancel(l.ctx)
	client := &http.Client{Timeout: 5 * time.Second, Transport: newLabTransport(l.relay.port),
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect_refused") }}
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l.sb.State, deliver(l.sb.Creds, client), l.sb.Creds) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		dctx, dcancel := context.WithTimeout(ctx, time.Second)
		conn, err := dialLocal(dctx, l.sb.State)
		dcancel()
		if err == nil {
			conn.Close()
			break
		}
		select {
		case err := <-done:
			cancel()
			return nil, fmt.Errorf("lab: the Hook daemon stopped: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			return nil, errors.New("lab: the Hook daemon did not listen")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
		}
	}, nil
}

// argv is a terminal's command: the agent's environment, the shell init, then
// each command under sandbox-exec, one after the other.
func (l *labLab) argv(commands ...string) []string {
	var script []string
	if l.shellInit != "" {
		script = append(script, l.shellInit)
	}
	for _, c := range commands {
		if l.seatbeltOnly {
			script = append(script, c)
			continue
		}
		script = append(script, "/usr/bin/sandbox-exec -f "+shellQuote(l.profile)+" "+c)
	}
	argv := append([]string{"/usr/bin/env"}, l.labEnv()...)
	return append(argv, "/bin/zsh", "-lic", strings.Join(script, "\n"))
}

// start runs one or more agent prompts in a new terminal.
func (l *labLab) start(name, parent, cwd string, commands ...string) (*labTerminal, error) {
	full := fmt.Sprintf("lab-%s-%s-%d", l.agent.Name, name, time.Now().UnixMilli()%100000)
	if len(full) > 32 {
		full = full[:32]
	}
	t, err := l.mux.start(l.ctx, full, parent, cwd, l.argv(commands...))
	if err != nil {
		return nil, err
	}
	l.terminals = append(l.terminals, &t)
	fmt.Fprintf(l.log, "  %s: hc %s (%s)\n", name, t.Address, t.Name)
	return &t, nil
}

func (l *labLab) wait(t *labTerminal) {
	l.mux.wait(l.ctx, t, time.Now().Add(l.timeout))
}

// waitInput waits for the Hook to trace an input of kind from the terminal.
// inputs counts the inputs of kind from the terminal the Hook traced so far.
func (l *labLab) inputs(kind, address string) int {
	recs, _ := readTraceRing(l.sb.State)
	n := 0
	for _, r := range recs {
		if r.Layer != "hook" || r.Step != "input" {
			continue
		}
		ev, _ := r.Data["event"].(map[string]any)
		src, _ := ev["source"].(map[string]any)
		if ev["kind"] == kind && (address == "" || src["hcAddress"] == address) {
			n++
		}
	}
	return n
}

func (l *labLab) waitInput(kind, address string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		recs, _ := readTraceRing(l.sb.State)
		for _, r := range recs {
			if r.Layer != "hook" || r.Step != "input" {
				continue
			}
			ev, _ := r.Data["event"].(map[string]any)
			src, _ := ev["source"].(map[string]any)
			if ev["kind"] == kind && (address == "" || src["hcAddress"] == address) {
				return nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("no %s input from %s within %s", kind, address, timeout)
}

// settle waits until the Hook and the relay have nothing left to send.
func (l *labLab) settle(f labFaults) {
	quiet := l.quiet
	if quiet == 0 {
		quiet = 3 * time.Second
	}
	limit := 45 * time.Second
	if f.Events5xx > 0 || f.APNsFail > 0 {
		// The Hook's retry backoff and the relay's (30 s, then 60 s).
		limit = 4 * time.Minute
	}
	deadline := time.Now().Add(limit)
	lastTrace := 0
	lastChange := time.Now()
	for time.Now().Before(deadline) {
		recs, _ := readTraceRing(l.sb.State)
		if len(recs) != lastTrace {
			lastTrace, lastChange = len(recs), time.Now()
		}
		_, _, relayChanged := l.relay.snapshot()
		if relayChanged.After(lastChange) {
			lastChange = relayChanged
		}
		queued, err := l.relay.queued()
		if err == nil && queued == 0 && labHookIdle(recs) && time.Since(lastChange) >= quiet {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	fmt.Fprintln(l.log, "  settle: still sending after", limit)
}

// labHookIdle: every queued delivery has a final worker record.
func labHookIdle(recs []traceRecord) bool {
	pending := map[string]int{}
	for _, r := range recs {
		if r.Layer != "hook" || r.Step != "deliver" {
			continue
		}
		switch {
		case r.Reason == "deliver.queued":
			n, _ := r.Data["destinations"].(float64)
			pending[r.Event] += int(n)
		case r.Outcome != "retry" && r.Data["pairing"] != nil:
			pending[r.Event]--
		}
	}
	for _, n := range pending {
		if n > 0 {
			return false
		}
	}
	return true
}

func labReadRaw(path string) []labRawPayload {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []labRawPayload
	for _, line := range strings.Split(string(raw), "\n") {
		var p labRawPayload
		if json.Unmarshal([]byte(line), &p) == nil {
			out = append(out, p)
		}
	}
	return out
}

// labBundle is the run as a trace-v1 bundle: the Hook's records (redacted),
// the world, the taps, the model's expect, and the table.
func labBundle(run *labRun, s genScenario, m genModelResult, checks []labCheck, name string) traceBundle {
	red := traceRedaction{home: run.Sandbox.RealHomes[0]}
	b := traceBundle{V: 1, Name: name, Created: traceAt(time.Now()), Hook: []traceRecord{}, App: []traceRecord{}, Pairing: run.Sandbox.Pairing}
	var failed []string
	for _, c := range checks {
		if c.Result == "FAIL" {
			failed = append(failed, c.Name+": "+c.Detail)
		}
	}
	b.Note = fmt.Sprintf("lab %s %s on %s", run.Agent, run.Scenario.Name, run.Started.UTC().Format("2006-01-02"))
	if len(failed) > 0 {
		b.Note += ". Failed: " + strings.Join(failed, "; ")
	}
	for _, r := range run.Trace {
		b.Hook = append(b.Hook, red.record(r))
	}
	world := worldFromRecords(b.Hook)
	if world == nil {
		world = &traceWorld{}
	}
	world.Pairings = s.Pairings
	world.App = &worldApp{Hosts: []string{traceHost(run.Sandbox.HostID)}, LiveActivity: s.Follow}
	if world.Hc != nil {
		names := map[string]labTerminal{}
		for _, t := range run.Terminals {
			names[t.Address] = t
		}
		for i, t := range world.Hc.Terminals {
			if lt, ok := names[t.Address]; ok {
				world.Hc.Terminals[i].Name = lt.Name
				if lt.Parent != "" && names[lt.Parent].Address != "" {
					world.Hc.Terminals[i].Parent = lt.Parent
				}
			}
		}
	}
	b.World = world
	b.Scenario, _ = json.Marshal(s)
	_, eventIDs, _ := labScenarioOf(run)
	for _, tap := range s.Taps {
		if tap.Input < len(eventIDs) {
			tap.Event = eventIDs[tap.Input]
		}
		b.Taps = append(b.Taps, tap)
	}
	if len(s.Inputs) > 0 {
		b.Window = traceWindow{From: traceAt(s.Inputs[0].At), To: traceAt(s.Inputs[len(s.Inputs)-1].At)}
	} else {
		b.Window = traceWindow{From: traceAt(run.Started), To: traceAt(time.Now())}
	}
	if len(b.Taps) > 0 && b.Taps[len(b.Taps)-1].At > b.Window.To {
		b.Window.To = b.Taps[len(b.Taps)-1].At
	}
	x := m.expect
	x.Relay = "accepted"
	x.Fixed = "ShinphonyHook p3-lab"
	b.Expect = &x
	return b
}

// labSentinelFile appears when the sentinel hook runs.
const labSentinelFile = "sentinel-ran"

// sentinel puts a hook in a Claude settings source the lab excludes
// (.claude/settings.local.json of the scratch repo, the "local" source):
// --setting-sources project must keep it out exactly as it keeps out the
// user's own settings and hooks, so it must never run.
func (l *labLab) sentinel() error {
	if l.agent.Name != "claude" {
		return nil
	}
	cmd := "/usr/bin/touch " + shellQuote(filepath.Join(l.sb.Root, labSentinelFile))
	hook := []map[string]any{{"hooks": []map[string]any{{"type": "command", "command": cmd}}}}
	settings := map[string]any{"hooks": map[string]any{"SessionStart": hook, "UserPromptSubmit": hook, "Stop": hook, "SessionEnd": hook}}
	raw, _ := json.MarshalIndent(settings, "", "  ")
	dir := filepath.Join(l.sb.Repo, ".claude")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "settings.local.json"), raw, 0600)
}

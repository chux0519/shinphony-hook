package main

// Seeded scenarios (F5, iter-20261119-1830-trace-findings).
//
// genScenarioFor(seed) builds a world and a timeline from shapes seen in real
// traces (TF 172, TF 176): a current pairing and stale ones (gone: the relay
// answers 401; forgotten: the relay delivers, the phone has no such server),
// parent agents in hc with child agents, session_started noise, an agent
// outside any multiplexer, long gaps, interleaving, and taps that come late.
//
// genModel derives `expect` from the scenario and the invariants alone; it
// never runs the code under test. genRun plays the scenario through the real
// /v1/agent-events handler, the real outbox and deliver(), and the real relay
// (tool/relay_replay.mjs: validation and the Live Activity's choice of event).
// genCheck compares the two. A failing seed is shrunk and saved as a named
// bundle in testdata/replay (gen-<seed>-<what>.json).
//
// testdata/gen/gen-v1.jsonl.gz holds the 500 bundles (one per line) the App
// replays; gen-v1.sha256 is the SHA-256 of the uncompressed lines.
//
//	go test -run TestGenerated -update-gen .
import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"net.potafree/shinphony/hook/internal/notifier"
)

// The shrink entry point (App requests): go test -run TestGeneratedLessons
// -seed N -shrink [-keep older-tap|pane-not-first] -out <path>.
var (
	genSeedFlag   = flag.Int64("seed", 0, "with -shrink: the seed to shrink")
	genShrinkFlag = flag.Bool("shrink", false, "shrink -seed of the corpus under test and write the bundle to -out")
	genKeepFlag   = flag.String("keep", "", "with -shrink: what the shrunk scenario keeps: the seed's Hook failure (default), older-tap, pane-not-first or ended-row")
	genOutFlag    = flag.String("out", "", "with -shrink: the bundle path")
)

var updateGen = flag.Bool("update-gen", false, "rewrite testdata/gen/gen-v1.jsonl.gz and gen-v1.sha256")

const (
	genSeeds   = 500
)

var genT0 = time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)

func genToken(n int) string { return strings.Repeat(string(rune('A'+n)), 43) }

func genScenarioFor(seed int64) genScenario {
	r := rand.New(rand.NewSource(seed))
	s := genScenario{Gen: genVersion, Seed: seed}
	projects := []string{"Shinsoku", "Shinphony", "i3-region", "notes"}
	newAgent := func(project, address, name, parent string) int {
		thread := fmt.Sprintf("%08x-0000-4000-8000-%012x", seed, len(s.Agents))
		s.Agents = append(s.Agents, genAgent{Thread: thread, Session: sessionKey("claude", thread), Project: project,
			Address: address, Name: name, Parent: parent})
		return len(s.Agents) - 1
	}
	at := func(base time.Time) time.Time {
		gap := time.Duration(5+r.Intn(175)) * time.Second
		if r.Intn(7) == 0 {
			gap = time.Duration(6+r.Intn(9)) * time.Minute // a long turn, or a delay
		}
		return base.Add(gap)
	}
	var inputs []genInput
	address := 2
	for p, parents := 0, 1+r.Intn(2); p < parents; p++ {
		project := projects[r.Intn(len(projects))]
		hc := r.Intn(8) != 0
		addr, name := "", ""
		if hc {
			addr, name = fmt.Sprintf("t%d", address), "claude-"+strings.ToLower(project)
			address++
		}
		a := newAgent(project, addr, name, "")
		t := genT0.Add(time.Duration(r.Intn(60)) * time.Second)
		if p > 0 {
			t = t.Add(time.Duration(r.Intn(8)) * time.Minute)
		}
		inputs = append(inputs, genInput{t, a, "session_start"})
		for turn, turns := 0, 1+r.Intn(2); turn < turns; turn++ {
			t = at(t)
			inputs = append(inputs, genInput{t, a, "prompt"})
			prompt := t
			if hc {
				// Sub-agents start while the parent's turn runs (TF 176: sk-i3, sk-i4).
				for c, children := 0, r.Intn(3); c < children; c++ {
					ca := newAgent(project, fmt.Sprintf("t%d", address), fmt.Sprintf("sk-i%d", address), addr)
					address++
					ct := prompt.Add(time.Duration(5+r.Intn(85)) * time.Second)
					inputs = append(inputs, genInput{ct, ca, "session_start"})
					ct = at(ct)
					inputs = append(inputs, genInput{ct, ca, "prompt"})
					ct = at(ct)
					inputs = append(inputs, genInput{ct, ca, "stop"})
					if r.Intn(2) == 0 {
						inputs = append(inputs, genInput{ct.Add(time.Duration(1+r.Intn(20)) * time.Second), ca, "session_end"})
					}
				}
			}
			if r.Intn(3) == 0 {
				t = at(t)
				inputs = append(inputs, genInput{t, a, []string{"question", "approval"}[r.Intn(2)]})
			}
			t = at(t)
			inputs = append(inputs, genInput{t, a, "stop"})
		}
	}
	sort.SliceStable(inputs, func(i, j int) bool { return inputs[i].At.Before(inputs[j].At) })
	// Reorder: two neighbours of different agents arrive the other way round.
	for n := 0; n < 2; n++ {
		if i := r.Intn(len(inputs) - 1); r.Intn(3) == 0 && inputs[i].Agent != inputs[i+1].Agent {
			inputs[i].Agent, inputs[i+1].Agent = inputs[i+1].Agent, inputs[i].Agent
			inputs[i].Kind, inputs[i+1].Kind = inputs[i+1].Kind, inputs[i].Kind
		}
	}
	// Strictly increasing times, a second apart at least.
	for i := 1; i < len(inputs); i++ {
		if !inputs[i].At.After(inputs[i-1].At) {
			inputs[i].At = inputs[i-1].At.Add(time.Second)
		}
	}
	s.Inputs = inputs

	kinds := []string{"private", "private", "private+lines", "plain"}
	current := worldPairing{Profile: "ssh-pair-now", HostID: fmt.Sprintf("mac-%d-now", seed), Pairing: kinds[r.Intn(len(kinds))], Fate: "current"}
	s.Pairings = append(s.Pairings, current)
	for n, stale := 0, r.Intn(4); n < stale; n++ {
		p := worldPairing{Profile: []string{"default", "old-1", "old-2"}[n], HostID: fmt.Sprintf("mac-%d-old-%d", seed, n), Pairing: "plain", Stale: true, Fate: "gone"}
		if r.Intn(4) == 0 {
			p.Pairing = "private"
		}
		if r.Intn(5) < 2 {
			p.Fate = "forgotten"
		}
		s.Pairings = append(s.Pairings, p)
	}
	for i := range s.Pairings {
		s.Pairings[i].Host = traceHost(s.Pairings[i].HostID)
	}
	var follow []string
	for _, p := range s.Pairings {
		if p.Fate != "gone" {
			follow = append(follow, p.Host)
		}
	}
	if r.Intn(10) != 0 {
		s.Follow = follow[r.Intn(len(follow))]
	}

	// Taps, some late: the target is an earlier input than the tap's time.
	m := genModel(s)
	for n, taps := 0, 1+r.Intn(3); n < taps; n++ {
		i := r.Intn(len(inputs))
		tapAt := inputs[i].At.Add(time.Duration(1+r.Intn(20)) * time.Second)
		if i+1 < len(inputs) && !tapAt.Before(inputs[i+1].At) {
			tapAt = inputs[i+1].At.Add(-time.Second / 2)
		}
		j := i
		if r.Intn(3) == 0 {
			j = r.Intn(i + 1)
		}
		source := []string{"notification", "live_activity", "row"}[r.Intn(3)]
		tap := bundleTap{At: traceAt(tapAt), Source: source}
		switch source {
		case "live_activity":
			if s.Follow == "" || m.shows[i] < 0 {
				continue
			}
			tap.Host, tap.Input = s.Follow, m.shows[i]
		case "notification":
			hosts := m.accepted[j]
			if len(hosts) == 0 {
				continue
			}
			tap.Host, tap.Input = hosts[r.Intn(len(hosts))], j
		case "row":
			// The row of a session: its newest input so far, on the current host.
			agent := inputs[j].Agent
			for k := i; k >= 0; k-- {
				if inputs[k].Agent == agent {
					j = k
					break
				}
			}
			tap.Host, tap.Input = current.Host, j
		}
		s.Taps = append(s.Taps, tap)
	}
	sort.SliceStable(s.Taps, func(a, b int) bool { return s.Taps[a].At < s.Taps[b].At })
	return s
}

// genRelay is one relay process shared by every seed (reset per scenario).
func (r *replayRelay) send(v any) []byte {
	raw, _ := json.Marshal(v)
	_, line, err := r.answer(raw)
	if err != nil {
		panic(err)
	}
	return line
}

func genEvent(s genScenario, in genInput, socket string) []byte {
	a := s.Agents[in.Agent]
	ev := map[string]any{"agent": "claude", "kind": in.Kind, "session": a.Session, "project": a.Project}
	switch in.Kind {
	case "prompt":
		ev["body"] = "fix the tests"
	case "question":
		ev["title"], ev["body"] = "Which option?", "1. A\n2. B"
	case "approval":
		ev["title"] = "Allow Bash?"
	case "stop":
		ev["title"] = "Done"
	}
	if a.Address != "" {
		ev["mux"] = "hc"
		ev["source"] = map[string]any{"agent": "claude", "hcAddress": a.Address, "hcSession": "default", "hcSocket": socket,
			"parentPid": os.Getpid(), "thread": a.Thread}
	}
	raw, _ := json.Marshal(ev)
	return raw
}

func genRun(t *testing.T, relay *replayRelay, s genScenario) genRunResult {
	t.Helper()
	socket, f := fakeHcCore(t)
	f.mu.Lock()
	// Only the world's terminals: none when no agent runs in hc.
	f.terminal = hcTerminal{}
	first := true
	for _, a := range s.Agents {
		if a.Address == "" {
			continue
		}
		term := hcTerminal{Address: a.Address, Name: a.Name, State: "live", CreatedMS: 1763540000000, PID: os.Getpid(), Parent: a.Parent}
		if s.Gen != genVersion {
			// The pane's folder is its project: the App's project lookup
			// (the picker for a push without a route) finds it.
			term.Cwd = "/work/" + a.Project
		}
		if first {
			f.terminal, first = term, false
		} else {
			f.extra[a.Address] = term
		}
	}
	f.mu.Unlock()
	oldBinary, oldBudget := runningBinaryDigest, captureBudget
	runningBinaryDigest = func() (string, bool) { return pipelineBinary, true }
	// A loaded machine must not drop a parent read and change the corpus.
	captureBudget = 10 * time.Second
	defer func() { runningBinaryDigest, captureBudget = oldBinary, oldBudget }()

	dir := privateTemp(t)
	state, creds := filepath.Join(dir, "state"), filepath.Join(dir, "creds")
	for _, d := range []string{state, creds} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	phone := vectorKey(t, "phone")
	hostOf := map[string]string{}
	var hosts []map[string]any
	for n, p := range s.Pairings {
		c := map[string]any{"schema": 1, "lane": "sandbox", "hostId": p.HostID, "hostToken": genToken(n)}
		if p.Pairing != "plain" {
			c["e2e"] = map[string]any{"v": 1, "pub": b64(phone.PublicKey().Bytes())}
		}
		if p.Pairing == "private+lines" {
			c["liveActivityLines"] = true
		}
		raw, _ := json.Marshal(c)
		if err := os.WriteFile(filepath.Join(creds, p.Profile+".json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		hostOf[genToken(n)] = p.HostID
		hosts = append(hosts, map[string]any{"name": p.HostID, "active": p.Fate != "gone"})
	}
	var follow any
	for _, p := range s.Pairings {
		if p.Host == s.Follow && s.Follow != "" {
			follow = p.HostID
		}
	}
	relay.send(map[string]any{"reset": map[string]any{"hosts": hosts, "follow": follow}})

	q, err := openQueue(filepath.Join(state, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.db.Close()
	var clock time.Time
	q.trace = &traceStore{now: func() time.Time { return clock }}
	manager := notifier.Manager{Directory: creds}
	q.retire = manager.Retire
	h := agentEventsHandler{dir: state, q: q, turns: newTracker(), profiles: manager.Profiles,
		now: func() time.Time { return clock }, wake: func() {}, wakeInventory: func() {}}
	shown := ""
	var liveRow *genLiveRow
	sessions := map[string]string{}
	// The lessons dimension (M91): the relay fails an input's push for its
	// first attempts (5xx), or takes it but the answer is lost (slow: the
	// Hook times out and retries). inputOf maps an event to its input.
	inputOf := map[string]int{}
	faults := map[int]genFault{}
	for _, f := range s.Faults {
		faults[f.Input] = f
	}
	tries := map[int]int{}
	processing := 0
	run := genRunResult{retired: map[string]int{}, socket: socket, arrivedAt: map[int]map[string]time.Time{}}
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		hostID := hostOf[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		var ev struct {
			EventID string `json:"eventId"`
		}
		json.Unmarshal(body, &ev)
		k, known := inputOf[ev.EventID]
		f, faulted := faults[k]
		faulted = faulted && known && traceHost(hostID) == s.Pairings[0].Host
		if faulted && f.Kind == "5xx" && tries[k] < f.Times {
			tries[k]++
			return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":"unavailable"}`))}, nil
		}
		line := relay.send(map[string]any{"host": hostID, "body": json.RawMessage(body)})
		var a struct {
			Status    int               `json:"status"`
			Shown     *string           `json:"shown"`
			Duplicate bool              `json:"duplicate"`
			Sessions  map[string]string `json:"sessions"`
			Live      *genLiveRow       `json:"liveRow"`
		}
		json.Unmarshal(line, &a)
		liveRow = a.Live
		if a.Sessions != nil {
			sessions = a.Sessions
		}
		if a.Shown != nil {
			shown = *a.Shown
		} else {
			shown = ""
		}
		if a.Status == 202 && !a.Duplicate && known {
			if run.arrivedAt[k] == nil {
				run.arrivedAt[k] = map[string]time.Time{}
			}
			if _, seen := run.arrivedAt[k][traceHost(hostID)]; !seen {
				run.arrivedAt[k][traceHost(hostID)] = clock
			}
		}
		if a.Status == 202 && !a.Duplicate && known && traceHost(hostID) == s.Follow {
			for len(run.arrivals) <= processing {
				run.arrivals = append(run.arrivals, nil)
			}
			run.arrivals[processing] = append(run.arrivals[processing], k)
		}
		if faulted && f.Kind == "slow" && tries[k] == 0 {
			tries[k]++
			return nil, context.DeadlineExceeded
		}
		return &http.Response{StatusCode: a.Status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(line))}, nil
	})}
	send := deliver(creds, client)
	seen := 0
	userRetired := map[string]bool{}
	drain := func(k int) {
		for {
			i, err := q.next(clock.Unix())
			if err != nil {
				break
			}
			if err = q.attempt(context.Background(), i, send, clock); err != nil {
				t.Fatal(err)
			}
		}
		// The user retires pairings after this input (`pairings --retire-profile`).
		for _, u := range s.UserRetired {
			for _, p := range s.Pairings {
				if p.Host == u.Host && u.After == k && !userRetired[u.Host] {
					userRetired[u.Host] = true
					q.profileMu.Lock()
					err := retireByUser(manager, q, notifier.Pairing{Profile: p.Profile, Host: p.HostID}, clock)
					q.profileMu.Unlock()
					if err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		recs := q.trace.records()
		for _, r := range recs[seen:] {
			switch {
			case r.Reason == "deliver.pairing_retired":
				run.retired[fmt.Sprint(r.Data["host"])] = k
			case r.Layer == "hook" && r.Step == "deliver" && r.Data["host"] != nil:
				in, ok := inputOf[r.Event]
				if !ok {
					in = k
				}
				d := genDelivery{input: in, host: fmt.Sprint(r.Data["host"]), code: fmt.Sprint(r.Data["code"]), record: r}
				d.push, _ = r.Data["push"].(map[string]any)
				run.deliveries = append(run.deliveries, d)
			}
		}
		seen = len(recs)
	}
	// The Hook's inventory (H1) as the daemon serves it at `now`: the real
	// builder, the real hc listing from the world's core, the tracker's states.
	invEnv := env(map[string]string{"HC_SOCKET": socket, "HC_SESSION": "default"})
	inventoryAt := func(now time.Time) *inventory {
		// Generous: a slow machine must not turn a read into hc_unavailable.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		inv := buildInventory(ctx, inventoryOptions{Now: now, Find: func(string) string { return "" },
			Hc:     func(ctx context.Context) (hcListing, error) { return hcInventoryTerminals(ctx, invEnv, "") },
			States: h.turns.inventoryStates})
		if len(inv.Errors) > 0 {
			t.Fatalf("seed %d: the inventory read failed: %v", s.Seed, inv.Errors)
		}
		return &inv
	}
	// The steps where the App reads between two inputs: row taps; in
	// gen-resolved, also each tap on the answered ask (the read it triggers)
	// and the scheduled read; in time order.
	type readAt struct {
		at   time.Time
		tap  int
		read string
	}
	var readsAll []readAt
	current := map[string]bool{}
	for _, p := range s.Pairings {
		if p.Fate == "current" {
			current[p.Host] = true
		}
	}
	for n, tap := range s.Taps {
		at, _ := time.Parse(time.RFC3339Nano, tap.At)
		switch {
		case !current[tap.Host]:
			// The App drops a tap from a pairing it does not have: no read.
		case s.Gen != genResolvedVersion:
			// gen-lessons: the App reads at row taps, marked as in gen-resolved.
			if tap.Source == "row" {
				readsAll = append(readsAll, readAt{at, n, "row"})
			}
		case len(s.Resolved) > 0 && tap.Input == s.Resolved[0].Ask && at.After(s.Inputs[s.Resolved[0].Answer].At):
			readsAll = append(readsAll, readAt{at, n, "tap"})
		case tap.Source == "row":
			readsAll = append(readsAll, readAt{at, n, "row"})
		}
	}
	for _, rv := range s.Resolved {
		if at, err := time.Parse(time.RFC3339Nano, rv.ReadAt); err == nil && rv.Read != "none" {
			readsAll = append(readsAll, readAt{at, -1, "scheduled"})
		}
	}
	sort.SliceStable(readsAll, func(a, b int) bool { return readsAll[a].at.Before(readsAll[b].at) })
	rowTaps := func(from time.Time, to *time.Time) {
		for _, rd := range readsAll {
			if rd.at.Before(from) || (to != nil && !rd.at.Before(*to)) {
				continue
			}
			st := bundleStep{At: traceAt(rd.at), Read: rd.read, Inventory: inventoryAt(rd.at)}
			if rd.tap >= 0 {
				n := rd.tap
				st.Tap = &n
				st.At = s.Taps[n].At
			}
			done := 0
			for _, in := range s.Inputs {
				if !in.At.After(rd.at) {
					done++
				}
			}
			st.Kinds, st.Rows = genStepModel(s, done)
			run.steps = append(run.steps, st)
		}
	}
	for k, in := range s.Inputs {
		clock, processing = in.At, k
		lost := false
		for _, j := range s.RouteLost {
			lost = lost || j == k
		}
		if lost {
			f.mu.Lock()
			f.gone = map[string]bool{s.Agents[in.Agent].Address: true}
			f.mu.Unlock()
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/agent-events", bytes.NewReader(genEvent(s, in, socket))))
		if lost {
			f.mu.Lock()
			f.gone = nil
			f.mu.Unlock()
		}
		id := ""
		for _, r := range q.trace.records()[seen:] {
			if r.Step == "decision" && id == "" {
				id = r.Event
			}
		}
		if id != "" {
			inputOf[id] = k
		}
		drain(k)
		if k == len(s.Inputs)-1 && len(s.Faults) > 0 {
			// After the last input the Hook keeps retrying: let its backoff run.
			for n := 0; n < 40; n++ {
				clock = clock.Add(30 * time.Second)
				drain(k)
			}
		}
		run.ids = append(run.ids, id)
		run.shown = append(run.shown, shown)
		run.liveRows = append(run.liveRows, liveRow)
		step := bundleStep{Input: &k, At: traceAt(in.At), Inventory: inventoryAt(in.At)}
		step.Kinds, step.Rows = genStepModel(s, k+1)
		if s.Follow != "" {
			run.sessions = append(run.sessions, sessions)
			rows := map[string]string{}
			for session, state := range sessions {
				rows[session] = state
			}
			step.Sessions = &rows
		}
		run.steps = append(run.steps, step)
		var next *time.Time
		if k+1 < len(s.Inputs) {
			next = &s.Inputs[k+1].At
		}
		rowTaps(in.At, next)
	}
	for len(run.arrivals) < len(s.Inputs) {
		run.arrivals = append(run.arrivals, nil)
	}
	red := traceRedaction{home: filepath.Dir(socket)}
	for _, r := range q.trace.records() {
		run.trace = append(run.trace, red.record(r))
	}
	return run
}

// genRunTapped runs s, drops the taps the phone could not make (a push it
// did not have yet, genTapsOnArrived) and, when any went, runs again with the
// taps that are left (taps never change what the Hook does).
func genRunTapped(t *testing.T, relay *replayRelay, s genScenario) (genScenario, genRunResult) {
	run := genRun(t, relay, s)
	if kept := genTapsOnArrived(s, run); len(kept) != len(s.Taps) {
		s.Taps = kept
		run = genRun(t, relay, s)
	}
	return s, run
}

// genBundle is the scenario as a v1 bundle for the App: its world, the Hook's
// input and worker deliver records (pushes as the phone opens them), the taps
// and the model's expect.
func genBundle(s genScenario, m genModelResult, run genRunResult, name, note string) traceBundle {
	b := traceBundle{V: 1, Name: name, Note: note, Created: "2026-11-19T18:30:00Z", Hook: []traceRecord{}, App: []traceRecord{}, Seed: s.Seed}
	// gen-v1 stays as the App synced it; later corpora carry the relay's
	// answers and the per-step reads (steps).
	lessons := s.Gen != genVersion
	if lessons {
		genStepLive(s, m, &run)
		b.Steps = run.steps
	}
	b.Scenario, _ = json.Marshal(s)
	world := &traceWorld{App: &worldApp{Hosts: []string{}, LiveActivity: s.Follow}, Pairings: s.Pairings}
	for _, p := range s.Pairings {
		if p.Fate == "current" {
			world.App.Hosts = append(world.App.Hosts, p.Host)
			b.Pairing = p.Pairing
		}
	}
	for _, a := range s.Agents {
		if a.Address == "" {
			continue
		}
		if world.Hc == nil {
			world.Hc = &traceWorldHc{}
		}
		world.Hc.Terminals = append(world.Hc.Terminals, traceWorldTerminal{Address: a.Address, Name: a.Name, CreatedMS: 1763540000000, Parent: a.Parent})
	}
	b.World = world
	for _, r := range run.trace {
		keep := (r.Step == "input" && r.Layer == "hook") || r.Reason == "deliver.pairing_retired" ||
			(r.Step == "deliver" && r.Data["push"] != nil) ||
			// gen-lessons on: the relay's answers too (status, duplicate,
			// live: older_event), as the Hook recorded them.
			(lessons && r.Layer == "relay") ||
			// and every delivery attempt (one whose answer was lost too: the
			// relay may have taken the push then).
			(lessons && r.Layer == "hook" && r.Step == "deliver" && r.Data["host"] != nil)
		if keep {
			if ev, ok := r.Data["event"].(map[string]any); ok {
				if src, ok := ev["source"].(map[string]any); ok {
					src["parentPid"] = 4242
				}
			}
			b.Hook = append(b.Hook, r)
		}
	}
	for _, tap := range s.Taps {
		tap.Event = run.ids[tap.Input]
		b.Taps = append(b.Taps, tap)
	}
	b.Window = traceWindow{From: traceAt(s.Inputs[0].At), To: traceAt(s.Inputs[len(s.Inputs)-1].At)}
	if len(s.Taps) > 0 && s.Taps[len(s.Taps)-1].At > b.Window.To {
		b.Window.To = s.Taps[len(s.Taps)-1].At
	}
	x := m.expect
	x.Fixed = "ShinphonyHook trace-findings (F1b, F2)"
	b.Expect = &x
	return b
}

// genShrink drops inputs, stale pairings and taps while the scenario still
// fails, so the saved bundle is the smallest one that shows the bug.
func genShrink(t *testing.T, relay *replayRelay, s genScenario, signature string) (genScenario, []string) {
	// A smaller scenario counts only when it still fails the same way.
	return genShrinkBy(t, s, func(c genScenario) []string {
		run := genRun(t, relay, c)
		for _, p := range genCheck(c, genExpect(c, run), run) {
			if genSignature(p) == signature {
				return []string{p}
			}
		}
		return nil
	})
}

// genShrinkBy drops inputs, stale pairings and taps while holds(scenario)
// still names what it keeps (a Hook failure, or a shape the App suspects).
func genShrinkBy(t *testing.T, s genScenario, holds func(genScenario) []string) (genScenario, []string) {
	fails := func(c genScenario) []string {
		if len(c.Inputs) == 0 {
			return nil
		}
		return holds(c)
	}
	problems := fails(s)
	if len(problems) == 0 {
		return s, nil
	}
	for changed := true; changed; {
		changed = false
		for i := len(s.Inputs) - 1; i >= 0; i-- {
			c := s
			c.Inputs = append(append([]genInput{}, s.Inputs[:i]...), s.Inputs[i+1:]...)
			c.Faults = nil
			for _, f := range s.Faults {
				switch {
				case f.Input == i:
					continue
				case f.Input > i:
					f.Input--
				}
				c.Faults = append(c.Faults, f)
			}
			c.Taps = nil
			for _, tap := range s.Taps {
				switch {
				case tap.Input == i:
					continue
				case tap.Input > i:
					tap.Input--
				}
				c.Taps = append(c.Taps, tap)
			}
			c.RouteLost = nil
			for _, j := range s.RouteLost {
				switch {
				case j == i:
					continue
				case j > i:
					j--
				}
				c.RouteLost = append(c.RouteLost, j)
			}
			// A resolved ask and its answer stay; later indexes shift.
			keep := true
			c.Resolved = nil
			for _, rv := range s.Resolved {
				if rv.Ask == i || rv.Answer == i {
					keep = false
				}
				if rv.Ask > i {
					rv.Ask--
				}
				if rv.Answer > i {
					rv.Answer--
				}
				c.Resolved = append(c.Resolved, rv)
			}
			if !keep {
				continue
			}
			if p := fails(c); len(p) > 0 {
				s, problems, changed = c, p, true
			}
		}
		for i := len(s.Pairings) - 1; i >= 1; i-- {
			c := s
			c.Pairings = append(append([]worldPairing{}, s.Pairings[:i]...), s.Pairings[i+1:]...)
			if s.Follow == s.Pairings[i].Host {
				continue
			}
			c.Taps = nil
			for _, tap := range s.Taps {
				if tap.Host != s.Pairings[i].Host {
					c.Taps = append(c.Taps, tap)
				}
			}
			if p := fails(c); len(p) > 0 {
				s, problems, changed = c, p, true
			}
		}
		for i := len(s.Taps) - 1; i >= 0; i-- {
			c := s
			c.Taps = append(append([]bundleTap{}, s.Taps[:i]...), s.Taps[i+1:]...)
			if p := fails(c); len(p) > 0 {
				s, problems, changed = c, p, true
			}
		}
	}
	return s, problems
}

// genCorpus is one generated corpus: its file name, seeds and scenarios.
type genCorpus struct {
	version  string
	prefix   string
	seeds    int64
	scenario func(seed int64) genScenario
}

var genV1 = genCorpus{version: genVersion, prefix: "gen", seeds: genSeeds, scenario: genScenarioFor}

func genLines(t *testing.T, relay *replayRelay, c genCorpus) ([]byte, map[int64][]string) {
	t.Helper()
	var buf bytes.Buffer
	failures := map[int64][]string{}
	for seed := int64(1); seed <= c.seeds; seed++ {
		s, run := genRunTapped(t, relay, c.scenario(seed))
		m := genExpect(s, run)
		p := genCheck(s, m, run)
		if s.Gen != genVersion {
			// Every step: the model's kinds and rows are the Hook's own, and
			// its Live Activity is the relay's.
			p = append(p, genStepProblems(s, run.steps)...)
			p = append(p, genStepLive(s, m, &run)...)
		}
		if len(p) > 0 {
			failures[seed] = p
		}
		b := genBundle(s, m, run, fmt.Sprintf("%s-%04d", c.prefix, seed), "")
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), failures
}

func genSum(lines []byte) string {
	sum := sha256.Sum256(lines)
	return hex.EncodeToString(sum[:])
}

func TestGeneratedScenarios(t *testing.T) { genCorpusTest(t, genV1) }

func genCorpusTest(t *testing.T, c genCorpus) {
	relay := startReplayRelay(t)
	if relay == nil {
		t.Skip("node is not installed: the relay half cannot run")
	}
	if *genShrinkFlag {
		genShrinkCLI(t, relay, c)
		return
	}
	lines, failures := genLines(t, relay, c)
	dir := filepath.Join("testdata", "gen")
	gzPath, sumPath := filepath.Join(dir, c.version+".jsonl.gz"), filepath.Join(dir, c.version+".sha256")
	sum := genSum(lines)
	if *updateGen {
		os.MkdirAll(dir, 0755)
		var gz bytes.Buffer
		w, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
		w.Write(lines)
		w.Close()
		if err := os.WriteFile(gzPath, gz.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sumPath, []byte(sum+"  "+c.version+".jsonl\n"), 0644); err != nil {
			t.Fatal(err)
		}
	} else {
		want, _ := os.ReadFile(sumPath)
		if !strings.HasPrefix(string(want), sum+" ") {
			// Keep this run's lines: a drift that does not reproduce is
			// diffed from them.
			kept := filepath.Join(os.TempDir(), c.version+"-drift.jsonl")
			os.WriteFile(kept, lines, 0644)
			t.Errorf("%s drifted from the generator (run with -update-gen if intended); this run's lines: %s", sumPath, kept)
		}
		if f, err := os.Open(gzPath); err != nil {
			t.Errorf("%s: %v", gzPath, err)
		} else {
			defer f.Close()
			r, err := gzip.NewReader(f)
			if err != nil {
				t.Fatalf("%s: %v", gzPath, err)
			}
			stored, _ := io.ReadAll(r)
			if genSum(stored) != sum {
				t.Errorf("%s does not hold the generator's lines (run with -update-gen)", gzPath)
			}
		}
	}
	seeds := make([]int64, 0, len(failures))
	for seed := range failures {
		seeds = append(seeds, seed)
	}
	sort.Slice(seeds, func(a, b int) bool { return seeds[a] < seeds[b] })
	if len(seeds) > 0 {
		t.Errorf("%d of %d seeds fail", len(seeds), c.seeds)
	}
	// One shrunk bundle per kind of failure (at most 4), named after it.
	saved := map[string]bool{}
	for _, seed := range seeds {
		signature := ""
		for _, p := range failures[seed] {
			if sig := genSignature(p); !saved[sig] {
				signature = sig
				break
			}
		}
		if signature == "" || len(saved) >= 4 {
			continue
		}
		saved[signature] = true
		s, problems := genShrink(t, relay, c.scenario(seed), signature)
		if problems == nil {
			t.Errorf("seed %d failed once and passes when run again (not reproducible): %s", seed, strings.Join(failures[seed], "; "))
			continue
		}
		name := fmt.Sprintf("%s-%04d-%s", c.prefix, seed, genSlug(signature))
		path := filepath.Join("testdata", "replay", name+".json")
		s, shrunk := genRunTapped(t, relay, s)
		b := genBundle(s, genExpect(s, shrunk), shrunk, name, "Shrunk from seed "+fmt.Sprint(seed)+": "+strings.Join(problems, "; "))
		raw := encodeBundleBytes(b)
		os.WriteFile(path, raw, 0644)
		t.Errorf("seed %d fails (shrunk to %d inputs, saved %s):\n  %s", seed, len(s.Inputs), path, strings.Join(problems, "\n  "))
	}
}

func genSlug(signature string) string {
	var b strings.Builder
	for _, word := range strings.Fields(signature) {
		w := strings.Trim(strings.ToLower(word), "():,#\"")
		if w == "" || len(w) < 3 || b.Len() > 40 {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('-')
		}
		b.WriteString(w)
	}
	return b.String()
}

// TestGeneratedNamedBundles replays the bundles in testdata/replay that carry
// a scenario from it: the generator's shrunk seeds (gen-*) and the lab's
// bundles (lab-*, P3 part 9). Each one failed once and must pass now.
func TestGeneratedNamedBundles(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "replay", "*.json"))
	if len(files) == 0 {
		t.Skip("no generated bundles saved")
	}
	relay := startReplayRelay(t)
	if relay == nil {
		t.Skip("node is not installed")
	}
	for _, path := range files {
		t.Run(filepath.Base(path), func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var b traceBundle
			if err = json.Unmarshal(raw, &b); err != nil {
				t.Fatal(err)
			}
			if b.Scenario == nil {
				t.Skip("no scenario: TestReplayBundles replays its records")
			}
			var s genScenario
			if err = json.Unmarshal(b.Scenario, &s); err != nil {
				t.Fatal(err)
			}
			// The stored expect is the App's: it must be today's model.
			run := genRun(t, relay, s)
			model := genExpect(s, run).expect
			// fixed and relay are the bundle's own claims (a lab bundle states
			// relay: accepted), not the model's.
			model.Fixed, model.Relay = b.Expect.Fixed, b.Expect.Relay
			if want, _ := json.Marshal(model); string(want) != string(must(json.Marshal(b.Expect))) {
				t.Errorf("stored expect is not the model's (regenerate the bundle):\n got  %s\n want %s", must(json.Marshal(b.Expect)), want)
			}
			for _, p := range genCheck(s, genExpect(s, run), run) {
				t.Error(p)
			}
		})
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// genShrinkCLI shrinks one seed of corpus c and writes it to -out.
func genShrinkCLI(t *testing.T, relay *replayRelay, c genCorpus) {
	if *genSeedFlag < 0 || *genSeedFlag > c.seeds || *genOutFlag == "" || (*genSeedFlag == 0 && *genKeepFlag == "") {
		t.Fatalf("-shrink needs -seed 1..%d (or 0 with -keep: the first seed where it holds) and -out", c.seeds)
	}
	var holds func(genScenario) []string
	s := c.scenario(max(*genSeedFlag, 1))
	switch *genKeepFlag {
	case "":
		s, _ = genRunTapped(t, relay, s)
		run := genRun(t, relay, s)
		problems := genCheck(s, genExpect(s, run), run)
		if len(problems) == 0 {
			t.Fatalf("seed %d passes on the Hook: name what to keep with -keep older-tap or -keep pane-not-first", s.Seed)
		}
		signature := genSignature(problems[0])
		holds = func(c genScenario) []string {
			run := genRun(t, relay, c)
			for _, p := range genCheck(c, genExpect(c, run), run) {
				if genSignature(p) == signature {
					return []string{p}
				}
			}
			return nil
		}
	case "older-tap":
		holds = genOlderTap
	case "ended-row":
		holds = genEndedRow
	case "pane-not-first":
		holds = func(c genScenario) []string { return genPaneNotFirst(c, genExpect(c, genRun(t, relay, c)).expect) }
	case "no-row-after-tap":
		holds = genNoRowAfterTap
	case "ended-after-read":
		holds = genEndedAfterRead
	case "list-landing-row":
		holds = genListLandingRow
	case "route-lost-kind":
		holds = genRouteLostKind
	case "route-less-notification-pane":
		holds = genRouteLessNotificationPane
	default:
		t.Fatalf("-keep %q: want older-tap, pane-not-first, ended-row, no-row-after-tap, ended-after-read, list-landing-row or route-lost-kind", *genKeepFlag)
	}
	// Taps the phone could not make are dropped first (genRunTapped); with
	// -seed 0, the first seed where the condition then holds.
	for seed := max(*genSeedFlag, 1); ; seed++ {
		s, _ = genRunTapped(t, relay, c.scenario(seed))
		if *genSeedFlag != 0 || len(holds(s)) > 0 || seed == c.seeds {
			break
		}
	}
	shrunk, kept := genShrinkBy(t, s, holds)
	if kept == nil {
		t.Fatalf("seed %d: the condition does not hold before shrinking", s.Seed)
	}
	shrunk, run := genRunTapped(t, relay, shrunk)
	if *genKeepFlag != "" && len(holds(shrunk)) == 0 {
		t.Fatalf("seed %d: the condition no longer holds once the taps the phone cannot make are dropped", s.Seed)
	}
	if p := genCheck(shrunk, genExpect(shrunk, run), run); len(p) > 0 && *genKeepFlag != "" {
		t.Errorf("the shrunk scenario fails on the Hook: %s", strings.Join(p, "; "))
	}
	name := strings.TrimSuffix(filepath.Base(*genOutFlag), ".json")
	note := fmt.Sprintf("Shrunk from %s seed %d (%d to %d inputs), keeping: %s", c.version, s.Seed, len(s.Inputs), len(shrunk.Inputs), strings.Join(kept, "; "))
	b := genBundle(shrunk, genExpect(shrunk, run), run, name, note)
	if err := os.WriteFile(*genOutFlag, encodeBundleBytes(b), 0644); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %s", *genOutFlag, note)
}

// genOlderTap: a tap on the push of an input after a newer input of the same
// session came in, whose row state differs (the App suspects such a late tap
// rewinds the session's row).
func genOlderTap(s genScenario) []string {
	var out []string
	for n, tap := range s.Taps {
		at, _ := time.Parse(time.RFC3339Nano, tap.At)
		if tap.Input >= len(s.Inputs) {
			continue
		}
		in := s.Inputs[tap.Input]
		for j := tap.Input + 1; j < len(s.Inputs); j++ {
			next := s.Inputs[j]
			if next.Agent == in.Agent && next.At.Before(at) && genSessionState(next.Kind) != genSessionState(in.Kind) {
				out = append(out, fmt.Sprintf("tap %d (%s) on input %d (%s) after input %d (%s) of the same session", n, tap.Source, tap.Input, in.Kind, j, next.Kind))
				break
			}
		}
	}
	return out
}

// genPaneNotFirst: with more than one pane, a tap the model sends to a pane
// other than the first (the App suspects it opens the first one).
func genPaneNotFirst(s genScenario, x traceExpect) []string {
	first, panes := "", map[string]bool{}
	for _, a := range s.Agents {
		if a.Address != "" {
			if first == "" {
				first = a.Address
			}
			panes[a.Address] = true
		}
	}
	if len(panes) < 2 {
		return nil
	}
	var out []string
	for _, tap := range x.Taps {
		if tap.Pane != nil && tap.Pane.Multiplexer == "hc" && tap.Pane.Window != first && tap.Tap != nil && *tap.Tap < len(s.Taps) {
			out = append(out, fmt.Sprintf("tap %d (%s) opens hc %s, not the first pane %s", *tap.Tap, s.Taps[*tap.Tap].Source, tap.Pane.Window, first))
		}
	}
	return out
}

// genEndedRow: a session the phone's host was told about (a pushed row) ends
// in its pane, and the next read lists that pane as a shell.
func genEndedRow(s genScenario) []string {
	known := map[string]bool{}
	for _, p := range s.Pairings {
		if p.Fate == "current" {
			known[p.Host] = true
		}
	}
	for k, in := range s.Inputs {
		a := s.Agents[in.Agent]
		if in.Kind != "session_end" || a.Address == "" {
			continue
		}
		told := false
		for _, p := range genModel(genScenario{Gen: s.Gen, Agents: s.Agents, Pairings: s.Pairings, Follow: s.Follow, Inputs: s.Inputs[:k]}).expect.Pushes {
			told = told || (known[p.Host] && p.Session == a.Session)
		}
		if !told {
			continue
		}
		kinds, _ := genStepModel(s, k+1)
		for _, kd := range kinds {
			if kd.Window == a.Address && kd.Kind == "shell" {
				return []string{fmt.Sprintf("session %s had a row, ended at input %d, and hc %s is then a shell", a.Session[:8], k, a.Address)}
			}
		}
	}
	return nil
}

// genNoRowAfterTap (gen-resolved): a tap on the answered ask whose expected
// row is done or attention while the read the tap triggers does not list
// the session (no pane, ended, never told).
func genNoRowAfterTap(s genScenario) []string {
	var out []string
	for _, e := range genResolvedExpect(s, genModel(s).expect) {
		if e.Row != "done" && e.Row != "attention" {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, s.Taps[e.Tap].At)
		if _, listed := genReadSession(s, s.Inputs[e.Ask].Agent, at); !listed {
			out = append(out, fmt.Sprintf("tap %d (%s): row %q, and the tap's read does not list session %s", e.Tap, s.Taps[e.Tap].Source, e.Row, e.Session[:8]))
		}
	}
	return out
}

// genEndedAfterRead: a read (a row tap, a tap on an answered ask, or the
// scheduled read) after a session that had a row ended, whose pane the read
// then lists as a shell.
func genEndedAfterRead(s genScenario) []string {
	var reads []time.Time
	for _, tap := range s.Taps {
		at, _ := time.Parse(time.RFC3339Nano, tap.At)
		if tap.Source == "row" || (len(s.Resolved) > 0 && tap.Input == s.Resolved[0].Ask && at.After(s.Inputs[s.Resolved[0].Answer].At)) {
			reads = append(reads, at)
		}
	}
	for _, rv := range s.Resolved {
		if at, err := time.Parse(time.RFC3339Nano, rv.ReadAt); err == nil && rv.Read != "none" {
			reads = append(reads, at)
		}
	}
	for _, line := range genEndedRow(s) {
		for k, in := range s.Inputs {
			a := s.Agents[in.Agent]
			if in.Kind != "session_end" || a.Address == "" || !strings.Contains(line, a.Session[:8]) {
				continue
			}
			for _, at := range reads {
				if !at.Before(in.At) {
					return []string{fmt.Sprintf("%s; a read at %s lists hc %s as a shell", line, traceAt(at), a.Address)}
				}
			}
			_ = k
		}
	}
	return nil
}

// genListLandingRow (gen-resolved): a tap lands on the session list (its push
// has no route) and a later read (a row tap, a tap on the answered ask, the
// scheduled read) lists that session.
func genListLandingRow(s genScenario) []string {
	x := genModel(s).expect
	known := map[string]bool{}
	for _, p := range s.Pairings {
		if p.Fate == "current" {
			known[p.Host] = true
		}
	}
	var reads []time.Time
	for _, tap := range s.Taps {
		at, _ := time.Parse(time.RFC3339Nano, tap.At)
		if known[tap.Host] && (tap.Source == "row" || (len(s.Resolved) > 0 && tap.Input == s.Resolved[0].Ask && at.After(s.Inputs[s.Resolved[0].Answer].At))) {
			reads = append(reads, at)
		}
	}
	for _, rv := range s.Resolved {
		if at, err := time.Parse(time.RFC3339Nano, rv.ReadAt); err == nil && rv.Read != "none" {
			reads = append(reads, at)
		}
	}
	for _, et := range x.Taps {
		if et.Tap == nil || et.Shown != "list" {
			continue
		}
		tap := s.Taps[*et.Tap]
		landed, _ := time.Parse(time.RFC3339Nano, tap.At)
		agent := s.Inputs[tap.Input].Agent
		for _, at := range reads {
			if at.After(landed) {
				if _, listed := genReadSession(s, agent, at); listed {
					return []string{fmt.Sprintf("tap %d (%s) lands on the list for session %s; a read at %s lists it", *et.Tap, tap.Source, s.Agents[agent].Session[:8], traceAt(at))}
				}
			}
		}
	}
	return nil
}

// genRouteLostKind: an input of a session in hc lost its route (the phone got
// that push without one), the session then ended, and a later read (a row
// tap, a tap on an answered ask, the scheduled read) lists its pane as a shell.
func genRouteLostKind(s genScenario) []string {
	var reads []time.Time
	for _, tap := range s.Taps {
		at, _ := time.Parse(time.RFC3339Nano, tap.At)
		if tap.Source == "row" || (len(s.Resolved) > 0 && tap.Input == s.Resolved[0].Ask && at.After(s.Inputs[s.Resolved[0].Answer].At)) {
			reads = append(reads, at)
		}
	}
	for _, rv := range s.Resolved {
		if at, err := time.Parse(time.RFC3339Nano, rv.ReadAt); err == nil && rv.Read != "none" {
			reads = append(reads, at)
		}
	}
	for _, k := range s.RouteLost {
		pane := s.Agents[s.Inputs[k].Agent].Address
		for _, at := range reads {
			if at.Before(s.Inputs[k].At) {
				continue
			}
			n := 0
			for _, in := range s.Inputs {
				if !in.At.After(at) {
					n++
				}
			}
			kinds, _ := genStepModel(s, n)
			for _, kd := range kinds {
				if kd.Window == pane && kd.Kind == "shell" {
					return []string{fmt.Sprintf("input %d (%s) lost its route; a read at %s lists hc %s as a shell (its session ended)", k, s.Inputs[k].Kind, traceAt(at), pane)}
				}
			}
		}
	}
	return nil
}

// genRouteLessNotificationPane (D12): a notification tap on a push without a
// route, from a plaintext pairing, that the model sends to the session's pane
// because the latest read lists the session.
func genRouteLessNotificationPane(s genScenario) []string {
	x := genModel(s).expect
	for _, et := range x.Taps {
		if et.Tap == nil || et.Pane == nil || et.Push >= len(x.Pushes) || x.Pushes[et.Push].Route != nil {
			continue
		}
		tap := s.Taps[*et.Tap]
		if tap.Source != "notification" || et.Shown == "auto_pick" {
			continue
		}
		for _, p := range s.Pairings {
			if p.Host == tap.Host && p.Pairing == "plain" {
				return []string{fmt.Sprintf("tap %d (notification, no route, plaintext) lands on hc %s (shown %q): the latest read lists the session", *et.Tap, et.Pane.Window, et.Shown)}
			}
		}
	}
	return nil
}

package main

// The F5 reference model and checker (moved from gen_test.go so the lab, P3,
// can judge a real agent's run with the same oracle). genModel derives the
// expected outcome from a scenario and the invariants alone; genCheck compares
// a run with it.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

type genAgent struct {
	Thread  string `json:"thread"`
	Session string `json:"session"`
	Project string `json:"project"`
	// Address and Name: the hc terminal; empty for an agent outside any mux.
	Address string `json:"address,omitempty"`
	Name    string `json:"name,omitempty"`
	Parent  string `json:"parent,omitempty"`
}

type genInput struct {
	At    time.Time `json:"at"`
	Agent int       `json:"agent"`
	Kind  string    `json:"kind"`
}

type genScenario struct {
	Gen      string         `json:"gen"`
	Seed     int64          `json:"seed"`
	Agents   []genAgent     `json:"agents"`
	Pairings []worldPairing `json:"pairings"`
	// Follow is the host the phone's Live Activity follows ("" for none).
	Follow string      `json:"follow,omitempty"`
	Inputs []genInput  `json:"inputs"`
	Taps   []bundleTap `json:"taps"`
	// Faults (gen-lessons, M91): the relay fails or delays these inputs'
	// pushes to the current pairing.
	Faults []genFault `json:"faults,omitempty"`
	// RouteLost: inputs whose route capture fails (the hc core does not answer
	// for the terminal, as in lab finding B): the push goes without a route,
	// so a tap on it lands on the session list.
	RouteLost []int `json:"routeLost,omitempty"`
	// Resolved (gen-resolved-v1): asks the user answered on the host, and
	// when the phone gets the answer's push.
	Resolved []genResolved `json:"resolved,omitempty"`
	// UserRetired (iter-20261130-pairing-replace): the user retires these
	// pairings (`pairings --retire-profile`), each right after input `after`.
	UserRetired []genUserRetire `json:"userRetired,omitempty"`
}

// genUserRetire: the user retires pairing `host` after input `after`; from
// input after+1 on nothing goes to it.
type genUserRetire struct {
	Host  string `json:"host"`
	After int    `json:"after"`
}

// genResolved: input `answer` (a prompt of the same session) answers ask
// `ask` on the host. The phone gets the answer's (silent) push `before` the
// taps on the ask, `after` the first of them (at `phoneAt`), or `never` (it
// learns only by a read).
type genResolved struct {
	Ask     int    `json:"ask"`
	Answer  int    `json:"answer"`
	Arrives string `json:"arrives"`
	PhoneAt string `json:"phoneAt,omitempty"`
	// Again: the session asked again after the answer (E4); Finished: it
	// stopped after it (E5).
	Again    bool `json:"again,omitempty"`
	Finished bool `json:"finished,omitempty"`
	// Read: when the phone reads the Hook's inventory on its own: "none",
	// "before_tap" (between the answer and the first tap on the ask) or
	// "after_arrival" (after the answer's push reaches it; with "never",
	// after the answer), at ReadAt. Every tap on the ask also triggers a read
	// (B9), applied after the tap lands.
	Read   string `json:"read"`
	ReadAt string `json:"readAt,omitempty"`
}

// genFault: the relay answers input `input`'s push 503 for its first `times`
// attempts ("5xx"), or takes it and the answer is lost so the Hook retries
// ("slow").
type genFault struct {
	Input int    `json:"input"`
	Kind  string `json:"kind"`
	Times int    `json:"times,omitempty"`
}

// genVersion is the first generated corpus (gen-v1), which the App syncs by
// checksum: rules added later apply to the later corpora only.
const genVersion = "gen-v1"

var genCategory = map[string]string{"session_start": "session_started", "prompt": "task_started", "question": "question",
	"approval": "approval_required", "stop": "task_complete", "session_end": "session_ended",
	// resume: the user answered in the terminal (Claude's PostToolUse), a
	// silent task_started; only real runs (the lab) have it.
	"resume": "task_started",
	// agy (lab): a model invocation starts the turn; a failed Stop.
	"invocation": "task_started", "failure": "error",
	// agy (lab, round 04): the user denied a permission in the terminal.
	"denied": "task_complete"}

// genModelResult is the reference model's view of a scenario.
type genModelResult struct {
	expect traceExpect
	// accepted[k] are the hosts whose relay accepts input k's push, in pairing order.
	accepted [][]string
	// shows[k] is the input whose push the Live Activity shows after input k (-1: none).
	shows []int
	// retiredAt[host] is the input at which the Hook retires that pairing.
	retiredAt map[string]int
}

// genModel derives the expected outcome from the scenario and the invariants:
//   - every input is a push to every pairing the Hook still has; a gone
//     pairing's relay refuses it, and the Hook retires a pairing after 3
//     refusals in a row over at least 10 minutes, but only when another
//     pairing was accepted since that run began; it sends it nothing after;
//     a pairing the user retires (UserRetired) is the same: nothing after;
//   - an hc agent's push names its own pane; another agent's push has no route;
//   - the Live Activity follows one host: a turn takes it over, a silent
//     session_started/session_ended updates it only when it already shows that
//     session (a private pairing without lines shows no session: never);
//   - a tap on a host the phone has opens the pane, or the host's session list
//     (no note) when there is no route; a tap on a host it lacks is ignored and
//     revokes it;
//   - one row per agent session with a pane on the phone's host; an agent pane
//     is an agent.
func genModel(s genScenario) genModelResult {
	m := genModelResult{retiredAt: map[string]int{}}
	x := &m.expect
	x.Rules = []string{"d11", "one_pane_per_session"}
	runs := map[string][2]time.Time{}
	count := map[string]int{}
	known := map[string]bool{}
	for _, p := range s.Pairings {
		if p.Fate == "current" {
			known[p.Host] = true
		}
	}
	index := map[[2]int]int{} // (input, pairing) -> push index
	followPrivate := false
	for _, p := range s.Pairings {
		if p.Host == s.Follow && p.Pairing == "private" {
			followPrivate = true
		}
	}
	shows, shownSession := -1, ""
	rows := map[string]bool{}
	var lastAccepted time.Time
	lost := map[int]bool{}
	for _, k := range s.RouteLost {
		lost[k] = true
	}
	for k, in := range s.Inputs {
		a := s.Agents[in.Agent]
		var route *expectPane
		if a.Address != "" && !lost[k] {
			route = &expectPane{Multiplexer: "hc", Window: a.Address}
		}
		var accepted []string
		for pi, p := range s.Pairings {
			if _, gone := m.retiredAt[p.Host]; gone {
				continue
			}
			if p.Fate == "gone" {
				if count[p.Host] == 0 {
					runs[p.Host] = [2]time.Time{in.At, in.At}
				}
				count[p.Host]++
				// Only while the relay demonstrably works for this Hook: another
				// pairing was accepted since this run of 401s began.
				healthy := !lastAccepted.IsZero() && !lastAccepted.Before(runs[p.Host][0])
				if healthy && count[p.Host] >= retireAfterUnauthorized && in.At.Sub(runs[p.Host][0]) >= retireAfterSpan {
					m.retiredAt[p.Host] = k
					x.Retired = append(x.Retired, expectRetired{Host: p.Host, Input: k})
				}
				continue
			}
			k := k
			index[[2]int{k, pi}] = len(x.Pushes)
			x.Pushes = append(x.Pushes, expectPush{Input: &k, Host: p.Host, Session: a.Session, Category: genCategory[in.Kind], Route: route})
			accepted = append(accepted, p.Host)
			lastAccepted = in.At
			if p.Host == s.Follow {
				lifecycle := in.Kind == "session_start" || in.Kind == "session_end"
				switch {
				case !lifecycle:
					shows, shownSession = k, a.Session
					if followPrivate {
						shownSession = ""
					}
				case !followPrivate && shows >= 0 && shownSession == a.Session:
					shows = k
				}
			}
			if known[p.Host] {
				// B8 (App main): session_ended makes no row and removes the
				// session's older pushed row.
				rows[a.Session] = in.Kind != "session_end"
			}
		}
		for _, u := range s.UserRetired {
			if _, gone := m.retiredAt[u.Host]; !gone && u.After == k {
				m.retiredAt[u.Host] = k
				x.Retired = append(x.Retired, expectRetired{Host: u.Host, Input: k})
			}
		}
		m.accepted = append(m.accepted, accepted)
		m.shows = append(m.shows, shows)
		if s.Follow != "" {
			live := expectLive{Input: k}
			if shows >= 0 {
				v := shows
				live.Shows, live.Session = &v, s.Agents[s.Inputs[v].Agent].Session
			}
			x.LiveActivity = append(x.LiveActivity, live)
		}
	}
	// D12: the phone's open tabs (panes an earlier landing opened) and its
	// reads (row taps, taps on an answered ask, the scheduled read).
	open := map[string]bool{}
	front := "" // the pane of the latest landing: the host's front tab
	reads := genReadTimes(s, known)
	for n, tap := range s.Taps {
		n := n
		pi := -1
		for i, p := range s.Pairings {
			if p.Host == tap.Host {
				pi = i
			}
		}
		push, ok := index[[2]int{tap.Input, pi}]
		if !ok {
			continue
		}
		want := expectTap{Tap: &n, Push: push}
		a := s.Agents[s.Inputs[tap.Input].Agent]
		switch {
		case !known[tap.Host]:
			want.Ignored, want.Revoke = true, true
		case tap.Source == "row" && s.Gen != genVersion && a.Address != "":
			// A row tap opens the row's pane (the inventory row's route),
			// whatever route the push had.
			want.Pane = &expectPane{Multiplexer: "hc", Window: a.Address}
		case tap.Source == "row" && s.Gen != genVersion:
			want.Shown = "list"
		case x.Pushes[push].Route == nil && s.Gen != genVersion && tap.Source == "live_activity":
			// B7: a Live Activity without a route carries no session (it
			// covers the whole host): the host's front tab if one is open,
			// else the session list (which then names no session to drop).
			if front != "" {
				want.Pane, want.Shown = &expectPane{Multiplexer: "hc", Window: front}, "tab_focused"
			} else {
				want.Shown = "list"
			}
		case x.Pushes[push].Route == nil && s.Gen != genVersion && genLatestReadPane(s, reads, tap, a) != "":
			// D12: the latest read lists the session: its pane, focused if an
			// earlier landing opened a tab on it, else opened.
			pane := genLatestReadPane(s, reads, tap, a)
			want.Pane = &expectPane{Multiplexer: "hc", Window: pane}
			if open[pane] {
				want.Shown = "tab_focused"
			}
		case x.Pushes[push].Route == nil && s.Gen != genVersion && s.Pairings[pi].Pairing == "plain" && genProjectPanes(s, s.Inputs[tap.Input].Agent) > 0:
			// B5 (App main): a plaintext push without a route looks its
			// project up among the host's panes: one match opens it
			// (auto_pick); several show the picker, which the user leaves
			// (dimension "user leaves the picker"): nothing opens, the row
			// stays (picker_choice). No match: the session list (below).
			if panes := genProjectPaneList(s, s.Inputs[tap.Input].Agent); len(panes) == 1 {
				want.Shown, want.Pane = "auto_pick", &expectPane{Multiplexer: "hc", Window: panes[0]}
			} else {
				want.Shown = "picker_choice"
			}
		case x.Pushes[push].Route == nil:
			// No route (an agent outside any mux): the host's session list, no
			// note. The note is for a routed pane the host says is gone.
			want.Shown = "list"
		default:
			want.Pane = x.Pushes[push].Route
		}
		if want.Pane != nil {
			open[want.Pane.Window] = true
			front = want.Pane.Window
		}
		x.Taps = append(x.Taps, want)
	}
	for _, a := range s.Agents {
		// A session outside any mux has no pane and no inventory row: its pushed
		// row may end at the next read, so only sessions with a pane are required.
		if rows[a.Session] && a.Address != "" {
			x.Rows = append(x.Rows, map[string]any{"session": a.Session})
		}
		if a.Address != "" {
			x.Kinds = append(x.Kinds, expectKind{Multiplexer: "hc", Window: a.Address, Kind: "agent"})
		}
	}
	return m
}

type genDelivery struct {
	input  int
	host   string
	code   string
	push   map[string]any
	record traceRecord
}

type genRunResult struct {
	// sessions[k]: the followed host's per-session rows (session -> state:
	// running, attention, idle, done) after input k; nil when not observed.
	sessions []map[string]string
	// arrivals[k]: the inputs whose push the followed host's relay first took
	// while the Hook processed input k (a retried push arrives late).
	arrivals   [][]int
	ids        []string
	deliveries []genDelivery
	shown      []string // per input: the event the Live Activity shows after it
	retired    map[string]int
	trace      []traceRecord
	socket     string
	// steps: what the App reads after each input and at each row tap.
	steps []bundleStep
	// liveRows[k]: the relay's live_activities row after input k (nil: none).
	liveRows []*genLiveRow
	// arrivedAt[k][host]: when the relay first took input k's push for that
	// pairing (the phone has it from then on).
	arrivedAt map[int]map[string]time.Time
}

// genLiveRow is the relay's Live Activity row: the shown event and session.
type genLiveRow struct {
	Event   *string `json:"event"`
	Session *string `json:"session"`
}

// genCheck: every way the run differs from the model, as sentences.
func genCheck(s genScenario, m genModelResult, run genRunResult) []string {
	var out []string
	fail := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	x := m.expect
	inputOf := map[string]int{}
	for k, id := range run.ids {
		if id == "" || strings.HasPrefix(id, "in-") {
			fail("input %d (%s): no event decided", k, s.Inputs[k].Kind)
		}
		inputOf[id] = k
	}
	pairing := map[string]int{}
	for i, p := range s.Pairings {
		pairing[p.Host] = i
	}
	// Accepted pushes, in the model's order (input, then pairing).
	var got []genDelivery
	for _, d := range run.deliveries {
		if r, gone := run.retired[d.host]; gone && d.input > r {
			fail("input %d: sent to pairing %s after it was retired at input %d", d.input, d.host, r)
		}
		if d.code == "accepted" {
			got = append(got, d)
		}
	}
	sort.SliceStable(got, func(a, b int) bool {
		if got[a].input != got[b].input {
			return got[a].input < got[b].input
		}
		return pairing[got[a].host] < pairing[got[b].host]
	})
	var pushes []deliveredPush
	for _, d := range got {
		mux := ""
		if s.Agents[s.Inputs[d.input].Agent].Address != "" {
			mux = "hc"
		}
		pushes = append(pushes, deliveredPush{Push: d.push, Accepted: true, Mux: mux})
	}
	for n := 0; n < min(len(got), len(x.Pushes)); n++ {
		want := x.Pushes[n]
		if got[n].input != *want.Input || got[n].host != want.Host {
			fail("push %d: input %d to %s, want input %d to %s", n, got[n].input, got[n].host, *want.Input, want.Host)
			break
		}
		if session := pushString(got[n].push, "details", "session"); session != want.Session {
			fail("push %d: session %s, want %s", n, session, want.Session)
		}
	}
	// The push's own route decides a notification or Live Activity tap; a
	// row tap (gen-lessons on) opens the row's pane from the inventory, which
	// TestGeneratedRowTapsHaveARow checks against the steps.
	var pushTaps []expectTap
	for _, t := range x.Taps {
		if t.Tap != nil && *t.Tap < len(s.Taps) && s.Taps[*t.Tap].Source == "row" && s.Gen != genVersion {
			continue
		}
		if t.Shown == "auto_pick" || (t.Pane != nil && t.Push < len(x.Pushes) && x.Pushes[t.Push].Route == nil) {
			// The App's project lookup or its latest read (D12) picks the
			// pane, not the push's route.
			continue
		}
		pushTaps = append(pushTaps, t)
	}
	out = append(out, checkExpect(&traceExpect{Pushes: x.Pushes, Rules: x.Rules, Taps: pushTaps}, pushes)...)
	wantRetired := map[string]int{}
	for _, r := range x.Retired {
		wantRetired[r.Host] = r.Input
	}
	for host, k := range wantRetired {
		if g, ok := run.retired[host]; !ok || g != k {
			fail("pairing %s: retired at input %v, want input %d", host, func() any {
				if ok {
					return g
				}
				return "never"
			}(), k)
		}
	}
	for host, k := range run.retired {
		if _, ok := wantRetired[host]; !ok {
			fail("pairing %s retired at input %d, want never", host, k)
		}
	}
	if run.sessions != nil {
		want := genSessionRows(s, run.arrivals)
		for k := 0; k < min(len(want), len(run.sessions)); k++ {
			got := run.sessions[k]
			for _, a := range s.Agents {
				if g, w := got[a.Session], want[k][a.Session]; g != w {
					fail("after input %d (%s): session %s row %q, want %q (its newest event by time)", k, s.Inputs[k].Kind, a.Session[:8], g, w)
				}
			}
		}
	}
	for _, live := range x.LiveActivity {
		want := ""
		if live.Shows != nil {
			want = run.ids[*live.Shows]
		}
		if g := run.shown[live.Input]; g != want {
			gk, ok := inputOf[g]
			desc := g
			if g == "" {
				desc = "nothing"
			}
			if ok {
				desc = fmt.Sprintf("input %d (%s)", gk, s.Inputs[gk].Kind)
			}
			wantDesc := "nothing"
			if live.Shows != nil {
				wantDesc = fmt.Sprintf("input %d (%s)", *live.Shows, s.Inputs[*live.Shows].Kind)
			}
			fail("after input %d (%s): the Live Activity shows %s, want %s", live.Input, s.Inputs[live.Input].Kind, desc, wantDesc)
		}
	}
	return out
}

// genSignature is a failure without its numbers and ids: its kind.
func genSignature(problem string) string {
	var b strings.Builder
	for _, word := range strings.Fields(problem) {
		if strings.IndexAny(word, "0123456789") >= 0 {
			word = "#"
		}
		b.WriteString(word + " ")
	}
	return strings.TrimSpace(b.String())
}

// encodeBundleBytes is a bundle as saved in testdata/replay: indented, no
// HTML escaping.
func encodeBundleBytes(b traceBundle) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	enc.Encode(b)
	return buf.Bytes()
}

// labTaps adds taps on every entry point (M92): each push's notification, the
// Live Activity after each input, and each session's row, once right after
// the input (early) and once after the last input (late).
func labTaps(s genScenario) []bundleTap {
	if len(s.Inputs) == 0 {
		return nil
	}
	m := genModel(s)
	last := s.Inputs[len(s.Inputs)-1].At
	var taps []bundleTap
	add := func(at time.Time, source string, input int) {
		taps = append(taps, bundleTap{At: traceAt(at), Source: source, Host: genTapHostFor(s, source), Input: input})
	}
	newest := map[int]int{}
	for k, in := range s.Inputs {
		early := in.At.Add(500 * time.Millisecond)
		late := last.Add(time.Duration(k+1) * time.Second)
		if len(m.accepted[k]) > 0 {
			add(early, "notification", k)
			add(late, "notification", k)
		}
		if m.shows[k] >= 0 {
			add(early, "live_activity", m.shows[k])
		}
		newest[in.Agent] = k
		add(early, "row", k)
	}
	if n := len(m.shows); n > 0 && m.shows[n-1] >= 0 {
		add(last.Add(time.Duration(len(s.Inputs)+1)*time.Second), "live_activity", m.shows[n-1])
	}
	agents := make([]int, 0, len(newest))
	for a := range newest {
		agents = append(agents, a)
	}
	sort.Ints(agents)
	for _, a := range agents {
		add(last.Add(time.Duration(len(s.Inputs)+2+a)*time.Second), "row", newest[a])
	}
	sort.SliceStable(taps, func(a, b int) bool { return taps[a].At < taps[b].At })
	return genRowTapsWithRows(s, taps)
}

// genRowTapsWithRows drops each row tap whose session has no row at the tap
// (the step model's rows: an agent outside any mux, an ended session, a host
// never told): the phone cannot tap a row it does not show.
func genRowTapsWithRows(s genScenario, taps []bundleTap) []bundleTap {
	var out []bundleTap
	for _, tap := range taps {
		if tap.Source == "row" && !genHasRow(s, tap) {
			continue
		}
		out = append(out, tap)
	}
	return out
}

// genHasRow: the tapped push's session has a row in the step model at the
// tap's time.
func genHasRow(s genScenario, tap bundleTap) bool {
	at, _ := time.Parse(time.RFC3339Nano, tap.At)
	n := 0
	for _, in := range s.Inputs {
		if !in.At.After(at) {
			n++
		}
	}
	_, rows := genStepModel(s, n)
	session := s.Agents[s.Inputs[tap.Input].Agent].Session
	for _, r := range rows {
		if r == session {
			return true
		}
	}
	return false
}

// genStepModel is the model at one step, after the first n inputs: each hc
// pane hosts the session of its newest input (one agent at a time); the pane
// is an agent while that session has not ended, a shell otherwise. A row is
// such an occupant whose push reached a host the phone has.
func genStepModel(s genScenario, n int) ([]expectKind, []string) {
	known := map[string]bool{}
	for _, p := range s.Pairings {
		if p.Fate == "current" {
			known[p.Host] = true
		}
	}
	m := genModel(genScenario{Gen: s.Gen, Seed: s.Seed, Agents: s.Agents, Pairings: s.Pairings, Follow: s.Follow, Inputs: s.Inputs[:n]})
	told := map[string]bool{}
	for _, p := range m.expect.Pushes {
		if known[p.Host] {
			told[p.Session] = true
		}
	}
	occupant := map[string]int{} // pane -> input
	for k := 0; k < n; k++ {
		if a := s.Agents[s.Inputs[k].Agent]; a.Address != "" {
			occupant[a.Address] = k
		}
	}
	var kinds []expectKind
	var rows []string
	seen := map[string]bool{}
	for _, a := range s.Agents {
		if a.Address == "" || seen[a.Address] {
			continue
		}
		seen[a.Address] = true
		kind := "shell"
		if k, ok := occupant[a.Address]; ok && s.Inputs[k].Kind != "session_end" {
			kind = "agent"
			if session := s.Agents[s.Inputs[k].Agent].Session; told[session] {
				rows = append(rows, session)
			}
		}
		kinds = append(kinds, expectKind{Multiplexer: "hc", Window: a.Address, Kind: kind})
	}
	sort.Strings(rows)
	return kinds, rows
}

// genStepProblems compares each step's Hook inventory with the model's kinds
// and rows at that step.
func genStepProblems(s genScenario, steps []bundleStep) []string {
	var out []string
	for _, st := range steps {
		if st.Inventory == nil {
			continue
		}
		where := ""
		if st.Input != nil {
			where = fmt.Sprintf("after input %d", *st.Input)
		} else if st.Tap != nil {
			where = fmt.Sprintf("at tap %d", *st.Tap)
		}
		got := map[string]string{}
		var gotRows []string
		for _, c := range st.Inventory.Conversations {
			if c.Route.Multiplexer != "hc" {
				continue
			}
			got[c.Route.Window] = c.Kind
			if c.Kind == "agent" && c.Route.Thread != "" {
				gotRows = append(gotRows, sessionKey(c.Route.Agent, c.Route.Thread))
			}
		}
		for _, k := range st.Kinds {
			if got[k.Window] != k.Kind {
				out = append(out, fmt.Sprintf("%s: hc %s is %q in the Hook's inventory, the model says %q", where, k.Window, got[k.Window], k.Kind))
			}
		}
		if len(got) != len(st.Kinds) {
			out = append(out, fmt.Sprintf("%s: %d hc rows in the Hook's inventory, the model has %d panes", where, len(got), len(st.Kinds)))
		}
		sort.Strings(gotRows)
		var told []string
		for _, r := range gotRows {
			for _, w := range st.Rows {
				if r == w {
					told = append(told, r)
				}
			}
		}
		// Rows: every model row is an agent row of the Hook (an agent row the
		// phone was never told about is the Hook's, not a phone row).
		if len(told) != len(st.Rows) {
			out = append(out, fmt.Sprintf("%s: rows %v, the Hook's agent rows %v", where, st.Rows, gotRows))
		}
	}
	return out
}

// genStepLive fills each step's Live Activity from the model's
// expect.liveActivity (a tap step: as after the input before it) and
// compares it with the relay's row at that step.
func genStepLive(s genScenario, m genModelResult, run *genRunResult) []string {
	if s.Follow == "" {
		return nil
	}
	private := false
	for _, p := range s.Pairings {
		if p.Host == s.Follow && p.Pairing == "private" {
			private = true
		}
	}
	at := map[int]stepLive{}
	for _, l := range m.expect.LiveActivity {
		v := stepLive{Shows: l.Shows}
		if l.Shows != nil {
			in := s.Inputs[*l.Shows]
			v.Event, v.Category, v.State = run.ids[*l.Shows], genCategory[in.Kind], genSessionState(in.Kind)
			if !private {
				v.Session = s.Agents[in.Agent].Session
			}
		}
		at[l.Input] = v
	}
	var out []string
	last := -1
	for i := range run.steps {
		st := &run.steps[i]
		if st.Input != nil {
			last = *st.Input
		}
		if last < 0 {
			continue
		}
		v := at[last]
		st.Live = &v
		if st.Input == nil || last >= len(run.liveRows) {
			continue
		}
		row := run.liveRows[last]
		gotEvent, gotSession := "", ""
		if row != nil && row.Event != nil {
			gotEvent = *row.Event
		}
		if row != nil && row.Session != nil {
			gotSession = *row.Session
		}
		if gotEvent != v.Event {
			out = append(out, fmt.Sprintf("after input %d: the relay's Live Activity shows event %s, the model %s", last, shortTraceID(gotEvent), shortTraceID(v.Event)))
		}
		if v.Event != "" && gotSession != v.Session {
			out = append(out, fmt.Sprintf("after input %d: the relay's Live Activity names session %q, the model %q", last, gotSession, v.Session))
		}
	}
	return out
}

// genTapHost is the pairing the phone taps pushes from: the host its Live
// Activity follows, or with none followed its current pairing's.
func genTapHost(s genScenario) string {
	if s.Follow != "" {
		return s.Follow
	}
	for _, p := range s.Pairings {
		if p.Fate == "current" {
			return p.Host
		}
	}
	return ""
}

// genReadTimes: when the phone reads the Hook's inventory: a row tap from a
// pairing it has, a tap on an answered ask (gen-resolved), the scheduled read.
func genReadTimes(s genScenario, known map[string]bool) []time.Time {
	var reads []time.Time
	for _, tap := range s.Taps {
		at, _ := time.Parse(time.RFC3339Nano, tap.At)
		if !known[tap.Host] {
			continue
		}
		if tap.Source == "row" || (len(s.Resolved) > 0 && tap.Input == s.Resolved[0].Ask && at.After(s.Inputs[s.Resolved[0].Answer].At)) {
			reads = append(reads, at)
		}
	}
	for _, rv := range s.Resolved {
		if at, err := time.Parse(time.RFC3339Nano, rv.ReadAt); err == nil && rv.Read != "none" {
			reads = append(reads, at)
		}
	}
	return reads
}

// genLatestReadPane (D12): the pane the latest read before the tap lists for
// the agent's session ("" when there is no read or it omits the session).
func genLatestReadPane(s genScenario, reads []time.Time, tap bundleTap, a genAgent) string {
	at, _ := time.Parse(time.RFC3339Nano, tap.At)
	latest := time.Time{}
	for _, r := range reads {
		if r.Before(at) && r.After(latest) {
			latest = r
		}
	}
	if latest.IsZero() || a.Address == "" {
		return ""
	}
	n := 0
	for _, in := range s.Inputs {
		if !in.At.After(latest) {
			n++
		}
	}
	occupant := -1
	for k := 0; k < n; k++ {
		if s.Agents[s.Inputs[k].Agent].Address == a.Address {
			occupant = k
		}
	}
	if occupant < 0 || s.Agents[s.Inputs[occupant].Agent].Session != a.Session || s.Inputs[occupant].Kind == "session_end" {
		return ""
	}
	return a.Address
}

// genProjectPanes: the hc panes on the host whose folder is the agent's
// project (the App's project lookup for a push without a route).
func genProjectPanes(s genScenario, agent int) int { return len(genProjectPaneList(s, agent)) }

func genProjectPaneList(s genScenario, agent int) []string {
	var panes []string
	seen := map[string]bool{}
	for _, a := range s.Agents {
		if a.Address != "" && !seen[a.Address] && a.Project == s.Agents[agent].Project {
			seen[a.Address] = true
			panes = append(panes, a.Address)
		}
	}
	return panes
}

// genTapHostFor: a row is one the phone shows for a pairing it has, so a row
// tap is from the current pairing; a notification or Live Activity tap is
// from the followed host (which may be a pairing the phone forgot: its
// pushes still arrive, and a tap revokes it).
func genTapHostFor(s genScenario, source string) string {
	if source == "row" {
		for _, p := range s.Pairings {
			if p.Fate == "current" {
				return p.Host
			}
		}
	}
	return genTapHost(s)
}

// genTapsOnArrived keeps a notification or Live Activity tap only on a push
// the phone has by the tap: the relay took it for the tapped pairing by then,
// and for an answer the phone gets late or never (gen-resolved), not before
// its arrival. Row taps follow the rows rule instead.
func genTapsOnArrived(s genScenario, run genRunResult) []bundleTap {
	var out []bundleTap
	for _, tap := range s.Taps {
		if tap.Source != "row" && !genPhoneHas(s, run, tap) {
			continue
		}
		out = append(out, tap)
	}
	return out
}

func genPhoneHas(s genScenario, run genRunResult, tap bundleTap) bool {
	at, _ := time.Parse(time.RFC3339Nano, tap.At)
	got, ok := run.arrivedAt[tap.Input][tap.Host]
	if !ok || got.After(at) {
		return false
	}
	for _, rv := range s.Resolved {
		if tap.Input != rv.Answer {
			continue
		}
		switch rv.Arrives {
		case "never":
			return false
		case "after":
			phoneAt, _ := time.Parse(time.RFC3339Nano, rv.PhoneAt)
			if phoneAt.After(at) {
				return false
			}
		}
	}
	return true
}

// genReadSessionOr is genReadSession with -1 for a read that omits the
// session.
func genReadSessionOr(s genScenario, agent int, at time.Time) (int, bool) {
	if j, ok := genReadSession(s, agent, at); ok {
		return j, true
	}
	return -1, false
}

// genReadSession: a read of the Hook's inventory at `at` lists the agent's
// session (a row in the step model then); it reflects the session's newest
// input by then.
func genReadSession(s genScenario, agent int, at time.Time) (int, bool) {
	n, newest := 0, -1
	for j, in := range s.Inputs {
		if !in.At.After(at) {
			n++
			if in.Agent == agent {
				newest = j
			}
		}
	}
	_, rows := genStepModel(s, n)
	for _, r := range rows {
		if r == s.Agents[agent].Session {
			return newest, newest >= 0
		}
	}
	return -1, false
}

// genResolvedExpect (B9): for each tap on a resolved ask, the pane it opens
// (the model's tap pane) and the row right after it: the state of the newest
// event of the session (event time = input order) whose push the phone has by
// the tap. The answer's push counts only when it has arrived; every other
// accepted push arrives at its input's time.
func genResolvedExpect(s genScenario, x traceExpect) []expectResolved {
	var out []expectResolved
	panes := map[int]*expectPane{}
	list := map[int]bool{}
	// B7: a Live Activity tap on a push without a route tells the phone
	// nothing about any session.
	blind := map[int]bool{}
	for _, t := range x.Taps {
		if t.Tap != nil && s.Taps[*t.Tap].Source == "live_activity" && t.Push < len(x.Pushes) && x.Pushes[t.Push].Route == nil {
			blind[*t.Tap] = true
		}
	}
	for _, t := range x.Taps {
		if t.Tap != nil {
			panes[*t.Tap] = t.Pane
			// A list landing drops the session it names; a Live Activity
			// tap without a route names none (B7).
			list[*t.Tap] = t.Shown == "list" && !(s.Taps[*t.Tap].Source == "live_activity" && t.Push < len(x.Pushes) && x.Pushes[t.Push].Route == nil)
		}
	}
	tapAt := func(n int) time.Time {
		at, _ := time.Parse(time.RFC3339Nano, s.Taps[n].At)
		return at
	}
	// A tap from a pairing the phone does not have (forgotten) is dropped by
	// the App (decide.host_unknown, revoke): no landing, no read, no row change.
	known := map[string]bool{}
	for _, p := range s.Pairings {
		if p.Fate == "current" {
			known[p.Host] = true
		}
	}
	for _, rv := range s.Resolved {
		ask := s.Inputs[rv.Ask]
		readAt, scheduled := time.Time{}, false
		if at, err := time.Parse(time.RFC3339Nano, rv.ReadAt); err == nil && rv.Read != "none" {
			readAt, scheduled = at, true
		}
		// A read at `at` (a row tap, a tap on the answered ask, the scheduled
		// read) tells the phone the session's newest input by then, when the
		// Hook's inventory lists the session.
		isRead := func(n int) bool {
			if !known[s.Taps[n].Host] {
				return false
			}
			return s.Taps[n].Source == "row" || (s.Taps[n].Input == rv.Ask && tapAt(n).After(s.Inputs[rv.Answer].At))
		}
		for n, tap := range s.Taps {
			at := tapAt(n)
			if tap.Input != rv.Ask || !at.After(s.Inputs[rv.Answer].At) {
				continue
			}
			// B5: a landing on the session list (no route) removes the pushed
			// row; only what reaches the phone after it brings a row back.
			removed := time.Time{}
			for m := 0; m <= n; m++ {
				if list[m] && s.Inputs[s.Taps[m].Input].Agent == ask.Agent {
					removed = tapAt(m)
				}
			}
			// What the phone knows (Astra ruling): a push only once it is
			// tapped (a banner arriving in the background makes no row), and
			// every read; by event time, after the last list landing. The
			// tapped push itself is known from this tap on.
			// A1/A3: the latest read (after the last landing, before this
			// tap) is the base: it shows the session's newest input as of
			// then, or no row when it omits the session. A tapped push counts
			// only when it is newer than that read (event time); with no read,
			// every tap so far counts. A banner never makes a row by itself.
			newest := -1
			if !(list[n]) {
				base, baseAt := -1, time.Time{}
				for m := 0; m < n; m++ {
					if isRead(m) && tapAt(m).After(removed) && !tapAt(m).Before(baseAt) {
						baseAt = tapAt(m)
						base, _ = genReadSessionOr(s, ask.Agent, baseAt)
					}
				}
				if scheduled && !readAt.After(at) && readAt.After(removed) && !readAt.Before(baseAt) {
					baseAt = readAt
					base, _ = genReadSessionOr(s, ask.Agent, baseAt)
				}
				newest = base
				for m := 0; m <= n; m++ {
					tm := s.Taps[m]
					if tm.Source == "row" || !known[tm.Host] || list[m] || blind[m] || !tapAt(m).After(removed) {
						continue
					}
					if s.Inputs[tm.Input].Agent != ask.Agent || (!baseAt.IsZero() && !s.Inputs[tm.Input].At.After(baseAt)) {
						continue
					}
					if tm.Input > newest {
						newest = tm.Input
					}
				}
			}
			row := ""
			if newest >= 0 {
				row = genSessionState(s.Inputs[newest].Kind)
			}
			if !known[tap.Host] {
				// Dropped: the row stays what the phone knew, nothing opens.
				out = append(out, expectResolved{Tap: n, Ask: rv.Ask, Answer: rv.Answer, Arrives: rv.Arrives,
					Session: s.Agents[ask.Agent].Session, Row: row, RowAfterRead: row, Ignored: true})
				continue
			}
			// The tap's own read lands after it and replaces the base (A1/A3):
			// the Hook's state at the tap when it lists the session, else no
			// row (no tapped push is newer than this read).
			after := ""
			if j, ok := genReadSession(s, ask.Agent, at); ok {
				after = genSessionState(s.Inputs[j].Kind)
			}
			out = append(out, expectResolved{Tap: n, Ask: rv.Ask, Answer: rv.Answer, Arrives: rv.Arrives,
				Session: s.Agents[ask.Agent].Session, Pane: panes[n], Row: row, RowAfterRead: after})
		}
	}
	return out
}

// genExpect is the model's outcome for a run. With faults (gen-lessons) the
// pushes arrive in an order the environment chose: the Live Activity is
// expected from that order under the event-time rule (lessons rule 2): an
// older push that arrives late never takes it from a newer one.
func genExpect(s genScenario, run genRunResult) genModelResult {
	m := genModel(s)
	if len(s.Faults) > 0 && s.Follow != "" {
		m.expect.LiveActivity = genLiveByEventTime(s, run.arrivals)
	}
	if len(s.Resolved) > 0 {
		m.expect.Resolved = genResolvedExpect(s, m.expect)
	}
	return m
}

// genLiveByEventTime: after input k, the Live Activity shows the newest (in
// event time, which is input order) turn push that has arrived; a lifecycle
// push updates it only when it is newer and of the session it shows; a
// private pairing without lines shows no session (lifecycle never updates).
func genLiveByEventTime(s genScenario, arrivals [][]int) []expectLive {
	followPrivate := false
	for _, p := range s.Pairings {
		if p.Host == s.Follow && p.Pairing == "private" {
			followPrivate = true
		}
	}
	shows, session := -1, ""
	var out []expectLive
	for k := range s.Inputs {
		if k < len(arrivals) {
			for _, j := range arrivals[k] {
				in := s.Inputs[j]
				a := s.Agents[in.Agent]
				lifecycle := in.Kind == "session_start" || in.Kind == "session_end"
				switch {
				case j <= shows:
					// Older than what it shows: ignored.
				case !lifecycle:
					shows, session = j, a.Session
					if followPrivate {
						session = ""
					}
				case !followPrivate && shows >= 0 && session == a.Session:
					shows = j
				}
			}
		}
		live := expectLive{Input: k}
		if shows >= 0 {
			v := shows
			live.Shows, live.Session = &v, s.Agents[s.Inputs[v].Agent].Session
		}
		out = append(out, live)
	}
	return out
}

// genSessionState is the row a session's event leaves on the relay ("" for
// none: session_ended removes it), as the Live Activity aggregates them.
func genSessionState(kind string) string {
	switch kind {
	case "prompt", "resume", "invocation":
		return "running"
	case "question", "approval":
		return "attention"
	case "session_start":
		return "idle"
	case "session_end":
		return ""
	}
	return "done"
}

// genSessionRows: after input k, each session's row on the followed host is
// what its newest arrived event (by event time, input order) says; an older
// event that arrives late changes nothing. A private pairing without lines
// shows the relay no session: no rows.
func genSessionRows(s genScenario, arrivals [][]int) []map[string]string {
	readable := false
	for _, p := range s.Pairings {
		if p.Host == s.Follow && p.Pairing != "private" {
			readable = true
		}
	}
	newest := map[string]int{}
	var out []map[string]string
	for k := range s.Inputs {
		if k < len(arrivals) && readable {
			for _, j := range arrivals[k] {
				session := s.Agents[s.Inputs[j].Agent].Session
				if n, ok := newest[session]; !ok || j > n {
					newest[session] = j
				}
			}
		}
		rows := map[string]string{}
		for session, j := range newest {
			if state := genSessionState(s.Inputs[j].Kind); state != "" {
				rows[session] = state
			}
		}
		out = append(out, rows)
	}
	return out
}

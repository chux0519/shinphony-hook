package main

// The "resolved elsewhere" dimension (iter-20261120-p3-lab,
// resolved-elsewhere.md, invariant B9) as a third corpus,
// testdata/gen/gen-resolved-v1.jsonl.gz. gen-v1 and gen-lessons-v1 stay as
// they are.
//
// Each seed asks (question or approval) in one session, and the user answers
// on the host: a prompt of the same session (Claude's answer is a
// UserPromptSubmit, which the Hook sends as a silent task_started). The
// phone gets the answer's push before the taps on the ask, after the first of
// them, or never (it learns only by a read: the bundle's steps hold the Hook's
// inventory at every tap). Sometimes the session asks again (E4) or stops
// (E5) after the answer. The ask's push is tapped from every entry point
// (notification, the Live Activity when it shows the ask, the row), right
// after the answer and late (Notification Center), cold and warm.
//
//	go test -run TestGeneratedResolved -update-gen .

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

const (
	genResolvedVersion = "gen-resolved-v1"
	genResolvedSeeds   = 200
)

func genResolvedFor(seed int64) genScenario {
	s := genScenarioFor(seed)
	s.Gen = genResolvedVersion
	genOwnProjects(&s)
	r := rand.New(rand.NewSource(seed*104729 + 31))

	// The ask: an existing question or approval, or one placed after a prompt.
	type marked struct {
		genInput
		tag string
	}
	var inputs []marked
	for _, in := range s.Inputs {
		inputs = append(inputs, marked{genInput: in})
	}
	ask := -1
	var asks []int
	for k, in := range inputs {
		if in.Kind == "question" || in.Kind == "approval" {
			asks = append(asks, k)
		}
	}
	if len(asks) > 0 && r.Intn(3) != 0 {
		ask = asks[r.Intn(len(asks))]
	} else {
		var prompts []int
		for k, in := range inputs {
			if in.Kind == "prompt" {
				prompts = append(prompts, k)
			}
		}
		p := prompts[r.Intn(len(prompts))]
		// Inside the turn: a third of the way to the session's next input.
		turn := 60 * time.Second
		for _, in := range inputs {
			if in.Agent == inputs[p].Agent && in.At.After(inputs[p].At) && in.At.Sub(inputs[p].At) < turn {
				turn = in.At.Sub(inputs[p].At)
			}
		}
		inputs = append(inputs, marked{genInput{inputs[p].At.Add(max(time.Second, turn/3)), inputs[p].Agent, []string{"question", "approval"}[r.Intn(2)]}, ""})
		ask = len(inputs) - 1
	}
	inputs[ask].tag = "ask"
	agent := inputs[ask].Agent
	// The answer comes before the session's next input, which may be a new
	// ask (E4) or its stop (E5).
	next := time.Time{}
	for _, in := range inputs {
		if in.Agent == agent && in.At.After(inputs[ask].At) && (next.IsZero() || in.At.Before(next)) {
			next = in.At
		}
	}
	gap := 90 * time.Second
	if !next.IsZero() {
		gap = next.Sub(inputs[ask].At)
	}
	answerAt := inputs[ask].At.Add(max(time.Second, gap/3))
	inputs = append(inputs, marked{genInput{answerAt, agent, "prompt"}, "answer"})
	rv := genResolved{Arrives: []string{"before", "after", "never"}[r.Intn(3)]}
	switch r.Intn(3) {
	case 0:
		rv.Again = true
		inputs = append(inputs, marked{genInput{answerAt.Add(max(time.Second, gap/6)), agent, inputs[ask].Kind}, ""})
	case 1:
		if next.IsZero() {
			rv.Finished = true
			inputs = append(inputs, marked{genInput{answerAt.Add(time.Duration(5+r.Intn(60)) * time.Second), agent, "stop"}, ""})
		}
	}
	sort.SliceStable(inputs, func(i, j int) bool { return inputs[i].At.Before(inputs[j].At) })
	for i := 1; i < len(inputs); i++ {
		if !inputs[i].At.After(inputs[i-1].At) {
			inputs[i].At = inputs[i-1].At.Add(time.Second)
		}
	}
	s.Inputs = nil
	for k, in := range inputs {
		switch in.tag {
		case "ask":
			rv.Ask = k
		case "answer":
			rv.Answer = k
		}
		s.Inputs = append(s.Inputs, in.genInput)
	}
	if rv.Finished {
		for k := rv.Answer + 1; k < len(s.Inputs); k++ {
			if s.Inputs[k].Agent == agent && s.Inputs[k].Kind != "stop" && s.Inputs[k].Kind != "session_end" {
				rv.Finished = false
			}
		}
	}

	// Route lost (lab finding B), never on the ask or its answer.
	for _, k := range genRouteLost(s, seed) {
		if k != rv.Ask && k != rv.Answer {
			s.RouteLost = append(s.RouteLost, k)
		}
	}
	// The taps: every entry point on every push (labTaps), and on the ask's
	// push from each source right after the answer and late, cold or warm.
	s.Taps = labTaps(s)
	m := genModel(s)
	answer := s.Inputs[rv.Answer].At
	last := s.Inputs[len(s.Inputs)-1].At
	first := answer.Add(time.Duration(2+r.Intn(10)) * time.Second)
	if rv.Answer+1 < len(s.Inputs) && !first.Before(s.Inputs[rv.Answer+1].At) {
		first = answer.Add(s.Inputs[rv.Answer+1].At.Sub(answer) / 2).Truncate(time.Millisecond)
	}
	sources := []string{"notification", "row"}
	if len(m.accepted[rv.Ask]) > 0 && m.shows[rv.Ask] == rv.Ask {
		sources = append(sources, "live_activity")
	}
	for n, source := range sources {
		for _, at := range []time.Time{first.Add(time.Duration(n) * 100 * time.Millisecond), last.Add(time.Duration(30+n) * time.Second)} {
			s.Taps = append(s.Taps, bundleTap{At: traceAt(at), Source: source, Host: genTapHostFor(s, source), Input: rv.Ask, Cold: r.Intn(2) == 0})
		}
	}
	if rv.Arrives == "after" {
		rv.PhoneAt = traceAt(first.Add(time.Duration(1+r.Intn(5)) * time.Second))
	}
	// The phone's own read (E2/E3): none, before the first tap on the ask, or
	// once the answer's push arrived (never: after the answer).
	rv.Read = []string{"none", "before_tap", "after_arrival"}[r.Intn(3)]
	switch rv.Read {
	case "before_tap":
		rv.ReadAt = traceAt(answer.Add(first.Sub(answer) / 2).Truncate(time.Millisecond))
	case "after_arrival":
		arrival := answer
		if rv.Arrives == "after" {
			arrival, _ = time.Parse(time.RFC3339Nano, rv.PhoneAt)
		}
		rv.ReadAt = traceAt(arrival.Add(2 * time.Second))
	}
	s.Resolved = []genResolved{rv}
	s.Taps = genRowTapsWithRows(s, s.Taps)
	sort.SliceStable(s.Taps, func(a, b int) bool { return s.Taps[a].At < s.Taps[b].At })
	// Times with and without fractions sort apart as text: by time.
	sort.SliceStable(s.Taps, func(a, b int) bool {
		x, _ := time.Parse(time.RFC3339Nano, s.Taps[a].At)
		y, _ := time.Parse(time.RFC3339Nano, s.Taps[b].At)
		return x.Before(y)
	})
	return s
}

var genResolvedCorpus = genCorpus{version: genResolvedVersion, prefix: "gen-resolved", seeds: genResolvedSeeds, scenario: genResolvedFor}

func TestGeneratedResolved(t *testing.T) { genCorpusTest(t, genResolvedCorpus) }

// The dimension's own shape: every seed has one resolved ask with taps on it
// after the answer from at least two sources, early and late; the three
// arrivals all occur; the B9 rows follow event time.
func TestGeneratedResolvedShape(t *testing.T) {
	arrives := map[string]int{}
	cold := 0
	for seed := int64(1); seed <= genResolvedSeeds; seed++ {
		s := genResolvedFor(seed)
		if len(s.Resolved) != 1 {
			t.Fatalf("seed %d: %d resolved", seed, len(s.Resolved))
		}
		rv := s.Resolved[0]
		ask, answer := s.Inputs[rv.Ask], s.Inputs[rv.Answer]
		if ask.Agent != answer.Agent || answer.Kind != "prompt" || (ask.Kind != "question" && ask.Kind != "approval") || !answer.At.After(ask.At) {
			t.Fatalf("seed %d: ask %+v answer %+v", seed, ask, answer)
		}
		for k := rv.Ask + 1; k < rv.Answer; k++ {
			if s.Inputs[k].Agent == ask.Agent {
				t.Fatalf("seed %d: input %d of the session between the ask and the answer", seed, k)
			}
		}
		arrives[rv.Arrives]++
		x := genResolvedExpect(s, genModel(s).expect)
		// At least the notification taps (early and late); a row tap only
		// while the session has a row.
		if len(x) < 2 {
			t.Fatalf("seed %d: %d resolved taps", seed, len(x))
		}
		for _, e := range x {
			cold += map[bool]int{true: 1}[s.Taps[e.Tap].Cold]
			at, _ := time.Parse(time.RFC3339Nano, s.Taps[e.Tap].At)
			if !at.After(answer.At) {
				t.Fatalf("seed %d tap %d: before the answer", seed, e.Tap)
			}
		}
	}
	reads := map[string]int{}
	for seed := int64(1); seed <= genResolvedSeeds; seed++ {
		reads[genResolvedFor(seed).Resolved[0].Read]++
	}
	for _, rd := range []string{"none", "before_tap", "after_arrival"} {
		if reads[rd] < genResolvedSeeds/6 {
			t.Errorf("read %s: %d seeds", rd, reads[rd])
		}
	}
	for _, a := range []string{"before", "after", "never"} {
		if arrives[a] < genResolvedSeeds/6 {
			t.Errorf("arrives %s: %d seeds", a, arrives[a])
		}
	}
	if cold == 0 {
		t.Error("no cold tap")
	}
}

// B9 reads: every tap on an answered ask has its read step (read "tap"), and
// expect.resolved[].rowAfterRead is what that read's inventory says for the
// session (no row when it does not list it: the read replaces the base).
func TestGeneratedResolvedReadsAgree(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "gen", genResolvedVersion+".jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	r, _ := gzip.NewReader(f)
	raw, _ := io.ReadAll(r)
	f.Close()
	state := map[string]string{"working": "running", "question": "attention", "approval": "attention", "done": "done", "idle": "idle"}
	checked, listed, scheduled, ignored := 0, 0, 0, 0
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var b traceBundle
		json.Unmarshal(line, &b)
		reads := map[int]bundleStep{}
		for _, st := range b.Steps {
			if st.Read == "tap" && st.Tap != nil {
				reads[*st.Tap] = st
			}
			if st.Read == "scheduled" {
				scheduled++
			}
		}
		for _, e := range b.Expect.Resolved {
			if e.Ignored {
				// Dropped by the App: no read, no change, nothing opens.
				if _, read := reads[e.Tap]; read || e.Pane != nil || e.RowAfterRead != e.Row {
					t.Errorf("%s tap %d: an ignored tap reads, opens %v or changes the row (%q -> %q)", b.Name, e.Tap, e.Pane, e.Row, e.RowAfterRead)
				}
				ignored++
				continue
			}
			st, ok := reads[e.Tap]
			if !ok || st.Inventory == nil {
				t.Errorf("%s tap %d: no read step", b.Name, e.Tap)
				continue
			}
			checked++
			want := "" // A1/A3: the tap's read replaces the base
			for _, c := range st.Inventory.Conversations {
				if c.Route.Thread != "" && sessionKey(c.Route.Agent, c.Route.Thread) == e.Session {
					want = state[c.State]
					listed++
				}
			}
			if e.RowAfterRead != want {
				t.Errorf("%s tap %d: rowAfterRead %q, the read's inventory says %q (row %q)", b.Name, e.Tap, e.RowAfterRead, want, e.Row)
			}
		}
	}
	if scheduled == 0 || listed == 0 {
		t.Fatalf("scheduled reads %d, reads listing the session %d", scheduled, listed)
	}
	if ignored == 0 {
		t.Error("no tap from a pairing the phone does not have")
	}
	t.Logf("%d tap reads (%d list the session), %d scheduled reads, %d ignored taps", checked, listed, scheduled, ignored)
}

// B9 rows from the bundle's own evidence (Astra rulings 1 and 2): for every
// tap on an answered ask, row is the newest state, by event time, among the
// pushes the phone has and every read before the tap (scheduled, row taps,
// earlier taps on the ask: what its inventory says for the session, as of the
// inventory's `since`); a landing on the session list (B5) removes the row,
// and only what reaches the phone after it counts.
func TestGeneratedResolvedRowsFromTheBundle(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "gen", genResolvedVersion+".jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	r, _ := gzip.NewReader(f)
	raw, _ := io.ReadAll(r)
	f.Close()
	state := map[string]string{"working": "running", "question": "attention", "approval": "attention", "done": "done", "idle": "idle"}
	checked, fromReads, landings := 0, 0, 0
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var b traceBundle
		json.Unmarshal(line, &b)
		var s genScenario
		json.Unmarshal(b.Scenario, &s)
		rv := s.Resolved[0]
		list := map[int]bool{}
		for _, x := range b.Expect.Taps {
			if x.Tap != nil {
				// A route-less Live Activity tap names no session (B7).
				list[*x.Tap] = x.Shown == "list" && !(b.Taps[*x.Tap].Source == "live_activity" && b.Expect.Pushes[x.Push].Route == nil)
			}
		}
		type known struct {
			at    time.Time // when the phone learnt it
			event time.Time // the event time it is about
			state string
		}
		session := s.Agents[s.Inputs[rv.Ask].Agent].Session
		readOf := func(st bundleStep) (known, bool) {
			at, _ := time.Parse(time.RFC3339Nano, st.At)
			for _, c := range st.Inventory.Conversations {
				if c.Route.Thread != "" && sessionKey(c.Route.Agent, c.Route.Thread) == session {
					return known{at, time.Unix(c.Since, 0), state[c.State]}, true
				}
			}
			return known{}, false
		}
		for _, e := range b.Expect.Resolved {
			tapAt, _ := time.Parse(time.RFC3339Nano, b.Taps[e.Tap].At)
			// The phone learns a push only by tapping it (Astra ruling): every
			// earlier tap (and this one) on a push of the session from a
			// pairing it has, not a row tap, not a list landing.
			var all []known
			ignored := map[int]bool{}
			for _, x := range b.Expect.Taps {
				if x.Tap != nil && x.Ignored {
					ignored[*x.Tap] = true
				}
			}
			blind := map[int]bool{}
			for _, x := range b.Expect.Taps {
				if x.Tap != nil && b.Taps[*x.Tap].Source == "live_activity" && b.Expect.Pushes[x.Push].Route == nil {
					blind[*x.Tap] = true // B7: tells nothing about any session
				}
			}
			for m := 0; m <= e.Tap; m++ {
				tm := b.Taps[m]
				if tm.Source == "row" || ignored[m] || list[m] || blind[m] || s.Inputs[tm.Input].Agent != s.Inputs[rv.Ask].Agent {
					continue
				}
				at, _ := time.Parse(time.RFC3339Nano, tm.At)
				all = append(all, known{at, s.Inputs[tm.Input].At, genSessionState(s.Inputs[tm.Input].Kind)})
			}
			removed := time.Time{}
			for m := 0; m <= e.Tap; m++ {
				if list[m] && s.Inputs[b.Taps[m].Input].Agent == s.Inputs[rv.Ask].Agent {
					removed, _ = time.Parse(time.RFC3339Nano, b.Taps[m].At)
				}
			}
			// A1/A3: the latest read before the tap (after the last landing)
			// is the base: its state for the session, or no row if it omits
			// it; only a tapped push newer than that read counts on top.
			var base *known
			baseAt := time.Time{}
			for _, st := range b.Steps {
				if st.Read == "" || st.Inventory == nil {
					continue
				}
				at, _ := time.Parse(time.RFC3339Nano, st.At)
				before := st.Tap != nil && *st.Tap < e.Tap
				if st.Tap == nil {
					before = !at.After(tapAt)
				}
				if !before || !at.After(removed) || at.Before(baseAt) {
					continue
				}
				baseAt, base = at, nil
				if k, ok := readOf(st); ok {
					base = &k
				}
			}
			want, newest := "", time.Time{}
			if list[e.Tap] {
				landings++
			} else {
				if base != nil {
					want, newest = base.state, base.event
				}
				for _, k := range all {
					if !k.at.After(removed) || (!baseAt.IsZero() && !k.event.After(baseAt)) {
						continue
					}
					if !k.event.Before(newest) {
						newest, want = k.event, k.state
					}
				}
			}
			if want != e.Row {
				t.Errorf("%s tap %d: row %q, the bundle's pushes and reads say %q", b.Name, e.Tap, e.Row, want)
			}
			checked++
			for _, k := range all {
				if k.event.After(s.Inputs[rv.Ask].At) && k.at.After(removed) && k.event.Equal(newest) && k.at.Before(tapAt) && !list[e.Tap] {
					fromReads++
					break
				}
			}
		}
	}
	if landings == 0 {
		t.Error("no tap lands on the session list")
	}
	t.Logf("%d taps on answered asks agree (%d land on the list)", checked, landings)
}

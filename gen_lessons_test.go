package main

// The lessons dimensions (P3 part 10, review rules M91 and M92) as a second
// generated corpus, testdata/gen/gen-lessons-v1.jsonl.gz. gen-v1 stays as it
// is (the App syncs it by checksum).
//
//   - async late or failing (M91): the relay answers some pushes 503 for one
//     to three attempts, or takes a push and the answer is lost (the Hook
//     times out and retries, the relay answers duplicate). A retried push
//     arrives late, after newer ones. The model: each push reaches the phone
//     once, and the Live Activity never goes back to an older event.
//   - every entry point (M92): a tap on each push's notification, on the Live
//     Activity after each input, and on each session's row, each early (right
//     after its input) and late (after the last input).
//
//	go test -run TestGeneratedLessons -update-gen .

import (
	"bytes"
	"fmt"
	"compress/gzip"
	"encoding/json"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const genLessonsSeeds = 200

func genLessonsFor(seed int64) genScenario {
	s := genScenarioFor(seed)
	s.Gen = "gen-lessons-v1"
	r := rand.New(rand.NewSource(seed*7919 + 17))
	for k := range s.Inputs {
		if r.Intn(4) != 0 {
			continue
		}
		f := genFault{Input: k, Kind: "5xx", Times: 1 + r.Intn(3)}
		if r.Intn(3) == 0 {
			f = genFault{Input: k, Kind: "slow"}
		}
		s.Faults = append(s.Faults, f)
	}
	genOwnProjects(&s)
	s.RouteLost = genRouteLost(s, seed)
	s.Taps = labTaps(s)
	return s
}

// genOwnProjects gives each agent outside any mux a project of its own. The
// panes have folders (their project), and the Hook's inventory attaches a
// session without route facts to the one pane in its project folder; that
// fallback is the Hook's, not what these corpora test.
func genOwnProjects(s *genScenario) {
	for i := range s.Agents {
		if s.Agents[i].Address == "" {
			s.Agents[i].Project = fmt.Sprintf("outside-%d", i)
		}
	}
}

// genRouteLost (lessons rule from lab finding B): in about a third of the
// seeds, one hc agent's input loses its route (the capture fails), so its push
// goes without one and a tap on it lands on the session list.
func genRouteLost(s genScenario, seed int64) []int {
	r := rand.New(rand.NewSource(seed*6151 + 3))
	if r.Intn(3) != 0 {
		return nil
	}
	var hc []int
	for k, in := range s.Inputs {
		if s.Agents[in.Agent].Address != "" {
			hc = append(hc, k)
		}
	}
	if len(hc) == 0 {
		return nil
	}
	return []int{hc[r.Intn(len(hc))]}
}

var genLessons = genCorpus{version: "gen-lessons-v1", prefix: "gen-lessons", seeds: genLessonsSeeds, scenario: genLessonsFor}

func TestGeneratedLessons(t *testing.T) { genCorpusTest(t, genLessons) }

// Every step of every stored seed (gen-lessons-v1, gen-resolved-v1): the
// expectation in steps[] is the model's at that step, and the model agrees
// with the Hook's own inventory recorded there (the App checks each step
// against these, never the end state alone).
func TestGeneratedStepsAgreeWithTheHook(t *testing.T) {
	for _, c := range []genCorpus{genLessons, genResolvedCorpus} {
		f, err := os.Open(filepath.Join("testdata", "gen", c.version+".jsonl.gz"))
		if err != nil {
			t.Fatal(err)
		}
		r, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(r)
		f.Close()
		lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
		if len(lines) != int(c.seeds) {
			t.Fatalf("%s: %d bundles", c.version, len(lines))
		}
		steps := 0
		for _, line := range lines {
			var b traceBundle
			if err := json.Unmarshal(line, &b); err != nil {
				t.Fatal(err)
			}
			var s genScenario
			json.Unmarshal(b.Scenario, &s)
			for _, st := range b.Steps {
				steps++
				var at time.Time
				n := 0
				if st.Input != nil {
					n = *st.Input + 1
				} else {
					at, _ = time.Parse(time.RFC3339Nano, st.At)
					for _, in := range s.Inputs {
						if !in.At.After(at) {
							n++
						}
					}
				}
				kinds, rows := genStepModel(s, n)
				if g, w := must(json.Marshal(st.Kinds)), must(json.Marshal(kinds)); string(g) != string(w) {
					t.Errorf("%s step at %s: kinds %s, model %s", b.Name, st.At, g, w)
				}
				if g, w := must(json.Marshal(st.Rows)), must(json.Marshal(rows)); string(g) != string(w) {
					t.Errorf("%s step at %s: rows %s, model %s", b.Name, st.At, g, w)
				}
			}
			for _, p := range genStepProblems(s, b.Steps) {
				t.Errorf("%s: %s", b.Name, p)
			}
		}
		if steps == 0 {
			t.Fatalf("%s: no steps", c.version)
		}
		t.Logf("%s: %d steps of %d seeds agree", c.version, steps, c.seeds)
	}
}

// A row tap names a session the phone shows a row for: every taps[] with
// source row has a step at that tap whose rows hold the tapped push's session.
func TestGeneratedRowTapsHaveARow(t *testing.T) { // and every other tap is on a push the phone has
	for _, c := range []genCorpus{genLessons, genResolvedCorpus} {
		f, err := os.Open(filepath.Join("testdata", "gen", c.version+".jsonl.gz"))
		if err != nil {
			t.Fatal(err)
		}
		r, _ := gzip.NewReader(f)
		raw, _ := io.ReadAll(r)
		f.Close()
		taps := 0
		for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
			var b traceBundle
			json.Unmarshal(line, &b)
			var s genScenario
			json.Unmarshal(b.Scenario, &s)
			rows := map[int][]string{}
			paneAt := map[int]map[string]string{} // tap -> session -> the inventory row's window
			for _, st := range b.Steps {
				if st.Tap != nil {
					rows[*st.Tap] = st.Rows
					if st.Inventory != nil {
						panes := map[string]string{}
						for _, c := range st.Inventory.Conversations {
							if c.Route.Thread != "" {
								panes[sessionKey(c.Route.Agent, c.Route.Thread)] = c.Route.Window
							}
						}
						paneAt[*st.Tap] = panes
					}
				}
			}
			expectTaps := map[int]expectTap{}
			for _, x := range b.Expect.Taps {
				if x.Tap != nil {
					expectTaps[*x.Tap] = x
				}
			}
			// When the relay took each push for each pairing.
			ids := []string{}
			for _, rec := range b.Hook {
				if rec.Layer == "hook" && rec.Step == "input" {
					ids = append(ids, rec.Event)
				}
			}
			// A duplicate accept means an earlier attempt reached the relay and
			// only its answer was lost (a deliver without an HTTP status): the
			// phone has the push from that attempt.
			took := map[string]time.Time{}
			lost := map[string]time.Time{}
			for _, rec := range b.Hook {
				at, _ := time.Parse(time.RFC3339Nano, rec.At)
				key := rec.Event + " " + fmt.Sprint(rec.Data["host"])
				code := fmt.Sprint(rec.Data["code"])
				if rec.Layer == "hook" && rec.Step == "deliver" && rec.Data["host"] != nil && rec.Outcome == "retry" && !strings.HasPrefix(code, "http_") {
					if old, ok := lost[key]; !ok || at.Before(old) {
						lost[key] = at
					}
				}
				if rec.Layer == "relay" && rec.Step == "accept" {
					if rec.Data["duplicate"] == true {
						if l, ok := lost[key]; ok {
							at = l
						}
					}
					if old, ok := took[key]; !ok || at.Before(old) {
						took[key] = at
					}
				}
			}
			// D12: the read steps (row taps; in gen-resolved every step with
			// `read`) in time order, and the panes earlier landings opened.
			type readStep struct {
				at    time.Time
				panes map[string]string
			}
			var readSteps []readStep
			for _, st := range b.Steps {
				if st.Inventory == nil || (st.Read == "" && st.Tap == nil) {
					continue
				}
				at, _ := time.Parse(time.RFC3339Nano, st.At)
				panes := map[string]string{}
				for _, c := range st.Inventory.Conversations {
					if c.Route.Thread != "" {
						panes[sessionKey(c.Route.Agent, c.Route.Thread)] = c.Route.Window
					}
				}
				readSteps = append(readSteps, readStep{at, panes})
			}
			opened := map[string]bool{}
			front := ""
			for n, tap := range b.Taps {
				x, hasX := expectTaps[n]
				if tap.Source == "live_activity" && hasX && !x.Ignored && x.Push < len(b.Expect.Pushes) && b.Expect.Pushes[x.Push].Route == nil {
					// B7: no session: the front tab (latest landing) or the list.
					got := ""
					if x.Pane != nil {
						got = x.Pane.Window
					}
					if (front == "" && (x.Shown != "list" || got != "")) || (front != "" && (x.Shown != "tab_focused" || got != front)) {
						t.Errorf("%s tap %d (Live Activity, no route): expect pane %q shown %q, the front tab is %q", b.Name, n, got, x.Shown, front)
					}
				}
				if tap.Source == "notification" && hasX && !x.Ignored && x.Push < len(b.Expect.Pushes) && b.Expect.Pushes[x.Push].Route == nil {
					at, _ := time.Parse(time.RFC3339Nano, tap.At)
					var latest *readStep
					for i := range readSteps {
						if readSteps[i].at.Before(at) && (latest == nil || !readSteps[i].at.Before(latest.at)) {
							latest = &readSteps[i]
						}
					}
					session := s.Agents[s.Inputs[tap.Input].Agent].Session
					if latest != nil && latest.panes[session] != "" {
						want := latest.panes[session]
						got := ""
						if x.Pane != nil {
							got = x.Pane.Window
						}
						if got != want || (x.Shown == "tab_focused") != opened[want] {
							t.Errorf("%s tap %d (%s, no route): the latest read lists the session on %s (tab open %v); expect pane %q shown %q", b.Name, n, tap.Source, want, opened[want], got, x.Shown)
						}
					}
				}
				if hasX && x.Pane != nil {
					opened[x.Pane.Window] = true
					front = x.Pane.Window
				}
				if tap.Source != "row" {
					// A notification or Live Activity tap is on a push the
					// phone has by then.
					at, _ := time.Parse(time.RFC3339Nano, tap.At)
					got, ok := took[ids[tap.Input]+" "+tap.Host]
					has := ok && !got.After(at)
					for _, rv := range s.Resolved {
						if tap.Input == rv.Answer {
							phoneAt, _ := time.Parse(time.RFC3339Nano, rv.PhoneAt)
							has = has && (rv.Arrives == "before" || (rv.Arrives == "after" && !phoneAt.After(at)))
						}
					}
					if !has {
						t.Errorf("%s tap %d (%s): on input %d's push, which the phone does not have by then", b.Name, n, tap.Source, tap.Input)
					}
					continue
				}
				taps++
				session := s.Agents[s.Inputs[tap.Input].Agent].Session
				found := false
				for _, r := range rows[n] {
					found = found || r == session
				}
				if !found {
					t.Errorf("%s tap %d: a row tap on session %s, which has no row then (rows %v)", b.Name, n, session[:8], rows[n])
				}
				// A row tap opens the row's pane (the inventory row's route).
				if x, ok := expectTaps[n]; ok && !x.Ignored {
					want := paneAt[n][session]
					got := ""
					if x.Pane != nil {
						got = x.Pane.Window
					}
					if want != "" && got != want {
						t.Errorf("%s tap %d: a row tap expects %q (shown %q), the row's pane is %s", b.Name, n, got, x.Shown, want)
					}
				}
			}
		}
		t.Logf("%s: %d row taps, each on a shown row", c.version, taps)
	}
}

// The relay's accept records and steps[].live agree for every accepted push
// to the followed host: `live: older_event` means the Live Activity shows a
// newer input at that step; a turn push without it means the Live Activity
// reached that input (or a newer one) by the end of the step.
func TestGeneratedLiveAgreesWithTheRelay(t *testing.T) {
	for _, c := range []genCorpus{genLessons, genResolvedCorpus} {
		f, err := os.Open(filepath.Join("testdata", "gen", c.version+".jsonl.gz"))
		if err != nil {
			t.Fatal(err)
		}
		r, _ := gzip.NewReader(f)
		raw, _ := io.ReadAll(r)
		f.Close()
		older, took, kept := 0, 0, 0
		for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
			var b traceBundle
			json.Unmarshal(line, &b)
			var s genScenario
			json.Unmarshal(b.Scenario, &s)
			if s.Follow == "" {
				continue
			}
			input := map[string]int{}
			for _, rec := range b.Hook {
				if rec.Layer == "hook" && rec.Step == "input" {
					input[rec.Event] = len(input)
				}
			}
			for _, rec := range b.Hook {
				if rec.Layer != "relay" || rec.Step != "accept" || rec.Data["host"] != s.Follow || rec.Data["duplicate"] == true {
					continue
				}
				j, ok := input[rec.Event]
				if !ok {
					continue
				}
				at, _ := time.Parse(time.RFC3339Nano, rec.At)
				step := 0
				for k, in := range s.Inputs {
					if !in.At.After(at) {
						step = k
					}
				}
				var live *stepLive
				for _, st := range b.Steps {
					if st.Input != nil && *st.Input == step {
						live = st.Live
					}
				}
				if live == nil {
					t.Errorf("%s: no live at step %d", b.Name, step)
					continue
				}
				kind := s.Inputs[j].Kind
				lifecycle := kind == "session_start" || kind == "session_end"
				switch {
				case rec.Data["live"] == "older_event":
					older++
					if live.Shows == nil || *live.Shows <= j {
						t.Errorf("%s: input %d's push came back older_event, but after step %d the Live Activity shows %v", b.Name, j, step, live.Shows)
					}
				case rec.Data["live"] == "kept":
					kept++
					if !lifecycle {
						t.Errorf("%s: input %d's push (%s) came back kept, but only a lifecycle event leaves the Live Activity on another event", b.Name, j, kind)
					}
				case rec.Data["live"] == "took" || !lifecycle:
					took++
					if live.Shows == nil || *live.Shows < j {
						t.Errorf("%s: input %d's push (%s) took the Live Activity, but after step %d it shows %v", b.Name, j, kind, step, live.Shows)
					}
				}
			}
		}
		if c.version == genLessons.version && (older == 0 || kept == 0) {
			t.Errorf("%s: %d older_event, %d kept", c.version, older, kept)
		}
		t.Logf("%s: %d older_event, %d taking and %d kept accepts agree with steps[].live", c.version, older, took, kept)
	}
}

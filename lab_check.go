//go:build !windows

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// The lab's judge (P3, parts 6 and 8). A run becomes a genScenario: its
// sessions and panes (from the Hook's input records and the terminals the lab
// made), the inputs the Hook decided, one pairing the phone follows, and taps
// on every entry point, early and late. The F5 reference model (genModel)
// derives the expected outcome from that alone; genCheck and checkExpect
// compare it with what the phone got. Lab-only checks add what a real run can
// show and a generated one cannot: the agent ran, every input has a reason,
// the panes carry their names, the phone opened every push.

// labTerminal is one mux pane the lab made for an agent.
type labTerminal struct {
	Mux      string `json:"mux"`
	Address  string `json:"address"`
	Name     string `json:"name"`
	Parent   string `json:"parent,omitempty"`
	Exit     *int   `json:"exit,omitempty"`
	TimedOut bool   `json:"timedOut,omitempty"`
}

// labRun is everything one run left behind.
type labRun struct {
	Agent     string
	Scenario  labScenario
	Sandbox   *labSandbox
	Terminals []labTerminal
	Trace     []traceRecord
	Raw       []labRawPayload
	Events    []labRelayEvent
	APNs      []labAPNs
	Started   time.Time
	// Faults the relay and APNs fake were given (part 10): pushes may arrive
	// late, so the Live Activity is judged by event time.
	Faults labFaults
	// Notes are setup facts worth a line in the table (skips, substitutes).
	Notes []string
	// AgySteps: agy's step-status timeline (lab_agy_steps.go).
	AgySteps []labAgyStep
	// AgentVersion: the agent's --version in a real run ("" in a replay).
	AgentVersion string
}

// labCheck is one row of the table.
type labCheck struct {
	Name   string `json:"name"`
	Result string `json:"result"` // PASS, FAIL or SKIP
	Detail string `json:"detail,omitempty"`
}

// labInput is one Hook input the model counts.
type labInput struct {
	record  traceRecord
	event   map[string]any
	decided bool
	reason  string
}

// labInputs pairs each input record with its decision.
func labInputs(recs []traceRecord) []labInput {
	decisions := map[string]traceRecord{}
	for _, r := range recs {
		if r.Layer == "hook" && r.Step == "decision" {
			if _, seen := decisions[r.Event]; !seen {
				decisions[r.Event] = r
			}
		}
	}
	var out []labInput
	for _, r := range recs {
		if r.Layer != "hook" || r.Step != "input" {
			continue
		}
		in := labInput{record: r, reason: r.Reason}
		in.event, _ = r.Data["event"].(map[string]any)
		if d, ok := decisions[r.Event]; ok {
			in.decided = d.Outcome == "ok"
			if d.Reason != "" {
				in.reason = d.Reason
			}
		}
		out = append(out, in)
	}
	return out
}

// labScenarioOf is the run as the F5 model's input.
func labScenarioOf(run *labRun) (genScenario, []string, []string) {
	s := genScenario{Gen: "lab-v1"}
	host := traceHost(run.Sandbox.HostID)
	s.Pairings = []worldPairing{{Profile: run.Sandbox.Profile, Host: host, HostID: run.Sandbox.HostID, Pairing: run.Sandbox.Pairing, Fate: "current"}}
	s.Follow = host
	if run.Sandbox.OldHostID != "" {
		// An old plaintext pairing of the same phone: the app forgot it, the
		// relay still takes it (iter-20261130-pairing-replace).
		s.Pairings = append(s.Pairings, worldPairing{Profile: labOldProfile, Host: traceHost(run.Sandbox.OldHostID), HostID: run.Sandbox.OldHostID,
			Pairing: "plain", Stale: true, Fate: "forgotten"})
	}
	terminals := map[string]labTerminal{}
	for _, t := range run.Terminals {
		terminals[t.Address] = t
	}
	agents := map[string]int{}
	var ids []string
	var problems []string
	for _, in := range labInputs(run.Trace) {
		if !in.decided {
			continue
		}
		session := fmt.Sprint(in.event["session"])
		kind := fmt.Sprint(in.event["kind"])
		if _, known := genCategory[kind]; !known {
			problems = append(problems, fmt.Sprintf("input %s: the model has no category for kind %q", shortTraceID(in.record.Event), kind))
			continue
		}
		a, ok := agents[session]
		if !ok {
			src, _ := in.event["source"].(map[string]any)
			ga := genAgent{Session: session, Project: fmt.Sprint(in.event["project"])}
			ga.Thread, _ = src["thread"].(string)
			if in.event["mux"] == "hc" {
				ga.Address, _ = src["hcAddress"].(string)
				t := terminals[ga.Address]
				ga.Name, ga.Parent = t.Name, t.Parent
			}
			a = len(s.Agents)
			agents[session] = a
			s.Agents = append(s.Agents, ga)
		}
		at, err := time.Parse(time.RFC3339Nano, in.record.At)
		if err != nil {
			problems = append(problems, fmt.Sprintf("input %s: time %q", shortTraceID(in.record.Event), in.record.At))
			continue
		}
		s.Inputs = append(s.Inputs, genInput{At: at, Agent: a, Kind: kind})
		ids = append(ids, in.record.Event)
	}
	s.UserRetired = labUserRetired(run.Trace, ids)
	return s, ids, problems
}

// labUserRetired: each pairing the user retired, after the last decided
// input traced before the retire.
func labUserRetired(recs []traceRecord, ids []string) []genUserRetire {
	input := map[string]int{}
	for k, id := range ids {
		input[id] = k
	}
	var out []genUserRetire
	last := -1
	for _, rec := range recs {
		if k, ok := input[rec.Event]; ok && rec.Step == "input" {
			last = k
		}
		if rec.Reason == "deliver.pairing_retired" && rec.Data["by"] == "user" {
			out = append(out, genUserRetire{Host: fmt.Sprint(rec.Data["host"]), After: last})
		}
	}
	return out
}

// labRunResult is the run in the generator's run shape: per decided input
// its event, the Hook's deliveries (with the push as the phone opened it) and
// what the Live Activity showed after it.
func labRunResult(run *labRun, ids []string, phone labPhone) (genRunResult, []string) {
	r := genRunResult{ids: ids, retired: map[string]int{}}
	var problems []string
	input := map[string]int{}
	for k, id := range ids {
		input[id] = k
	}
	for _, u := range labUserRetired(run.Trace, ids) {
		r.retired[u.Host] = u.After
	}
	old := ""
	if run.Sandbox.OldHostID != "" {
		old = traceHost(run.Sandbox.OldHostID)
	}
	for _, rec := range run.Trace {
		k, ok := input[rec.Event]
		if !ok {
			continue
		}
		switch {
		case rec.Reason == "deliver.pairing_retired":
			r.retired[fmt.Sprint(rec.Data["host"])] = k
		case rec.Layer == "hook" && rec.Step == "deliver" && rec.Data["host"] != nil:
			d := genDelivery{input: k, host: fmt.Sprint(rec.Data["host"]), code: fmt.Sprint(rec.Data["code"]), record: rec}
			hookPush, _ := rec.Data["push"].(map[string]any)
			d.push = hookPush
			if d.code == "accepted" && d.host != old {
				if opened, ok := phone.Pushes[rec.Event]; ok {
					d.push = opened
					if diff := labPushDiff(hookPush, opened); diff != "" {
						problems = append(problems, fmt.Sprintf("input %d: the phone opened a different push than the Hook traced: %s", k, diff))
					}
				} else {
					problems = append(problems, fmt.Sprintf("input %d: the Hook traced an accepted push the relay never got", k))
				}
			}
			r.deliveries = append(r.deliveries, d)
		}
	}
	// The Live Activity after each input: what the relay showed after the
	// newest of this run's events it had taken by then.
	shownAfter := map[string]string{}
	for _, e := range run.Events {
		if e.Status != 202 || e.Body == nil || e.Shown == nil {
			continue
		}
		shownAfter[fmt.Sprint(e.Body["eventId"])] = *e.Shown
	}
	if run.Faults != (labFaults{}) {
		// Pushes may arrive late: each input gets what the relay first took
		// before the next input came in, and what it showed by then.
		var times []int64
		for _, id := range ids {
			for _, rec := range run.Trace {
				if rec.Event == id && rec.Step == "input" {
					at, _ := time.Parse(time.RFC3339Nano, rec.At)
					times = append(times, at.UnixMilli())
					break
				}
			}
		}
		r.arrivals = make([][]int, len(ids))
		r.shown = make([]string, len(ids))
		shown := ""
		for _, e := range run.Events {
			if e.Status != 202 || e.Body == nil {
				continue
			}
			var a struct {
				Duplicate bool `json:"duplicate"`
			}
			json.Unmarshal(e.Answer, &a)
			k, ok := input[fmt.Sprint(e.Body["eventId"])]
			if !ok || a.Duplicate {
				continue
			}
			slot := len(ids) - 1
			for n := range times {
				if n+1 < len(times) && e.At < times[n+1] {
					slot = n
					break
				}
			}
			r.arrivals[slot] = append(r.arrivals[slot], k)
			if e.Shown != nil {
				shown = *e.Shown
			}
			for n := slot; n < len(ids); n++ {
				r.shown[n] = shown
			}
		}
		return r, problems
	}
	shown := ""
	for _, id := range ids {
		if v, ok := shownAfter[id]; ok {
			shown = v
		}
		r.shown = append(r.shown, shown)
	}
	return r, problems
}

// labPushDiff names the first field where two pushes differ (text compared as
// is: the lab keeps the text, it never leaves the machine unredacted).
func labPushDiff(hook, phone map[string]any) string {
	for _, k := range []string{"eventId", "status", "category", "silent"} {
		if fmt.Sprint(hook[k]) != fmt.Sprint(phone[k]) {
			return fmt.Sprintf("%s %v vs %v", k, hook[k], phone[k])
		}
	}
	ha, hl := pushRoute(hook)
	pa, pl := pushRoute(phone)
	if routeText(ha) != routeText(pa) {
		return fmt.Sprintf("alert route %s vs %s", routeText(ha), routeText(pa))
	}
	if routeText(hl) != routeText(pl) {
		return fmt.Sprintf("Live Activity route %s vs %s", routeText(hl), routeText(pl))
	}
	return ""
}

// labJudge runs every check and builds the bundle's scenario and model.
func labJudge(run *labRun) ([]labCheck, genScenario, genModelResult, genRunResult) {
	var checks []labCheck
	row := func(name string, problems []string, skip string) {
		c := labCheck{Name: name, Result: "PASS"}
		switch {
		case skip != "":
			c.Result, c.Detail = "SKIP", skip
		case len(problems) > 0:
			c.Result, c.Detail = "FAIL", problems[0]
			if len(problems) > 1 {
				c.Detail += fmt.Sprintf(" (+%d more)", len(problems)-1)
			}
		}
		checks = append(checks, c)
	}

	// The agent ran and its hooks reached the Hook.
	var ran []string
	for _, t := range run.Terminals {
		switch {
		case t.TimedOut:
			ran = append(ran, fmt.Sprintf("%s %s timed out", t.Mux, t.Address))
		case t.Exit != nil && *t.Exit != 0 && !run.Scenario.AgentMayFail:
			ran = append(ran, fmt.Sprintf("%s %s exited %d", t.Mux, t.Address, *t.Exit))
		}
	}
	if len(run.Raw) == 0 {
		ran = append(ran, "no hook payload reached the sandbox hook")
	}
	row(fmt.Sprintf("agent ran (%d hook payloads)", len(run.Raw)), ran, "")

	// No silent drop (H1): every input is decided, or skipped with a reason.
	inputs := labInputs(run.Trace)
	var silent []string
	skipped := map[string]int{}
	for _, in := range inputs {
		switch {
		case in.decided:
		case in.reason == "":
			silent = append(silent, fmt.Sprintf("input %s (%v) has no decision and no reason", shortTraceID(in.record.Event), in.event["kind"]))
		default:
			skipped[in.reason]++
		}
	}
	if len(inputs) == 0 {
		silent = append(silent, "the Hook traced no input")
	}
	name := fmt.Sprintf("every input decided or has a reason (%d inputs", len(inputs))
	if len(skipped) > 0 {
		var reasons []string
		for r, n := range skipped {
			reasons = append(reasons, fmt.Sprintf("%s×%d", strings.TrimPrefix(r, "decision."), n))
		}
		sort.Strings(reasons)
		name += ", skipped: " + strings.Join(reasons, " ")
	}
	row(name+")", silent, "")

	s, ids, modelProblems := labScenarioOf(run)
	s.Taps = labTaps(s)
	var resolvedRows []labCheck
	if run.Scenario.AnswerOnHost != "" {
		resolvedRows = labResolved(run, &s, ids)
	}
	m := genModel(s)
	if len(s.Resolved) > 0 {
		m.expect.Resolved = genResolvedExpect(s, m.expect)
	}
	phone := labPhoneOf(run.Sandbox, run.Events, run.APNs)
	res, runProblems := labRunResult(run, ids, phone)
	if run.Faults != (labFaults{}) && s.Follow != "" {
		m.expect.LiveActivity = genLiveByEventTime(s, res.arrivals)
	}

	// expect.relay = accepted: every push the Hook sent, the relay took.
	var refused []string
	refusals := map[string][]string{}
	sent := 0
	for _, e := range run.Events {
		sent++
		if e.Status == 202 {
			continue
		}
		var a struct {
			Error  string `json:"error"`
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(e.Answer, &a)
		why := fmt.Sprintf("%d %s", e.Status, a.Error)
		if a.Reason != "" {
			why += " " + a.Reason
		}
		cat, _ := e.Body["category"].(string)
		if cat == "" {
			cat = "sealed"
		}
		if refusals[why] == nil {
			refused = append(refused, why)
		}
		refusals[why] = append(refusals[why], cat)
	}
	for i, k := range refused {
		refused[i] = fmt.Sprintf("relay answered %s to %d of them: %s", k, len(refusals[k]), strings.Join(refusals[k], " "))
	}
	if run.Faults.Events5xx > 0 {
		// The 5xx answers are the fault itself; the Hook must retry them.
		var kept []string
		for _, r := range refused {
			if !strings.Contains(r, " 503 ") {
				kept = append(kept, r)
			}
		}
		refused = kept
	}
	row(fmt.Sprintf("the relay accepted every push (%d sent)", sent), refused, "")

	// The scenario's own needs: the categories it exists for.
	var need []string
	got := map[string]int{}
	for _, id := range phone.Order {
		got[pushString(phone.Pushes[id], "category")]++
	}
	for _, c := range run.Scenario.Need {
		if got[c] == 0 {
			need = append(need, fmt.Sprintf("no %s push reached the phone", c))
		}
	}
	for _, c := range run.Scenario.Forbid {
		if got[c] > 0 {
			need = append(need, fmt.Sprintf("%d %s push(es) reached the phone", got[c], c))
		}
	}
	var cats []string
	for _, id := range phone.Order {
		cats = append(cats, pushString(phone.Pushes[id], "category"))
	}
	row("scenario pushes: "+labShort(strings.Join(cats, " "), 70), need, "")
	if run.Agent == "agy" {
		labAgyRows(run, phone, row)
	}

	// Sessions and panes: how many sessions, and which pane each runs in.
	var sessions []string
	panes := map[string]bool{}
	for _, a := range s.Agents {
		if a.Address != "" {
			panes[a.Address] = true
		}
		sessions = append(sessions, a.Session)
	}
	var rows []string
	if want := run.Scenario.Sessions; want > 0 && len(s.Agents) != want {
		rows = append(rows, fmt.Sprintf("%d sessions, want %d", len(s.Agents), want))
	}
	if run.Scenario.SamePane && len(panes) != 1 {
		rows = append(rows, fmt.Sprintf("the sessions ran in %d panes, want one", len(panes)))
	}
	for _, a := range s.Agents {
		if a.Address == "" {
			rows = append(rows, fmt.Sprintf("session %s has no pane", shortTraceID(a.Session)))
		}
	}
	row(fmt.Sprintf("one row per session (%d sessions, %d panes)", len(s.Agents), len(panes)), rows, "")

	// The F5 oracle, by kind of finding.
	buckets := map[string][]string{}
	order := []string{fmt.Sprintf("D11: every push has a route (%d pushes)", len(phone.Order)), "one pane per session", "pushes match the model (input, host, category, route)",
		"taps open the pane (notification, Live Activity, row; early and late)", "lifecycle events never take the Live Activity", "no pairing retired"}
	for _, p := range genCheck(s, m, res) {
		switch {
		case strings.Contains(p, "D11") || strings.Contains(p, "route names event") || strings.Contains(p, "route derives session") || strings.Contains(p, "Live Activity pane"):
			buckets[order[0]] = append(buckets[order[0]], p)
		case strings.Contains(p, "names pane"):
			buckets[order[1]] = append(buckets[order[1]], p)
		case strings.HasPrefix(p, "tap on push"):
			buckets[order[3]] = append(buckets[order[3]], p)
		case strings.Contains(p, "the Live Activity shows"):
			buckets[order[4]] = append(buckets[order[4]], p)
		case strings.Contains(p, "retired"):
			buckets[order[5]] = append(buckets[order[5]], p)
		default:
			buckets[order[2]] = append(buckets[order[2]], p)
		}
	}
	buckets[order[2]] = append(append(modelProblems, runProblems...), buckets[order[2]]...)
	for _, name := range order {
		row(name, buckets[name], "")
	}
	if run.Sandbox.OldHostID != "" {
		row("one notification per event after the user retires the old pairing", labOldPairingCheck(run), "")
	}

	// The pane is named: every route carries the terminal's own name, as its
	// session (the pane's label) when it has one, and as its title. Codex's
	// title is its own thread title when it has one (hc_context: the Hook
	// prefers it), so a codex route only needs a title.
	var named []string
	names := map[string]string{}
	for _, t := range run.Terminals {
		names[t.Mux+" "+t.Address] = t.Name
	}
	for _, id := range phone.Order {
		alert, live := pushRoute(phone.Pushes[id])
		for which, r := range map[string]map[string]any{"alert": alert, "Live Activity": live} {
			if r == nil {
				continue
			}
			want, ok := names[routeText(r)]
			title, _ := r["title"].(string)
			session, hasSession := r["session"].(string)
			switch {
			case !ok:
				named = append(named, fmt.Sprintf("%s %s: %s route names pane %s, not one the lab made", pushString(phone.Pushes[id], "category"), shortTraceID(id), which, routeText(r)))
			case hasSession && session != want:
				named = append(named, fmt.Sprintf("%s %s: %s route session %q, the pane is %q", pushString(phone.Pushes[id], "category"), shortTraceID(id), which, session, want))
			case run.Agent == "codex" && title != "":
			case title != want:
				named = append(named, fmt.Sprintf("%s %s: %s route title %q, the pane is %q", pushString(phone.Pushes[id], "category"), shortTraceID(id), which, title, want))
			}
		}
	}
	sort.Strings(named)
	row("the pane is named", named, "")

	// What the phone itself saw: hosts it knows, envelopes it opens, alerts
	// for every accepted event, and a Live Activity that names known events.
	phoneProblems := append([]string{}, phone.Problems...)
	for _, u := range phone.Live {
		if u.EventID != "" {
			if _, ok := phone.Pushes[u.EventID]; !ok {
				phoneProblems = append(phoneProblems, fmt.Sprintf("Live Activity update %d shows event %s, which the relay never accepted", u.Seq, shortTraceID(u.EventID)))
			}
		}
	}
	checks = append(checks, resolvedRows...)
	row(fmt.Sprintf("the phone knows the host and opens every push (%d alerts, %d Live Activity updates)", len(phone.Alerts), len(phone.Live)), phoneProblems, "")
	return checks, s, m, res
}

func labShort(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// labTable prints the checks, one row each.
func labTable(w io.Writer, title string, checks []labCheck) bool {
	ok := true
	width := 0
	for _, c := range checks {
		width = max(width, len([]rune(c.Name)))
	}
	fmt.Fprintf(w, "\n%s\n", title)
	fmt.Fprintf(w, "%-4s  %-*s  %s\n", "", width, "check", "detail")
	for _, c := range checks {
		if c.Result == "FAIL" {
			ok = false
		}
		fmt.Fprintf(w, "%-4s  %-*s  %s\n", c.Result, width, c.Name, c.Detail)
	}
	if ok {
		fmt.Fprintln(w, "PASS")
	} else {
		fmt.Fprintln(w, "FAIL")
	}
	return ok
}

// labResolved (B9): the ask the lab answered in the pane, the newer event
// the answer made for that session (the report per agent: does the Hook send
// one?), and whether the Live Activity moved on. It adds the scenario's
// resolved ask and the taps on the old ask's push after the answer, from
// every entry point, right after it and late.
func labResolved(run *labRun, s *genScenario, ids []string) []labCheck {
	ask := -1
	for k, in := range s.Inputs {
		if in.Kind == run.Scenario.AnswerOnHost {
			ask = k
			break
		}
	}
	newer := labCheck{Name: "the answer on the host made a newer event for the session", Result: "FAIL"}
	moved := labCheck{Name: "the Live Activity moved on from the ask", Result: "PASS"}
	if ask < 0 {
		newer.Detail = "no " + run.Scenario.AnswerOnHost + " input"
		return []labCheck{newer}
	}
	answer := -1
	for k := ask + 1; k < len(s.Inputs); k++ {
		if s.Inputs[k].Agent == s.Inputs[ask].Agent {
			answer = k
			break
		}
	}
	// The turn's end: the session's stop after the answer.
	end := -1
	for k := answer + 1; answer >= 0 && k < len(s.Inputs); k++ {
		if s.Inputs[k].Agent == s.Inputs[ask].Agent && s.Inputs[k].Kind == "stop" {
			end = k
			break
		}
	}
	switch {
	case answer < 0:
		newer.Detail = fmt.Sprintf("%s: no event for the session after the %s (the phone keeps \"Needs you\" until a read)", run.Agent, s.Inputs[ask].Kind)
	case s.Inputs[answer].Kind == "stop":
		// The turn's end is not the answer: in a long turn the phone would
		// show "Needs you" until then.
		newer.Detail = fmt.Sprintf("%s: the first newer event is the turn's stop, %.1f s after the %s: nothing came from the answer itself", run.Agent, s.Inputs[answer].At.Sub(s.Inputs[ask].At).Seconds(), s.Inputs[ask].Kind)
	case end >= 0 && s.Inputs[end].At.Sub(s.Inputs[answer].At) < 10*time.Second:
		newer.Detail = fmt.Sprintf("the turn ended %.1f s after the newer event: too short to tell it from the turn's end", s.Inputs[end].At.Sub(s.Inputs[answer].At).Seconds())
	default:
		newer.Result = "PASS"
		newer.Name += fmt.Sprintf(": %s (%s), %.1f s after the %s", genCategory[s.Inputs[answer].Kind], s.Inputs[answer].Kind, s.Inputs[answer].At.Sub(s.Inputs[ask].At).Seconds(), s.Inputs[ask].Kind)
		if end >= 0 {
			newer.Name += fmt.Sprintf("; the turn ended %.0f s later", s.Inputs[end].At.Sub(s.Inputs[answer].At).Seconds())
		}
	}
	// The relay's Live Activity at the end of the run.
	shown := ""
	for _, e := range run.Events {
		if e.Status == 202 && e.Shown != nil {
			shown = *e.Shown
		}
	}
	if shown != "" && shown == ids[ask] {
		moved.Result, moved.Detail = "FAIL", "it still shows the "+s.Inputs[ask].Kind
	}
	if answer < 0 {
		return []labCheck{newer, moved}
	}
	rv := genResolved{Ask: ask, Answer: answer, Arrives: "before"}
	m := genModel(*s)
	after := s.Inputs[answer].At.Add(2 * time.Second)
	if answer+1 < len(s.Inputs) && !after.Before(s.Inputs[answer+1].At) {
		after = s.Inputs[answer].At.Add(s.Inputs[answer+1].At.Sub(s.Inputs[answer].At) / 2).Truncate(time.Millisecond)
	}
	last := s.Inputs[len(s.Inputs)-1].At
	sources := []string{"notification", "row"}
	if m.shows[ask] == ask {
		sources = append(sources, "live_activity")
	}
	for n, source := range sources {
		for _, at := range []time.Time{after.Add(time.Duration(n) * 100 * time.Millisecond), last.Add(time.Duration(30+n) * time.Second)} {
			s.Taps = append(s.Taps, bundleTap{At: traceAt(at), Source: source, Host: genTapHostFor(*s, source), Input: ask})
		}
	}
	sort.SliceStable(s.Taps, func(a, b int) bool {
		x, _ := time.Parse(time.RFC3339Nano, s.Taps[a].At)
		y, _ := time.Parse(time.RFC3339Nano, s.Taps[b].At)
		return x.Before(y)
	})
	s.Resolved = []genResolved{rv}
	s.Taps = genRowTapsWithRows(*s, s.Taps)
	return []labCheck{newer, moved}
}

// labOldPairingCheck (iter-20261130-pairing-replace): before the user's
// retire the old pairing of the same phone got the events too (the duplicate
// the scenario is about); after it, nothing reaches it and every event makes
// one alert.
func labOldPairingCheck(run *labRun) []string {
	var problems []string
	var retired time.Time
	for _, rec := range run.Trace {
		if rec.Reason == "deliver.pairing_retired" && rec.Data["by"] == "user" && rec.Data["host"] == traceHost(run.Sandbox.OldHostID) {
			retired, _ = time.Parse(time.RFC3339Nano, rec.At)
		}
		if rec.Reason == "deliver.pairing_retired" && rec.Data["by"] != "user" {
			problems = append(problems, "the Hook retired a pairing by itself")
		}
	}
	if retired.IsZero() {
		return append(problems, "no deliver.pairing_retired by the user for the old pairing")
	}
	cut := retired.UnixMilli()
	before, after := 0, 0
	for _, e := range run.Events {
		if e.Host != run.Sandbox.OldHostID || e.Status != 202 {
			continue
		}
		if e.At < cut {
			before++
		} else {
			after++
		}
	}
	if before == 0 {
		problems = append(problems, "the old pairing got nothing before the retire: no duplicate to remove")
	}
	if after > 0 {
		problems = append(problems, fmt.Sprintf("the relay took %d events for the old pairing after the retire", after))
	}
	alerts := map[string]int{}
	n := 0
	for _, a := range run.APNs {
		if a.Failed || a.Kind != "alert" || a.At < cut {
			continue
		}
		sh, _ := a.Body["shinphony"].(map[string]any)
		id, _ := sh["eventId"].(string)
		alerts[id]++
		n++
	}
	for id, c := range alerts {
		if c > 1 {
			problems = append(problems, fmt.Sprintf("event %s: %d alerts after the retire, want 1", shortTraceID(id), c))
		}
	}
	if n == 0 {
		problems = append(problems, "no alert after the retire")
	}
	return problems
}

package main

import "fmt"

// traceExpect is a bundle's required outcome (trace-v1.md, expect). The Hook
// checks relay, pushes, rules and taps; rows and shown belong to the App.
type traceExpect struct {
	Fixed  string           `json:"fixed,omitempty"`
	Relay  string           `json:"relay,omitempty"`
	Pushes []expectPush     `json:"pushes,omitempty"`
	Rules  []string         `json:"rules,omitempty"`
	Taps   []expectTap      `json:"taps,omitempty"`
	Rows   []map[string]any `json:"rows,omitempty"`
	Shown  []map[string]any `json:"shown,omitempty"`
	// Generated bundles (testdata/gen, F5): what the followed host's Live
	// Activity shows after each input, the pairings the Hook retires, and the
	// panes the App must list as agents.
	LiveActivity []expectLive    `json:"liveActivity,omitempty"`
	Retired      []expectRetired `json:"retired,omitempty"`
	Kinds        []expectKind    `json:"kinds,omitempty"`
	// Resolved (gen-resolved-v1, B9): taps on an ask the user already
	// answered on the host.
	Resolved []expectResolved `json:"resolved,omitempty"`
	// App only: "taps" = the bundle's app records are a phone export; replay
	// uses them for the taps and does not compare the trace.
	AppTrace string `json:"appTrace,omitempty"`
}

// expectLive: after input `input`, the Live Activity shows the push of input
// `shows` (null: nothing yet), whose session is `session`.
type expectLive struct {
	Input   int    `json:"input"`
	Shows   *int   `json:"shows"`
	Session string `json:"session,omitempty"`
}

// expectResolved: tap `tap` is on the push of ask `ask`, which the user
// answered on the host at input `answer`. The tap navigates to `pane` (nil: the
// host's session list); right after it, the session's row shows `row`, the
// state of the newest event (by event time) of that session the phone knows
// then (pushes, and a scheduled read before the tap); after the read the tap
// triggers, `rowAfterRead`. A tap never sets the row (B9).
type expectResolved struct {
	Tap     int         `json:"tap"`
	Ask     int         `json:"ask"`
	Answer  int         `json:"answer"`
	Arrives string      `json:"arrives"`
	Session string      `json:"session"`
	Pane    *expectPane `json:"pane"`
	// Row: right after the tap lands, before the read it triggers;
	// RowAfterRead: once that read is applied.
	Row          string `json:"row"`
	RowAfterRead string `json:"rowAfterRead"`
	// Ignored: the tap is from a pairing the phone does not have; the App
	// drops it (no landing, no read): row stays, pane null.
	Ignored bool `json:"ignored,omitempty"`
}

// expectRetired: the Hook retires pairing `host` at input `input`.
type expectRetired struct {
	Host  string `json:"host"`
	Input int    `json:"input"`
}

type expectKind struct {
	Multiplexer string `json:"multiplexer"`
	Window      string `json:"window"`
	Kind        string `json:"kind"`
}

type expectPane struct {
	Multiplexer string `json:"multiplexer"`
	Window      string `json:"window"`
	Title       string `json:"title,omitempty"`
}

type expectPush struct {
	// Generated bundles name the input, the pairing's host and the session.
	Input    *int        `json:"input,omitempty"`
	Host     string      `json:"host,omitempty"`
	Session  string      `json:"session,omitempty"`
	Category string      `json:"category"`
	Route    *expectPane `json:"route"`
}

// expectTap: tapping push `push` opens `pane`. A generated bundle names its
// tap (`tap`, index into the bundle's taps) and may instead expect the list
// with a note (`shown`), or an ignored tap that revokes the unknown host.
type expectTap struct {
	Tap     *int        `json:"tap,omitempty"`
	Push    int         `json:"push"`
	Pane    *expectPane `json:"pane,omitempty"`
	Shown   string      `json:"shown,omitempty"`
	Ignored bool        `json:"ignored,omitempty"`
	Revoke  bool        `json:"revoke,omitempty"`
}

// deliveredPush is one push to the phone as replay saw it: the push in the
// fixture shape (deliver data.push) and the relay's verdict.
type deliveredPush struct {
	Push     map[string]any
	Accepted bool
	Refusal  string
	// Mux is the multiplexer the agent reported for this event (hc, tmux or "").
	Mux string
}

func pushRoute(p map[string]any) (alert, live map[string]any) {
	if d, ok := p["details"].(map[string]any); ok {
		alert, _ = d["route"].(map[string]any)
	}
	live, _ = p["liveActivityRoute"].(map[string]any)
	return alert, live
}

func pushString(m map[string]any, keys ...string) string {
	for _, k := range keys[:len(keys)-1] {
		m, _ = m[k].(map[string]any)
	}
	s, _ := m[keys[len(keys)-1]].(string)
	return s
}

func routeText(r map[string]any) string {
	if r == nil {
		return "none"
	}
	return fmt.Sprint(r["multiplexer"], " ", r["window"])
}

func paneMatches(route map[string]any, want expectPane) bool {
	return route != nil && route["multiplexer"] == want.Multiplexer && route["window"] == want.Window &&
		(want.Title == "" || route["title"] == want.Title)
}

// checkExpect is the reference checker: every failure as a sentence.
func checkExpect(x *traceExpect, pushes []deliveredPush) []string {
	var out []string
	fail := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	if x.Relay == "accepted" {
		for n, p := range pushes {
			if !p.Accepted {
				fail("push %d (%s): relay refused it: %s", n, pushString(p.Push, "category"), p.Refusal)
			}
		}
	}
	if x.Pushes != nil {
		if len(pushes) != len(x.Pushes) {
			fail("%d pushes, want %d", len(pushes), len(x.Pushes))
		}
		for n := 0; n < min(len(pushes), len(x.Pushes)); n++ {
			got, want := pushes[n].Push, x.Pushes[n]
			if c := pushString(got, "category"); c != want.Category {
				fail("push %d: category %s, want %s", n, c, want.Category)
			}
			alert, _ := pushRoute(got)
			switch {
			case want.Route == nil && alert != nil:
				fail("push %d (%s): route %s, want none", n, want.Category, routeText(alert))
			case want.Route != nil && !paneMatches(alert, *want.Route):
				fail("push %d (%s): route %s, want %s %s", n, want.Category, routeText(alert), want.Route.Multiplexer, want.Route.Window)
			}
		}
	}
	for _, rule := range x.Rules {
		switch rule {
		case "d11":
			for n, p := range pushes {
				// D11: any agent in hc or Rex has a route on every push, in tmux on questions.
				if !(p.Mux == "hc" || p.Mux == "rex" || (p.Mux == "tmux" && pushString(p.Push, "category") == "question")) {
					continue
				}
				if n < len(x.Pushes) && x.Pushes[n].Input != nil && x.Pushes[n].Route == nil {
					// A generated push whose route the scenario lost (the
					// capture failed, as in lab finding B): it goes without one.
					continue
				}
				alert, live := pushRoute(p.Push)
				mux := p.Mux
				if alert == nil || live == nil {
					fail("push %d (%s): D11 needs a route in the alert and the Live Activity (alert %v, Live Activity %v)", n, pushString(p.Push, "category"), alert != nil, live != nil)
					continue
				}
				if alert["route"] != p.Push["eventId"] {
					fail("push %d: route names event %v, not its own %v", n, alert["route"], p.Push["eventId"])
				}
				if alert["multiplexer"] != mux || alert["window"] != live["window"] || live["multiplexer"] != mux {
					fail("push %d: Live Activity pane %v %v, alert pane %v %v", n, live["multiplexer"], live["window"], mux, alert["window"])
				}
				session := pushString(p.Push, "details", "session")
				for _, r := range []map[string]any{alert, live} {
					agent, _ := r["agent"].(string)
					thread, _ := r["thread"].(string)
					if sessionKey(agent, thread) != session {
						fail("push %d: route derives session %s, details.session %s", n, sessionKey(agent, thread), session)
					}
				}
			}
		case "one_pane_per_session":
			panes := map[string]string{}
			for n, p := range pushes {
				alert, _ := pushRoute(p.Push)
				if alert == nil {
					continue
				}
				session := pushString(p.Push, "details", "session")
				pane := fmt.Sprint(alert["multiplexer"], " ", alert["window"])
				if was, ok := panes[session]; ok && was != pane {
					fail("push %d: session %s names pane %s, earlier %s", n, session, pane, was)
				}
				panes[session] = pane
			}
		default:
			fail("unknown rule %q", rule)
		}
	}
	for _, tap := range x.Taps {
		if tap.Pane == nil {
			continue // the App's half: a list with a note, or an ignored tap
		}
		if tap.Push < 0 || tap.Push >= len(pushes) {
			fail("tap on push %d: only %d pushes", tap.Push, len(pushes))
			continue
		}
		alert, live := pushRoute(pushes[tap.Push].Push)
		if !paneMatches(alert, *tap.Pane) || !paneMatches(live, expectPane{Multiplexer: tap.Pane.Multiplexer, Window: tap.Pane.Window}) {
			fail("tap on push %d opens %s / Live Activity %s, want %s %s", tap.Push, routeText(alert), routeText(live), tap.Pane.Multiplexer, tap.Pane.Window)
		}
	}
	return out
}

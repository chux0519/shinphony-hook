package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// traceBundle is the exported window (trace-v1.md, Bundle).
type traceBundle struct {
	V       int           `json:"v"`
	Name    string        `json:"name,omitempty"`
	Note    string        `json:"note,omitempty"`
	Created string        `json:"created"`
	Window  traceWindow   `json:"window"`
	Pairing string        `json:"pairing,omitempty"`
	World   *traceWorld   `json:"world,omitempty"`
	Hook    []traceRecord `json:"hook"`
	App     []traceRecord `json:"app"`
	// Generated bundles (testdata/gen, F5): the seed, the generator's input
	// (enough to replay the bundle again) and the phone's taps.
	Seed     int64           `json:"seed,omitempty"`
	Scenario json.RawMessage `json:"scenario,omitempty"`
	Taps     []bundleTap     `json:"taps,omitempty"`
	// Steps (gen-lessons-v1 on): what the App reads at each step, as the Hook
	// and the relay produced it, so an App harness never re-derives it.
	Steps  []bundleStep `json:"steps,omitempty"`
	Expect *traceExpect `json:"expect,omitempty"`
}

// bundleStep is one moment the App reads: after input `input` (the relay's
// session rows for the followed host, and the Hook's inventory), or at row tap
// `tap` (the Hook's inventory at the tap's time).
type bundleStep struct {
	Input *int   `json:"input,omitempty"`
	Tap   *int   `json:"tap,omitempty"`
	At    string `json:"at"`
	// Read (gen-resolved-v1): the App reads the Hook's inventory here:
	// "scheduled" (scenario.resolved[].read), "tap" (the read a tap on an
	// answered ask triggers, applied after the tap lands) or "row" (a row
	// tap). The App reads only at steps that say so.
	Read string `json:"read,omitempty"`
	// Sessions: the followed host's session_states rows (session -> state,
	// ended rows left out) after the input; absent when no host is followed.
	Sessions *map[string]string `json:"sessions,omitempty"`
	// Inventory is the H1 inventory exactly as the Hook serves it then.
	Inventory *inventory `json:"inventory,omitempty"`
	// Kinds and Rows are the model's expectation at this step (the same
	// model as expect): every pane of the world as agent or shell, and the
	// sessions that have a row (an agent pane whose occupant the phone's
	// host was told about). The Hook checks its inventory against them.
	Kinds []expectKind `json:"kinds,omitempty"`
	Rows  []string     `json:"rows,omitempty"`
	// Live: the followed host's Live Activity at this step, after the
	// step's deliveries, from the same model as expect.liveActivity (and
	// checked against the relay's live_activities row). Absent: no host
	// followed.
	Live *stepLive `json:"live,omitempty"`
}

// stepLive: the Live Activity shows the push of input `shows` (null:
// nothing), event `event`, of `session` ("" when the relay knows no session:
// a private pairing without lines), with that push's category and state.
type stepLive struct {
	Shows    *int   `json:"shows"`
	Event    string `json:"event,omitempty"`
	Session  string `json:"session,omitempty"`
	Category string `json:"category,omitempty"`
	State    string `json:"state,omitempty"`
}

// bundleTap is one tap of a generated bundle: at `at`, on the push of input
// `input` (event `event`) from pairing `host`, from a notification, the Live
// Activity or a Home row.
type bundleTap struct {
	At     string `json:"at"`
	Source string `json:"source"`
	Host   string `json:"host"`
	Input  int    `json:"input"`
	Event  string `json:"event,omitempty"`
	// Cold (gen-resolved-v1): the tap launches the App from scratch.
	Cold bool `json:"cold,omitempty"`
}

// worldPairing is one pairing file of a generated world: `host` is
// traceHost(hostId); `fate` is current, gone (the relay answers 401) or
// forgotten (the relay still delivers, the app has no such server).
type worldPairing struct {
	Profile string `json:"profile"`
	Host    string `json:"host"`
	HostID  string `json:"hostId"`
	Pairing string `json:"pairing"`
	Stale   bool   `json:"stale"`
	Fate    string `json:"fate"`
}

// worldApp is the phone: the hosts it has servers for, and the host its Live
// Activity follows.
type worldApp struct {
	Hosts        []string `json:"hosts"`
	LiveActivity string   `json:"liveActivity,omitempty"`
}

type traceWindow struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type traceWorld struct {
	Hc       *traceWorldHc   `json:"hc,omitempty"`
	Tmux     *traceWorldTmux `json:"tmux,omitempty"`
	Pairings []worldPairing  `json:"pairings,omitempty"`
	App      *worldApp       `json:"app,omitempty"`
}

type traceWorldHc struct {
	Terminals []traceWorldTerminal `json:"terminals"`
}

type traceWorldTerminal struct {
	Address   string `json:"address"`
	Name      string `json:"name,omitempty"`
	Where     string `json:"where,omitempty"`
	CreatedMS int64  `json:"createdMs,omitempty"`
	Parent    string `json:"parent,omitempty"`
}

type traceWorldTmux struct {
	Session string `json:"session,omitempty"`
	Window  string `json:"window,omitempty"`
}

// readTraceRing reads the ring file without writing anything.
func readTraceRing(dir string) ([]traceRecord, error) {
	f, err := os.Open(filepath.Join(dir, traceFileName))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("trace_unavailable")
	}
	defer f.Close()
	lines, _ := readTraceLines(f)
	out := make([]traceRecord, 0, len(lines))
	for _, l := range lines {
		var r traceRecord
		if json.Unmarshal(l, &r) == nil && r.V == 1 {
			out = append(out, r)
		}
	}
	return out, nil
}

// traceCLI is `trace [--event ID | --last N] [--json]` and
// `trace --export [--since 30m] [--include-text]`. Both only read.
func traceCLI(dir string, args []string, out io.Writer, now time.Time) error {
	fs := flag.NewFlagSet("trace", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	event := fs.String("event", "", "records of one event")
	last := fs.Int("last", 0, "records of the last N events")
	asJSON := fs.Bool("json", false, "one JSON record per line")
	export := fs.Bool("export", false, "write a bundle")
	since := fs.Duration("since", 30*time.Minute, "export window")
	includeText := fs.Bool("include-text", false, "keep prompt and reply text")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *last < 0 || *since <= 0 {
		return errors.New("usage: " + commandName + " trace [--event ID | --last N] [--json] | trace --export [--since 30m] [--include-text]")
	}
	recs, err := readTraceRing(dir)
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	red := traceRedaction{home: home, includeText: *includeText}
	if *export {
		b := exportBundle(recs, now.Add(-*since), now, red)
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(b)
	}
	recs = selectTrace(recs, *event, *last)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for _, r := range recs {
		r = red.record(r)
		if *asJSON {
			if err = enc.Encode(r); err != nil {
				return err
			}
			continue
		}
		line := fmt.Sprintf("%s  %-5s %-10s %-6s %s", r.At, r.Layer, r.Step, r.Outcome, shortTraceID(r.Event))
		if r.Reason != "" {
			line += "  " + r.Reason
		}
		fmt.Fprintln(out, line)
	}
	return nil
}

func shortTraceID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// selectTrace keeps one event, or the last N events (by first appearance);
// with neither, the last 20 events.
func selectTrace(recs []traceRecord, event string, last int) []traceRecord {
	if event != "" {
		var out []traceRecord
		for _, r := range recs {
			if r.Event == event || (len(event) >= 8 && strings.HasPrefix(r.Event, event)) {
				out = append(out, r)
			}
		}
		return out
	}
	if last == 0 {
		last = 20
	}
	var order []string
	seen := map[string]bool{}
	for i := len(recs) - 1; i >= 0 && len(order) < last; i-- {
		if !seen[recs[i].Event] {
			seen[recs[i].Event] = true
			order = append(order, recs[i].Event)
		}
	}
	var out []traceRecord
	for _, r := range recs {
		if seen[r.Event] {
			out = append(out, r)
		}
	}
	return out
}

// exportBundle redacts the records of the window into a bundle. The world is
// what the route records saw, so the bundle replays without the machine.
func exportBundle(recs []traceRecord, from, to time.Time, red traceRedaction) traceBundle {
	b := traceBundle{V: 1, Created: traceAt(to), Window: traceWindow{From: traceAt(from), To: traceAt(to)}, Hook: []traceRecord{}, App: []traceRecord{}}
	for _, r := range recs {
		at, err := time.Parse(time.RFC3339Nano, r.At)
		if err != nil || at.Before(from) || at.After(to) {
			continue
		}
		b.Hook = append(b.Hook, red.record(r))
	}
	sort.SliceStable(b.Hook, func(i, j int) bool { return b.Hook[i].At < b.Hook[j].At })
	b.World = worldFromRecords(b.Hook)
	for _, r := range b.Hook {
		if r.Step == "deliver" && r.Data != nil {
			if p, ok := r.Data["pairing"].(string); ok && b.Pairing == "" {
				b.Pairing = p
			}
		}
	}
	return b
}

func worldFromRecords(recs []traceRecord) *traceWorld {
	w := &traceWorld{}
	seen := map[string]bool{}
	var parents []traceWorldTerminal
	for _, r := range recs {
		if r.Layer != "hook" || r.Step != "route" || r.Outcome != "ok" || r.Data == nil || r.Reason != "" {
			continue
		}
		str := func(k string) string { s, _ := r.Data[k].(string); return s }
		switch str("multiplexer") {
		case "hc":
			address := str("window")
			if address == "" || seen[address] {
				continue
			}
			seen[address] = true
			t := traceWorldTerminal{Address: address}
			if label := str("session"); label != address {
				t.Name = label
			}
			if space := str("space"); space != "" {
				t.Where = space + " / tab"
			}
			if hc, ok := r.Data["hc"].(map[string]any); ok {
				if ms, ok := hc["createdMs"].(float64); ok {
					t.CreatedMS = int64(ms)
				}
			}
			if parent := str("parent"); parent != "" {
				t.Parent = parent
				if !seen[parent] {
					seen[parent] = true
					// The parent's own name is the title the route recorded for it.
					parents = append(parents, traceWorldTerminal{Address: parent, Name: str("parentTitle")})
				}
			}
			if w.Hc == nil {
				w.Hc = &traceWorldHc{}
			}
			w.Hc.Terminals = append(w.Hc.Terminals, t)
		case "tmux":
			if w.Tmux == nil {
				w.Tmux = &traceWorldTmux{Session: str("session"), Window: str("window")}
			}
		}
	}
	if w.Hc != nil {
		w.Hc.Terminals = append(w.Hc.Terminals, parents...)
	}
	if w.Hc == nil && w.Tmux == nil {
		return nil
	}
	return w
}

//go:build !windows

package main

import (
	"strings"
	"testing"
	"time"
)

// The pairing-replace row fails when the old pairing still gets events after
// the user's retire, when there was no duplicate to remove, and when an event
// alerts twice; it passes on the run the lab is for.
func TestLabOldPairingCheck(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	sb := &labSandbox{HostID: "lab-x", OldHostID: "lab-x-old"}
	retire := traceRecord{V: 1, At: traceAt(t0), Layer: "hook", Event: "in-0123456789abcdef", Step: "deliver", Outcome: "skip",
		Reason: "deliver.pairing_retired", Data: map[string]any{"host": traceHost("lab-x-old"), "code": "pairing_retired", "by": "user"}}
	ms := func(d time.Duration) int64 { return t0.Add(d).UnixMilli() }
	alert := func(d time.Duration, id, host string) labAPNs {
		return labAPNs{At: ms(d), Kind: "alert", Body: map[string]any{"shinphony": map[string]any{"eventId": id, "hostId": host}}}
	}
	good := &labRun{Sandbox: sb, Trace: []traceRecord{retire},
		Events: []labRelayEvent{{At: ms(-time.Minute), Host: "lab-x", Status: 202}, {At: ms(-time.Minute), Host: "lab-x-old", Status: 202}, {At: ms(time.Minute), Host: "lab-x", Status: 202}},
		APNs:   []labAPNs{alert(-time.Minute, "a", "lab-x"), alert(-time.Minute, "a", "lab-x-old"), alert(time.Minute, "b", "lab-x")}}
	if p := labOldPairingCheck(good); len(p) != 0 {
		t.Fatal(p)
	}
	for name, c := range map[string]struct {
		run  labRun
		want string
	}{
		"sent after":   {labRun{Sandbox: sb, Trace: good.Trace, Events: append(good.Events, labRelayEvent{At: ms(2 * time.Minute), Host: "lab-x-old", Status: 202}), APNs: good.APNs}, "after the retire"},
		"no duplicate": {labRun{Sandbox: sb, Trace: good.Trace, Events: good.Events[2:], APNs: good.APNs}, "no duplicate"},
		"twice":        {labRun{Sandbox: sb, Trace: good.Trace, Events: good.Events, APNs: append(good.APNs, alert(time.Minute, "b", "lab-x-old"))}, "2 alerts"},
		"no retire":    {labRun{Sandbox: sb, Events: good.Events, APNs: good.APNs}, "no deliver.pairing_retired"},
	} {
		p := labOldPairingCheck(&c.run)
		if len(p) == 0 || !strings.Contains(strings.Join(p, ";"), c.want) {
			t.Errorf("%s: %v", name, p)
		}
	}
}

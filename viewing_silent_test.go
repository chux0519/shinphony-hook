package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// iter-20261121-viewing-stale F1: viewing a pane on the phone suppresses only
// the banner. Every event of the viewed pane still reaches the phone, a banner
// one as silent, so the state, the Live Activity and B10 clearing keep working.
func TestViewingDowngradesBannerAndKeepsSilent(t *testing.T) {
	q := testQueue(t)
	q.trace = newMemoryTrace()
	now := time.Now()
	target := &hcTarget{CoreID: "core-a", Address: "t1", CreatedMS: 1700000000000, PID: 42, Socket: "/tmp/hc.sock", Session: "main"}
	for _, id := range []string{"ev-silent", "ev-banner"} {
		c := &localSnapshot{Hc: target, taskContext: taskContext{Version: 1, Agent: "claude", Thread: "thread-1", Multiplexer: "hc", Route: id}}
		if err := q.saveContext(c, now.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	viewed := &localSnapshot{Hc: target, taskContext: taskContext{Multiplexer: "hc"}}
	if _, err := q.db.Exec("INSERT INTO hc_presence VALUES(?,?,?)", "phone", snapshotRouteKey(viewed), now.Unix()+20); err != nil {
		t.Fatal(err)
	}
	queued := map[string]string{
		"ev-silent": `{"category":"task_started","agent":"claude","session":"s","visibility":"silent"}`,
		"ev-banner": `{"category":"question","agent":"claude","session":"s","title":"Q","visibility":"banner"}`,
	}
	for _, id := range []string{"ev-silent", "ev-banner"} {
		if _, err := q.enqueueWith(Event{"phone", id, "attention"}, queued[id], now.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	sent := map[string]string{}
	send := func(ctx context.Context, e Event) result {
		raw, _ := ctx.Value(agentDetailsKey{}).(json.RawMessage)
		var d eventDetails
		json.Unmarshal(raw, &d)
		sent[e.ID] = d.Visibility
		if d.Category == "" {
			t.Errorf("%s lost its details: %s", e.ID, raw)
		}
		return result{Code: "accepted"}
	}
	for range 2 {
		i, err := q.next(now.Unix())
		if err != nil {
			t.Fatal(err)
		}
		if err = q.attempt(context.Background(), i, send, now); err != nil {
			t.Fatal(err)
		}
	}
	if sent["ev-silent"] != "silent" || sent["ev-banner"] != "silent" {
		t.Fatalf("sent %v, want both delivered silent", sent)
	}
	for _, id := range []string{"ev-silent", "ev-banner"} {
		if state, _, _ := q.eventState(id); state != "sent" {
			t.Fatalf("%s %s, want sent", id, state)
		}
	}
	reasons := map[string][]string{}
	for _, r := range q.trace.records() {
		reasons[r.Event] = append(reasons[r.Event], r.Reason)
	}
	if !hasReason(reasons["ev-banner"], "deliver.viewing_silent") || !hasReason(reasons["ev-banner"], "deliver.accepted") {
		t.Fatalf("banner trace %v", reasons["ev-banner"])
	}
	if hasReason(reasons["ev-silent"], "deliver.viewing_silent") || !hasReason(reasons["ev-silent"], "deliver.accepted") {
		t.Fatalf("silent trace %v", reasons["ev-silent"])
	}
}

func hasReason(rs []string, want string) bool {
	for _, r := range rs {
		if r == want {
			return true
		}
	}
	return false
}

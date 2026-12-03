package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Lessons rule 2 (iter-20261120-p3-lab): every event carries its own time
// `at` (ms) to the relay, the time the Hook took it in, never the time of a
// send, so a retry that arrives late cannot pass for a new event.

func TestEventAtIsStoredAndKeptAcrossRetries(t *testing.T) {
	q, err := openQueue(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.db.Close()
	at := time.Date(2026, 11, 20, 10, 0, 0, 123_000_000, time.UTC)
	if _, err = q.enqueueAt(Event{"p", "event-1", "completed"}, "", at); err != nil {
		t.Fatal(err)
	}
	i, err := q.next(at.Unix())
	if err != nil {
		t.Fatal(err)
	}
	if i.AtMS != at.UnixMilli() {
		t.Fatalf("at %d, want %d", i.AtMS, at.UnixMilli())
	}
	var sentAt []any
	send := func(ctx context.Context, e Event) result {
		sentAt = append(sentAt, ctx.Value(eventAtKey{}))
		if len(sentAt) == 1 {
			return result{Code: "network_unavailable", Retry: true}
		}
		return result{Code: "accepted"}
	}
	if err = q.attempt(context.Background(), i, send, at); err != nil {
		t.Fatal(err)
	}
	later := at.Add(time.Minute)
	if i, err = q.next(later.Unix()); err != nil {
		t.Fatal(err)
	}
	if err = q.attempt(context.Background(), i, send, later); err != nil {
		t.Fatal(err)
	}
	if len(sentAt) != 2 || sentAt[0] != at.UnixMilli() || sentAt[1] != at.UnixMilli() {
		t.Fatalf("sent at %v, want the event time %d twice", sentAt, at.UnixMilli())
	}
	// An event queued by an older binary (no time) sends none.
	if _, err = q.enqueue(Event{"p", "event-2", "completed"}, later.Unix()); err != nil {
		t.Fatal(err)
	}
	if i, err = q.next(later.Unix()); err != nil || i.AtMS != 0 {
		t.Fatalf("legacy row at %d, %v", i.AtMS, err)
	}
}

func atCredential(t *testing.T) string {
	dir := privateTemp(t)
	raw, _ := json.Marshal(map[string]any{"schema": 1, "lane": "sandbox", "hostId": "host", "hostToken": strings.Repeat("a", 43)})
	os.WriteFile(filepath.Join(dir, "p.json"), raw, 0600)
	return dir
}

func TestDeliverySendsEventAt(t *testing.T) {
	dir := atCredential(t)
	var bodies []map[string]any
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(`{"accepted":true}`))}, nil
	})}
	call := context.WithValue(context.Background(), eventAtKey{}, int64(1795000000123))
	if r := deliver(dir, client)(call, Event{"p", "event", "completed"}); r.Code != "accepted" {
		t.Fatal(r)
	}
	if len(bodies) != 1 || bodies[0]["at"] != float64(1795000000123) {
		t.Fatalf("bodies %v", bodies)
	}
	// No time known (a legacy row): no field.
	if r := deliver(dir, client)(context.Background(), Event{"p", "event2", "completed"}); r.Code != "accepted" {
		t.Fatal(r)
	}
	if _, ok := bodies[1]["at"]; ok {
		t.Fatalf("legacy body has at: %v", bodies[1])
	}
}

// A relay that predates `at` refuses the unknown field: the Hook sends the
// event once more without it, so the order fix never costs a delivery, and
// says so in the trace.
func TestDeliveryResendsWithoutAtWhenTheRelayRefusesIt(t *testing.T) {
	dir := atCredential(t)
	var bodies []map[string]any
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		if _, ok := b["at"]; ok {
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_fields","reason":"fields.at"}`))}, nil
		}
		return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(`{"accepted":true}`))}, nil
	})}
	call := context.WithValue(context.Background(), eventAtKey{}, int64(1795000000123))
	r := deliver(dir, client)(call, Event{"p", "event", "completed"})
	if r.Code != "accepted" || len(bodies) != 2 {
		t.Fatalf("%v after %d sends", r, len(bodies))
	}
	if r.Trace == nil || !r.Trace.AtRefused {
		t.Fatal("the resend without at is not traced")
	}
	// Any other refusal is not retried without at.
	bodies = nil
	other := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		bodies = append(bodies, nil)
		return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_fields","reason":"fields.title"}`))}, nil
	})}
	if r = deliver(dir, other)(call, Event{"p", "event", "completed"}); r.Code == "accepted" || len(bodies) != 1 {
		t.Fatalf("%v after %d sends", r, len(bodies))
	}
}

func TestTraceRecordsAtAndALiveActivitySkip(t *testing.T) {
	q, err := openQueue(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.db.Close()
	q.trace = newMemoryTrace()
	i := item{Event: Event{"p", "event", "completed"}, AtMS: 1795000000123}
	q.traceDelivery(i, result{Code: "accepted", Trace: &deliveryTrace{Pairing: "plain", Host: "h", AtRefused: true,
		Relay: &relayAnswer{Status: 202, Live: "older_event"}}}, time.Now())
	recs := q.trace.records()
	var deliverRec, accept traceRecord
	for _, r := range recs {
		switch r.Step {
		case "deliver":
			deliverRec = r
		case "accept":
			accept = r
		}
	}
	if deliverRec.Data["at"] != float64(1795000000123) || deliverRec.Data["atRefused"] != true {
		t.Fatalf("deliver data %v", deliverRec.Data)
	}
	if accept.Reason != "relay.live_older_event" || accept.Data["live"] != "older_event" {
		t.Fatalf("accept %+v", accept)
	}
	if !knownTraceReason("relay", "accept", accept.Reason) {
		t.Fatal("relay.live_older_event is not in the closed list")
	}
	if a := readRelayAnswer(202, []byte(`{"accepted":true,"duplicate":false,"live":"older_event"}`)); a.Live != "older_event" {
		t.Fatalf("answer %+v", a)
	}
	if a := readRelayAnswer(202, []byte(`{"accepted":true,"live":"<script>"}`)); a.Live != "" {
		t.Fatalf("an unknown live value kept: %+v", a)
	}
}

func TestTraceRecordsTheRelaysLiveDecision(t *testing.T) {
	q, err := openQueue(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.db.Close()
	for _, live := range []string{"took", "kept"} {
		a := readRelayAnswer(202, []byte(`{"accepted":true,"duplicate":false,"live":"`+live+`"}`))
		if a.Live != live {
			t.Fatalf("%s: answer %+v", live, a)
		}
		q.trace = newMemoryTrace()
		q.traceDelivery(item{Event: Event{"p", "event", "completed"}}, result{Code: "accepted", Trace: &deliveryTrace{Pairing: "plain", Host: "h", Relay: a}}, time.Now())
		for _, r := range q.trace.records() {
			if r.Step == "accept" && (r.Data["live"] != live || r.Reason != "") {
				t.Fatalf("%s: accept %+v", live, r)
			}
		}
	}
	if a := readRelayAnswer(202, []byte(`{"accepted":true,"duplicate":false}`)); a.Live != "" {
		t.Fatalf("no live from an old relay or an unfollowed host: %+v", a)
	}
}

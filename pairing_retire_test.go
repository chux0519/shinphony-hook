package main

// F1b (iter-20261119-1830-trace-findings): a pairing the relay no longer
// knows (401 unauthorized, three times in a row over at least ten minutes) is
// retired: its credential moves to <creds>/retired/ and the trace says
// deliver.pairing_retired. `pairings` lists what is paired, without secrets.
import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"net.potafree/shinphony/hook/internal/notifier"
)

const staleToken = "sssssssssssssssssssssssssssssssssssssssssss"

func retireWorld(t *testing.T) (creds string, q *queue, send sender) {
	t.Helper()
	dir := privateTemp(t)
	creds = filepath.Join(dir, "creds")
	if err := os.Mkdir(creds, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(creds, "phone.json"), e2eCredentialBody(t, false), 0600); err != nil {
		t.Fatal(err)
	}
	stale := `{"schema":1,"lane":"sandbox","hostId":"stale-host","hostToken":"` + staleToken + `"}`
	if err := os.WriteFile(filepath.Join(creds, "stale.json"), []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}
	q, err := openQueue(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.db.Close() })
	q.trace = fixedTrace(time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC))
	q.retire = notifier.Manager{Directory: creds}.Retire
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		status, body := 202, `{"accepted":true}`
		if r.Header.Get("Authorization") == "Bearer "+staleToken {
			status, body = 401, `{"error":"unauthorized"}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	return creds, q, deliver(creds, client)
}

// sendAt queues one event for every pairing at `at` and drains the queue the
// way the worker does.
func sendAt(t *testing.T, q *queue, send sender, at time.Time, n int) {
	t.Helper()
	id := strings.Repeat(string(rune('a'+n)), 64)
	for _, p := range []string{"phone", "stale"} {
		details := `{"category":"task_complete","agent":"codex","session":"` + strings.Repeat("0", 32) + `","title":"t","visibility":"banner"}`
		if _, err := q.enqueueWith(Event{p, id, "completed"}, details, at.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	for {
		i, err := q.next(at.Unix())
		if err != nil {
			return
		}
		if err = q.attempt(context.Background(), i, send, at); err != nil {
			t.Fatal(err)
		}
	}
}

func retiredReasons(q *queue) []traceRecord {
	var out []traceRecord
	for _, r := range q.trace.records() {
		if r.Reason == "deliver.pairing_retired" {
			out = append(out, r)
		}
	}
	return out
}

func TestDeadPairingIsRetiredAfterThreeUnauthorizedOverTenMinutes(t *testing.T) {
	creds, q, send := retireWorld(t)
	t0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	sendAt(t, q, send, t0, 0)
	sendAt(t, q, send, t0.Add(4*time.Minute), 1)
	sendAt(t, q, send, t0.Add(8*time.Minute), 2)
	if _, err := os.Stat(filepath.Join(creds, "stale.json")); err != nil {
		t.Fatalf("three 401s within 8 minutes must not retire yet: %v", err)
	}
	if got := retiredReasons(q); len(got) != 0 {
		t.Fatalf("retired too early: %v", got)
	}
	sendAt(t, q, send, t0.Add(10*time.Minute), 3)
	if _, err := os.Stat(filepath.Join(creds, "stale.json")); !os.IsNotExist(err) {
		t.Fatalf("stale pairing still active after 4 401s over 10 minutes: %v", err)
	}
	info, err := os.Stat(filepath.Join(creds, "retired", "stale.json"))
	if err != nil {
		t.Fatalf("retired credential missing: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("retired credential mode %v", info.Mode().Perm())
	}
	if d, err := os.Stat(filepath.Join(creds, "retired")); err != nil || d.Mode().Perm() != 0700 {
		t.Errorf("retired dir: %v %v", d, err)
	}
	if _, err := os.Stat(filepath.Join(creds, "phone.json")); err != nil {
		t.Fatalf("the live pairing was touched: %v", err)
	}
	profiles, err := notifier.Manager{Directory: creds}.Profiles()
	if err != nil || len(profiles) != 1 || profiles[0] != "phone" {
		t.Fatalf("profiles after retire = %v, %v", profiles, err)
	}
	got := retiredReasons(q)
	if len(got) != 1 || got[0].Outcome != "skip" || got[0].Layer != "hook" || got[0].Step != "deliver" {
		t.Fatalf("pairing_retired records = %+v", got)
	}
	if got[0].Data["host"] != traceHost("stale-host") {
		t.Errorf("retired record host = %v, want %s", got[0].Data["host"], traceHost("stale-host"))
	}
	for _, r := range q.trace.records() {
		if knownTraceReason(r.Layer, r.Step, r.Reason) == false && r.Reason != "" {
			t.Errorf("unknown reason %s", r.Reason)
		}
	}
	// Nothing more goes to the retired pairing.
	before := len(q.trace.records())
	sendAt(t, q, send, t0.Add(11*time.Minute), 4)
	for _, r := range q.trace.records()[before:] {
		if r.Step == "deliver" && r.Data["host"] == traceHost("stale-host") {
			t.Errorf("a retired pairing was sent to: %+v", r)
		}
	}
}

func TestOneAcceptResetsTheUnauthorizedCount(t *testing.T) {
	creds, q, send := retireWorld(t)
	t0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	sendAt(t, q, send, t0, 0)
	sendAt(t, q, send, t0.Add(6*time.Minute), 1)
	// The relay knows the host again (re-paired with the same token).
	q.notePairingResult("stale", traceHost("stale-host"), result{Code: "accepted"}, t0.Add(7*time.Minute))
	sendAt(t, q, send, t0.Add(12*time.Minute), 2)
	if _, err := os.Stat(filepath.Join(creds, "stale.json")); err != nil {
		t.Fatalf("an accept in between must reset the count: %v", err)
	}
}

func TestDeliverTraceNamesTheHost(t *testing.T) {
	_, q, send := retireWorld(t)
	sendAt(t, q, send, time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC), 0)
	hosts := map[any]string{}
	for _, r := range q.trace.records() {
		if r.Step == "deliver" {
			hosts[r.Data["host"]] = r.Data["code"].(string)
		}
	}
	if hosts[traceHost("stale-host")] != "http_401" || hosts[traceHost("host")] != "accepted" || len(hosts) != 2 {
		t.Fatalf("deliver hosts = %v", hosts)
	}
	if h := traceHost("stale-host"); len(h) != 12 || strings.Trim(h, "0123456789abcdef") != "" {
		t.Fatalf("traceHost = %q", h)
	}
}

func TestPairingsCLIListsWithoutSecretsAndRetiresByHand(t *testing.T) {
	creds, q, send := retireWorld(t)
	sendAt(t, q, send, time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC), 0)
	var out bytes.Buffer
	if err := pairingsCLI(creds, q, nil, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"stale-host", "sandbox", "http_401", "E2E", "accepted"} {
		if !strings.Contains(text, want) {
			t.Errorf("pairings output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, staleToken) || strings.Contains(text, "hostToken") {
		t.Fatalf("pairings printed a secret:\n%s", text)
	}
	out.Reset()
	if err := pairingsCLI(creds, q, []string{"--retire", "nope"}, &out); err == nil {
		t.Fatal("retiring an unknown host must fail")
	}
	if err := pairingsCLI(creds, q, []string{"--retire", "stale-host"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(creds, "retired", "stale.json")); err != nil {
		t.Fatalf("--retire did not move the credential: %v", err)
	}
	out.Reset()
	pairingsCLI(creds, q, nil, &out)
	if strings.Contains(out.String(), "stale-host") {
		t.Fatalf("a retired pairing is still listed:\n%s", out.String())
	}
}

// Astra P1: a relay-wide 401 (relay bug, lost database, bad deploy) must not
// retire healthy pairings. Auto-retire needs proof the relay works for this
// Hook: another pairing accepted after this pairing's run of 401s began.
func TestRelayWide401RetiresNothing(t *testing.T) {
	creds, q, _ := retireWorld(t)
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":"unauthorized"}`))}, nil
	})}
	send := deliver(creds, client)
	t0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	for n := 0; n <= 4; n++ {
		sendAt(t, q, send, t0.Add(time.Duration(n)*5*time.Minute), n)
	}
	for _, p := range []string{"phone", "stale"} {
		if _, err := os.Stat(filepath.Join(creds, p+".json")); err != nil {
			t.Errorf("%s retired by a relay-wide 401: %v", p, err)
		}
	}
	if got := retiredReasons(q); len(got) != 0 {
		t.Errorf("pairing_retired records: %v", got)
	}
	var out bytes.Buffer
	pairingsCLI(creds, q, nil, &out)
	if !strings.Contains(out.String(), "401 x5") {
		t.Errorf("pairings must still show the run:\n%s", out.String())
	}
}

func TestSinglePairingNeverAutoRetires(t *testing.T) {
	creds, q, send := retireWorld(t)
	if err := os.Remove(filepath.Join(creds, "phone.json")); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	for n := 0; n <= 4; n++ {
		at := t0.Add(time.Duration(n) * 5 * time.Minute)
		id := strings.Repeat(string(rune('a'+n)), 64)
		details := `{"category":"task_complete","agent":"codex","session":"` + strings.Repeat("0", 32) + `","title":"t","visibility":"banner"}`
		q.enqueueWith(Event{"stale", id, "completed"}, details, at.Unix())
		for {
			i, err := q.next(at.Unix())
			if err != nil {
				break
			}
			q.attempt(context.Background(), i, send, at)
		}
	}
	if _, err := os.Stat(filepath.Join(creds, "stale.json")); err != nil {
		t.Fatalf("the only pairing was auto-retired: %v", err)
	}
}

// An accept by another pairing only before the run began proves nothing.
func TestAcceptBeforeTheRunDoesNotCount(t *testing.T) {
	creds, q, _ := retireWorld(t)
	t0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	q.notePairingResult("phone", traceHost("host"), result{Code: "accepted"}, t0.Add(-time.Minute))
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":"unauthorized"}`))}, nil
	})}
	send := deliver(creds, client)
	for n := 0; n <= 3; n++ {
		sendAt(t, q, send, t0.Add(time.Duration(n)*5*time.Minute), n)
	}
	if got := retiredReasons(q); len(got) != 0 {
		t.Errorf("retired on an accept older than the run: %v", got)
	}
}

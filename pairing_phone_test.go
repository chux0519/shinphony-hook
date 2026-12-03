package main

// iter-20261130-pairing-replace: nothing in a pairing said which phone it
// belongs to, so a computer kept sending every event to old pairings of the
// same phone. The App now sends a per-computer phone tag (`phone`, 32 hex) in
// the pairing input; `pairings --json` / `--stdin` lists each pairing with
// `thisPhone`, and the user retires the ones they pick (`--retire-profile`).
import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"net.potafree/shinphony/hook/internal/notifier"
)

const (
	tagP = "0123456789abcdef0123456789abcdef"
	tagQ = "fedcba9876543210fedcba9876543210"
)

func pairingStatusWith(t *testing.T, client *http.Client, body string) map[string]any {
	t.Helper()
	resp, err := client.Post("http://local/v1/pairing-status", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var status map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

// A fresh pair stores the tag; a malformed tag is refused before any request.
func TestPairStoresPhoneTag(t *testing.T) {
	client, creds, manager := pairingDaemon(t)
	if err := manager.PairInput("phone", "sandbox", "host", strings.Repeat("b", 43), notifier.PairingSettings{Phone: tagP}); err != nil {
		t.Fatal(err)
	}
	if c := storedCredential(t, creds, "phone"); c["phone"] != tagP {
		t.Fatal(c)
	}
	for _, bad := range []string{"0123", strings.ToUpper(tagP), tagP + "00", "g123456789abcdef0123456789abcdef"} {
		if err := manager.PairInput("bad", "sandbox", "host", strings.Repeat("b", 43), notifier.PairingSettings{Phone: bad}); err == nil {
			t.Fatalf("accepted tag %q", bad)
		}
		body := `{"profile":"bad","lane":"sandbox","hostId":"host","code":"` + strings.Repeat("b", 43) + `","phone":"` + bad + `"}`
		if status, resp := pairingPost(t, client, body); status != 400 || !strings.Contains(resp, "invalid_phone") {
			t.Fatalf("%q: %d %s", bad, status, resp)
		}
	}
	if _, err := os.Stat(filepath.Join(creds, "bad.json")); !os.IsNotExist(err) {
		t.Fatal("a rejected tag wrote a credential")
	}
	// pairing-status says the pairing is tagged, and whether it is this phone.
	if s := pairingStatusWith(t, client, `{"profile":"phone","lane":"sandbox","hostId":"host","phone":"`+tagP+`"}`); s["phoneTagged"] != true || s["thisPhone"] != true {
		t.Fatal(s)
	}
	if s := pairingStatusWith(t, client, `{"profile":"phone","lane":"sandbox","hostId":"host","phone":"`+tagQ+`"}`); s["phoneTagged"] != true || s["thisPhone"] != false {
		t.Fatal(s)
	}
	// Without a phone in the input there is no thisPhone, and an unpaired
	// profile still says phoneTagged (the field is what tells the App this Hook
	// knows tags).
	if s := pairingStatus(t, client, "phone"); s["phoneTagged"] != true || s["thisPhone"] != nil {
		t.Fatal(s)
	}
	if s := pairingStatus(t, client, "nobody"); s["paired"] != false || s["phoneTagged"] != false {
		t.Fatal(s)
	}
	if c := storedCredential(t, creds, "phone"); c["phone"] != tagP {
		t.Fatal("pairing-status changed a tag:", c)
	}
}

// The tag is written once: the in-place update (and pairing-status) set it
// only when the pairing has none; a different tag is never stored, with no
// error, and the answer says thisPhone:false. Updates keep the credential's
// mtime, which `pairings --json` reports as `created`.
func TestPairingUpdateTagsOnce(t *testing.T) {
	client, creds, manager := pairingDaemon(t)
	pub := b64(vectorKey(t, "phone").PublicKey().Bytes())
	for _, p := range []string{"old", "older"} {
		if err := manager.Pair(p, "sandbox", "host", strings.Repeat("b", 43)); err != nil {
			t.Fatal(err)
		}
	}
	created := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	for _, p := range []string{"old", "older"} {
		os.Chtimes(filepath.Join(creds, p+".json"), created, created)
	}
	if s := pairingStatus(t, client, "old"); s["phoneTagged"] != false {
		t.Fatal(s)
	}
	// The in-place update adds the tag to an old pairing.
	if status, body := pairingPost(t, client, `{"profile":"old","lane":"sandbox","hostId":"host","phone":"`+tagP+`"}`); status != 200 ||
		!strings.Contains(body, `"updated":["phone"]`) || !strings.Contains(body, `"thisPhone":true`) {
		t.Fatal(status, body)
	}
	if c := storedCredential(t, creds, "old"); c["phone"] != tagP || c["hostToken"] != strings.Repeat("a", 43) {
		t.Fatal(c)
	}
	// The same tag again changes nothing and is still this phone.
	if status, body := pairingPost(t, client, `{"profile":"old","lane":"sandbox","hostId":"host","phone":"`+tagP+`"}`); status != 200 ||
		!strings.Contains(body, `"updated":[]`) || !strings.Contains(body, `"thisPhone":true`) {
		t.Fatal(status, body)
	}
	// A different tag is not stored, not an error, and the rest of the update
	// still applies.
	if status, body := pairingPost(t, client, `{"profile":"old","lane":"sandbox","hostId":"host","phone":"`+tagQ+`","e2e":{"v":1,"pub":"`+pub+`"}}`); status != 200 ||
		!strings.Contains(body, `"updated":["e2e"]`) || !strings.Contains(body, `"thisPhone":false`) || !strings.Contains(body, `"private":true`) {
		t.Fatal(status, body)
	}
	if c := storedCredential(t, creds, "old"); c["phone"] != tagP || c["e2e"] == nil {
		t.Fatal(c)
	}
	// A malformed tag in an update is a clear error and changes nothing.
	if status, body := pairingPost(t, client, `{"profile":"old","lane":"sandbox","hostId":"host","phone":"x","liveActivityLines":true}`); status != 400 ||
		!strings.Contains(body, "invalid_phone") {
		t.Fatal(status, body)
	}
	if c := storedCredential(t, creds, "old"); c["liveActivityLines"] == true {
		t.Fatal(c)
	}
	// pairing-status with a phone tags an untagged pairing (the next reach).
	if s := pairingStatusWith(t, client, `{"profile":"older","lane":"sandbox","hostId":"host","phone":"`+tagQ+`"}`); s["phoneTagged"] != true || s["thisPhone"] != true {
		t.Fatal(s)
	}
	if c := storedCredential(t, creds, "older"); c["phone"] != tagQ {
		t.Fatal(c)
	}
	if resp, err := client.Post("http://local/v1/pairing-status", "application/json",
		strings.NewReader(`{"profile":"older","lane":"sandbox","hostId":"host","phone":"x"}`)); err != nil || resp.StatusCode != 400 {
		t.Fatal("pairing-status accepted a malformed tag:", resp, err)
	} else {
		resp.Body.Close()
	}
	for _, p := range []string{"old", "older"} {
		if info, err := os.Stat(filepath.Join(creds, p+".json")); err != nil || !info.ModTime().Equal(created) {
			t.Fatalf("%s: update moved the creation time: %v %v", p, info.ModTime(), err)
		}
	}
}

// pairingsWorld: four pairings of one computer: A and B of phone P (B
// private), C untagged, D of phone Q. Each has its own hostId and token.
func pairingsWorld(t *testing.T) (dir, creds string, q *queue, send sender, sent *[]string) {
	t.Helper()
	dir = privateTemp(t)
	creds = filepath.Join(dir, "creds")
	if err := os.Mkdir(creds, 0700); err != nil {
		t.Fatal(err)
	}
	pub := b64(vectorKey(t, "phone").PublicKey().Bytes())
	for n, p := range []struct{ profile, tag, e2e string }{{"A", tagP, ""}, {"B", tagP, pub}, {"C", "", ""}, {"D", tagQ, ""}} {
		c := map[string]any{"schema": 1, "lane": "sandbox", "hostId": "host-" + p.profile, "hostToken": genToken(n)}
		if p.tag != "" {
			c["phone"] = p.tag
		}
		if p.e2e != "" {
			c["e2e"] = map[string]any{"v": 1, "pub": p.e2e}
		}
		raw, _ := json.Marshal(c)
		path := filepath.Join(creds, p.profile+".json")
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		at := time.Date(2026, 10, 1+n, 8, 0, 0, 0, time.UTC)
		os.Chtimes(path, at, at)
	}
	q, err := openQueue(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.db.Close() })
	q.trace = fixedTrace(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	q.retire = notifier.Manager{Directory: creds}.Retire
	sent = &[]string{}
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		*sent = append(*sent, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"accepted":true}`))}, nil
	})}
	return dir, creds, q, deliver(creds, client), sent
}

// queueFor queues one event for each profile without sending it.
func queueFor(t *testing.T, q *queue, at time.Time, n int, profiles ...string) {
	t.Helper()
	id := strings.Repeat(string(rune('a'+n)), 64)
	details := `{"category":"task_complete","agent":"codex","session":"` + strings.Repeat("0", 32) + `","title":"t","visibility":"banner"}`
	for _, p := range profiles {
		if _, err := q.enqueueWith(Event{p, id, "completed"}, details, at.Unix()); err != nil {
			t.Fatal(err)
		}
	}
}

func drainAt(t *testing.T, q *queue, send sender, at time.Time) {
	t.Helper()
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

func TestPairingsJSONSaysWhichPhone(t *testing.T) {
	_, creds, q, send, _ := pairingsWorld(t)
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	queueFor(t, q, at, 0, "A")
	drainAt(t, q, send, at)
	var out bytes.Buffer
	if err := pairingsCLI(creds, q, []string{"--json", "--phone", tagP}, &out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Pairings []map[string]any `json:"pairings"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(out.String(), err)
	}
	want := map[string]struct {
		this    any
		private bool
		created string
	}{
		"A": {true, false, "2026-10-01T08:00:00Z"}, "B": {true, true, "2026-10-02T08:00:00Z"},
		"C": {"unknown", false, "2026-10-03T08:00:00Z"}, "D": {false, false, "2026-10-04T08:00:00Z"},
	}
	if len(got.Pairings) != len(want) {
		t.Fatal(out.String())
	}
	for _, p := range got.Pairings {
		w, ok := want[p["profile"].(string)]
		if !ok || p["thisPhone"] != w.this || p["private"] != w.private || p["created"] != w.created || p["lane"] != "sandbox" {
			t.Errorf("%v, want %+v", p, w)
		}
		keys := []string{}
		for k := range p {
			keys = append(keys, k)
		}
		if len(p) != 6 {
			t.Errorf("fields %v", keys)
		}
	}
	for _, p := range got.Pairings {
		switch p["profile"] {
		case "A":
			if last, _ := p["last"].(map[string]any); last["code"] != "accepted" || last["at"] != "2026-11-30T09:00:00Z" {
				t.Errorf("A last = %v", p["last"])
			}
		default:
			if p["last"] != nil {
				t.Errorf("%v last = %v, want null", p["profile"], p["last"])
			}
		}
	}
	// No secret and nothing that identifies the host or the phone.
	for n := 0; n < 4; n++ {
		for _, secret := range []string{genToken(n), "host-" + "ABCD"[n:n+1], traceHost("host-" + "ABCD"[n:n+1])} {
			if strings.Contains(out.String(), secret) {
				t.Errorf("output carries %q", secret)
			}
		}
	}
	for _, tag := range []string{tagP, tagQ} {
		if strings.Contains(out.String(), tag) {
			t.Errorf("output carries the tag %s", tag)
		}
	}
	// Without --phone nothing can be said about the phone.
	out.Reset()
	if err := pairingsCLI(creds, q, []string{"--json"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), `"thisPhone":true`) || strings.Contains(out.String(), `"thisPhone":false`) {
		t.Fatal(out.String())
	}
	// A malformed phone is an error.
	if err := pairingsCLI(creds, q, []string{"--json", "--phone", "x"}, io.Discard); err == nil {
		t.Fatal("accepted a malformed phone")
	}
	// The text list stays.
	out.Reset()
	if err := pairingsCLI(creds, q, nil, &out); err != nil || !strings.HasPrefix(out.String(), "HOST") {
		t.Fatal(out.String(), err)
	}
}

func TestRetireProfileByUser(t *testing.T) {
	dir, creds, q, send, sent := pairingsWorld(t)
	at := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	// A's event waits (the relay is slow, say): the retire drops it.
	queueFor(t, q, at, 0, "A", "B")
	var out bytes.Buffer
	if err := pairingsCLI(creds, q, []string{"--retire-profile", "A"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != `{"retired":"A"}` {
		t.Fatal(out.String())
	}
	if _, err := os.Stat(filepath.Join(creds, "A.json")); !os.IsNotExist(err) {
		t.Fatal("A still active")
	}
	if info, err := os.Stat(filepath.Join(creds, notifier.RetiredDir, "A.json")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	var state, code string
	if err := q.db.QueryRow("SELECT state,last_code FROM outbox WHERE profile='A'").Scan(&state, &code); err != nil || state != "failed" || code != "pairing_retired" {
		t.Fatalf("A's pending event: %s %s %v", state, code, err)
	}
	if err := q.db.QueryRow("SELECT last_code FROM pairing_health WHERE profile='A'").Scan(&code); err != nil || code != "pairing_retired" {
		t.Fatalf("pairing_health: %s %v", code, err)
	}
	got := retiredReasons(q)
	if len(got) != 1 || got[0].Data["by"] != "user" || got[0].Data["host"] != traceHost("host-A") || got[0].Data["code"] != "pairing_retired" ||
		got[0].Outcome != "skip" || !traceEventRE.MatchString(got[0].Event) || !strings.HasPrefix(got[0].Event, "in-") {
		t.Fatalf("records %+v", got)
	}
	// Never delivered again; the others still are.
	drainAt(t, q, send, at)
	queueFor(t, q, at.Add(time.Minute), 1, "B", "C", "D")
	drainAt(t, q, send, at.Add(time.Minute))
	for _, token := range *sent {
		if token == genToken(0) {
			t.Fatal("sent to a retired pairing")
		}
	}
	if len(*sent) != 4 {
		t.Fatalf("sends %d, want 4 (B twice, C, D)", len(*sent))
	}
	// An unknown profile is an error and moves nothing; so is a list with one.
	for _, args := range [][]string{{"--retire-profile", "nobody"}, {"--retire-profile", "A"}} {
		out.Reset()
		if err := pairingsCLI(creds, q, args, &out); err == nil || !strings.Contains(out.String(), `"error":"unknown_profile"`) {
			t.Fatal(args, out.String(), err)
		}
	}
	out.Reset()
	err := pairingsStdin(creds, q, strings.NewReader(`{"retireProfiles":["B","nobody"]}`), &out)
	if err == nil || !strings.Contains(out.String(), `"error":"unknown_profile"`) {
		t.Fatal(out.String(), err)
	}
	for _, p := range []string{"B", "C", "D"} {
		if _, err := os.Stat(filepath.Join(creds, p+".json")); err != nil {
			t.Fatalf("%s moved: %v", p, err)
		}
	}
	if len(retiredReasons(q)) != 1 {
		t.Fatal("a refused retire was traced")
	}
	_ = dir
}

// The App's form: JSON on stdin, JSON out; retire then list in one call.
func TestPairingsStdin(t *testing.T) {
	_, creds, q, _, _ := pairingsWorld(t)
	var out bytes.Buffer
	if err := pairingsStdin(creds, q, strings.NewReader(`{"phone":"`+tagP+`","retireProfiles":["A","C"]}`), &out); err != nil {
		t.Fatal(out.String(), err)
	}
	var got struct {
		Pairings []map[string]any `json:"pairings"`
		Retired  []string         `json:"retired"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Retired) != 2 || got.Retired[0] != "A" || got.Retired[1] != "C" || len(got.Pairings) != 2 ||
		got.Pairings[0]["profile"] != "B" || got.Pairings[0]["thisPhone"] != true || got.Pairings[1]["thisPhone"] != false {
		t.Fatal(out.String())
	}
	if len(retiredReasons(q)) != 2 {
		t.Fatal(retiredReasons(q))
	}
	// Bad input: unknown fields, a bad tag, a bad profile name.
	for _, bad := range []string{`{"phone":"x"}`, `{"retire":["B"]}`, `{"retireProfiles":["../B"]}`, `[]`, ``} {
		out.Reset()
		if err := pairingsStdin(creds, q, strings.NewReader(bad), &out); err == nil || !strings.Contains(out.String(), `"error"`) {
			t.Fatalf("%q: %s %v", bad, out.String(), err)
		}
	}
	// No input fields: just the list.
	out.Reset()
	if err := pairingsStdin(creds, q, strings.NewReader(`{}`), &out); err != nil || !strings.Contains(out.String(), `"retired":[]`) {
		t.Fatal(out.String(), err)
	}
}

// Through the daemon (the App's path when the service runs): the retire takes
// the delivery lock and the service's trace records it.
func TestPairingsThroughDaemon(t *testing.T) {
	client, creds, manager := pairingDaemon(t)
	for _, p := range []string{"old", "new"} {
		if err := manager.PairInput(p, "sandbox", "host", strings.Repeat("b", 43), notifier.PairingSettings{Phone: tagP}); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := client.Post("http://local/v1/pairings", "application/json", strings.NewReader(`{"phone":"`+tagP+`","retireProfiles":["old"]}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(raw), `"retired":["old"]`) || !strings.Contains(string(raw), `"profile":"new"`) ||
		strings.Contains(string(raw), `"profile":"old"`) {
		t.Fatal(resp.StatusCode, string(raw))
	}
	if _, err := os.Stat(filepath.Join(creds, notifier.RetiredDir, "old.json")); err != nil {
		t.Fatal(err)
	}
	resp, err = client.Post("http://local/v1/pairings", "application/json", strings.NewReader(`{"retireProfiles":["old"]}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 404 || !strings.Contains(string(raw), `"error":"unknown_profile"`) {
		t.Fatal(resp.StatusCode, string(raw))
	}
}

// A service older than POST /v1/pairings answers 404: the command reports
// service_outdated and never retires beside it (it may be sending); with no
// service at all the command does it itself (TestRetireProfileByUser).
func TestPairingsOutdatedService(t *testing.T) {
	dir := privateTemp(t)
	if _, _, ok := pairingsViaService(dir, pairingsInput{}); ok {
		t.Fatal("no service, yet an answer")
	}
	l, err := listenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.NewServeMux()}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	_, err, ok := pairingsViaService(dir, pairingsInput{RetireProfiles: []string{"A"}})
	if !ok || err == nil || err.Error() != "service_outdated" {
		t.Fatal(ok, err)
	}
}

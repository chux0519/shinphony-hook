package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func rexPresenceWorld(t *testing.T) (*queue, *http.ServeMux, *fakeRex, *localSnapshot) {
	t.Helper()
	f := &fakeRex{endpoint: "unix:///tmp/rex-test/rex.sock", childPID: os.Getpid(), label: "demo"}
	withFakeRex(t, f)
	s := hookSourceFromEnv("claude", "a1431400-0000-4000-8000-000000000001", os.Getpid(), rexEnv(nil))
	c, why := captureContextWhy(context.Background(), s, "event-r", t.TempDir())
	if c == nil {
		t.Fatal(why)
	}
	q := testQueue(t)
	q.trace = newMemoryTrace()
	if e := q.saveContext(c, time.Now().Unix()); e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	q.registerPresence(mux)
	return q, mux, f, c
}

func rexPresence(mux *http.ServeMux, body string) int {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/v1/rex-presence", strings.NewReader(body)))
	return w.Code
}

func TestRexPresenceMakesTheBlockViewed(t *testing.T) {
	q, mux, _, c := rexPresenceWorld(t)
	target := `{"instance":"` + testRexInstance + `","session":"` + testRexSession + `","block":"` + testRexBlock + `"}`
	if code := rexPresence(mux, `{"profile":"phone","event":"event-r","active":true}`); code != 200 {
		t.Fatalf("event lease: %d", code)
	}
	if !q.activelyViewing(context.Background(), "phone", c) {
		t.Fatal("the viewed block is not viewed")
	}
	if code := rexPresence(mux, `{"profile":"phone","target":`+target+`,"active":false}`); code != 200 {
		t.Fatalf("leave: %d", code)
	}
	if q.activelyViewing(context.Background(), "phone", c) {
		t.Fatal("a left block is still viewed")
	}
	if code := rexPresence(mux, `{"profile":"phone","target":`+target+`,"active":true}`); code != 200 {
		t.Fatalf("identity lease: %d", code)
	}
	q.db.Exec("UPDATE rex_presence SET expires=?", time.Now().Unix()-1)
	if q.activelyViewing(context.Background(), "phone", c) {
		t.Fatal("an expired lease still views the block")
	}
	var reasons []string
	for _, r := range q.trace.records() {
		if p := validateRecord(r); p != "" {
			t.Errorf("record %+v: %s", r, p)
		}
		if r.Step == "presence" {
			if r.Data["kind"] != "rex" || r.Data["pane"] != testRexBlock {
				t.Errorf("record data %v", r.Data)
			}
			reasons = append(reasons, r.Reason)
		}
	}
	if strings.Join(reasons, " ") != "presence.active presence.inactive presence.active presence.expired" {
		t.Fatalf("reasons %v", reasons)
	}
}

func TestRexPresenceRefusals(t *testing.T) {
	_, mux, f, _ := rexPresenceWorld(t)
	other := `{"instance":"` + testRexInstance + `","session":"` + testRexSession + `","block":"block:01a21754-37a9-79c4-b09f-000000000000"}`
	for _, c := range []struct {
		body string
		want int
	}{
		{`{"profile":"phone","event":"event-r","active":true,"socket":"/tmp/x"}`, 400},
		{`{"profile":"phone","target":{"instance":"x","session":"y","block":"z"},"active":true}`, 400},
		{`{"profile":"phone","event":"unknown-event","active":true}`, 404},
		{`{"profile":"phone","target":` + other + `,"active":true}`, 404},
	} {
		if got := rexPresence(mux, c.body); got != c.want {
			t.Errorf("%s: %d, want %d", c.body, got, c.want)
		}
	}
	f.missing = true
	if got := rexPresence(mux, `{"profile":"phone","event":"event-r","active":true}`); got != 409 {
		t.Errorf("closed block: %d, want 409", got)
	}
}

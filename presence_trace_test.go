package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// B1 (iter-20261126-mt-trace2): one presence record per lease change, with
// the pane for hc and never the tty, profile or a path.
func TestPresenceRecordsEveryLeaseChange(t *testing.T) {
	socket, _ := fakeHcCore(t)
	c := captureFakeHc(t, socket)
	q := testQueue(t)
	q.trace = newMemoryTrace()
	if e := q.saveContext(c, time.Now().Unix()); e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	q.registerPresence(mux)
	request := func(path, body string) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
		if w.Code != 200 {
			t.Fatalf("%s %s: %d", path, body, w.Code)
		}
	}
	before := time.Now().Add(20 * time.Second).UnixMilli()
	request("/v1/hc-presence", `{"profile":"phone","event":"event-a","active":true}`)
	request("/v1/presence", `{"profile":"phone","tty":"/dev/ttys001","active":true}`)
	request("/v1/hc-presence", `{"profile":"phone","event":"event-a","active":false}`)
	request("/v1/hc-presence", `{"profile":"phone","event":"event-a","active":false}`)
	request("/v1/presence", `{"profile":"phone","tty":"/dev/ttys001","active":false}`)
	request("/v1/hc-presence", `{"profile":"phone","event":"event-a","active":true}`)
	request("/v1/presence", `{"profile":"phone","tty":"/dev/ttys001","active":true}`)
	q.db.Exec("UPDATE hc_presence SET expires=?", time.Now().Unix()-1)
	q.db.Exec("UPDATE task_presence SET expires=?", time.Now().Unix()-1)
	if q.activelyViewing(context.Background(), "phone", c) {
		t.Fatal("an expired lease still views the pane")
	}
	q.activelyViewing(context.Background(), "phone", c)
	if e := q.maintain(time.Now().Unix()); e != nil {
		t.Fatal(e)
	}

	type rec struct {
		reason, kind, pane string
		cleared            any
	}
	var got []rec
	events := map[string]bool{}
	for _, r := range q.trace.records() {
		if p := validateRecord(r); p != "" {
			t.Errorf("invalid record %+v: %s", r, p)
		}
		if r.Step != "presence" || r.Layer != "hook" || r.Outcome != "ok" || r.Session != "" || !strings.HasPrefix(r.Event, "in-") || events[r.Event] {
			t.Fatalf("record %+v", r)
		}
		events[r.Event] = true
		b, _ := json.Marshal(r.Data)
		for _, private := range []string{"ttys001", "phone", socket, "/"} {
			if strings.Contains(string(b), private) {
				t.Fatalf("presence data %s names %q", b, private)
			}
		}
		pane, _ := r.Data["pane"].(string)
		if r.Reason == "presence.active" {
			if e, ok := r.Data["expires"].(float64); !ok || int64(e) < before-1000 || int64(e) > time.Now().Add(20*time.Second).UnixMilli() {
				t.Fatalf("expires %v", r.Data)
			}
		}
		got = append(got, rec{r.Reason, r.Data["kind"].(string), pane, r.Data["cleared"]})
	}
	want := []rec{
		{"presence.active", "hc", "t1", nil},
		{"presence.active", "tmux", "", nil},
		{"presence.inactive", "hc", "t1", true},
		{"presence.inactive", "hc", "t1", false},
		{"presence.inactive", "tmux", "", true},
		{"presence.active", "hc", "t1", nil},
		{"presence.active", "tmux", "", nil},
		{"presence.expired", "hc", "t1", nil},
		{"presence.expired", "tmux", "", nil},
	}
	if len(got) != len(want) {
		t.Fatalf("records\n got %v\nwant %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("record %d: got %v, want %v (all %v)", i, got[i], want[i], got)
		}
	}
}

func TestPresenceRenewalsAreNotTraced(t *testing.T) {
	socket, _ := fakeHcCore(t)
	c := captureFakeHc(t, socket)
	q := testQueue(t)
	q.trace = newMemoryTrace()
	if e := q.saveContext(c, time.Now().Unix()); e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	q.registerPresence(mux)
	request := func(path, body string) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
		if w.Code != 200 {
			t.Fatalf("%s %s: %d", path, body, w.Code)
		}
	}
	for n := 0; n < 5; n++ {
		request("/v1/hc-presence", `{"profile":"phone","event":"event-a","active":true}`)
		request("/v1/presence", `{"profile":"phone","tty":"/dev/ttys001","active":true}`)
	}
	request("/v1/presence", `{"profile":"phone","tty":"/dev/ttys002","active":true}`)
	q.db.Exec("UPDATE hc_presence SET expires=?", time.Now().Unix()-1)
	request("/v1/hc-presence", `{"profile":"phone","event":"event-a","active":true}`)
	var got []string
	for _, r := range q.trace.records() {
		got = append(got, r.Reason+":"+r.Data["kind"].(string))
	}
	want := []string{"presence.active:hc", "presence.active:tmux", "presence.active:tmux", "presence.active:hc"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("records\n got %v\nwant %v", got, want)
	}
}

func TestPresenceBundlesShowViewedSilentAndLeftAudible(t *testing.T) {
	for _, c := range []struct {
		name    string
		reasons []string
		silent  []bool
	}{
		{"presence-viewed-then-left", []string{"presence.active", "deliver.viewing_silent", "presence.inactive"}, []bool{true, true, false}},
		{"presence-lease-expired", []string{"presence.active", "presence.expired"}, []bool{true, false}},
		{"presence-rex-viewed-then-left", []string{"presence.active", "deliver.viewing_silent", "presence.inactive"}, []bool{true, true, false}},
	} {
		raw, err := os.ReadFile(filepath.Join("testdata", "replay", c.name+".json"))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var b traceBundle
		if err = json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		var reasons []string
		var silent []bool
		for _, r := range b.Hook {
			if r.Step == "presence" || r.Reason == "deliver.viewing_silent" {
				reasons = append(reasons, r.Reason)
			}
			if r.Step == "deliver" && r.Reason == "deliver.accepted" {
				push, _ := r.Data["push"].(map[string]any)
				silent = append(silent, push["silent"] == true)
			}
		}
		if strings.Join(reasons, " ") != strings.Join(c.reasons, " ") || fmt.Sprint(silent) != fmt.Sprint(c.silent) {
			t.Errorf("%s: records %v silent %v, want %v %v", c.name, reasons, silent, c.reasons, c.silent)
		}
		if p := validateBundle(b); len(p) > 0 {
			t.Errorf("%s: %v", c.name, p)
		}
	}
}

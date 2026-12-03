package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The Go lists are the schema's lists (trace-v1.schema.json x-reasons, which
// tool/gen_trace_schema.py writes from the same lists as trace-v1.md).
func TestTraceReasonsMatchSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "schema", "trace-v1.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Reasons struct {
			Hook  map[string][]string `json:"hook"`
			Relay map[string][]string `json:"relay"`
			App   map[string][]string `json:"app"`
		} `json:"x-reasons"`
	}
	if err = json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	norm := func(m map[string][]string) map[string][]string {
		out := map[string][]string{}
		for k, v := range m {
			v = append([]string{}, v...)
			sort.Strings(v)
			out[k] = v
		}
		return out
	}
	if !reflect.DeepEqual(norm(schema.Reasons.Hook), norm(traceHookReasons)) {
		t.Errorf("hook reasons drifted from the schema:\nschema %v\ngo     %v", schema.Reasons.Hook, traceHookReasons)
	}
	if !reflect.DeepEqual(norm(schema.Reasons.Relay), norm(traceRelayReasons)) {
		t.Errorf("relay reasons drifted from the schema")
	}
	if !reflect.DeepEqual(norm(schema.Reasons.App), norm(traceAppReasons)) {
		t.Errorf("app reasons drifted from the schema")
	}
	md, _ := os.ReadFile(filepath.Join("testdata", "schema", "trace-v1.md"))
	for _, lists := range []map[string][]string{traceHookReasons, traceRelayReasons, traceAppReasons} {
		for _, list := range lists {
			for _, r := range list {
				if !bytes.Contains(md, []byte("`"+r+"`")) {
					t.Errorf("%s is not documented in trace-v1.md", r)
				}
			}
		}
	}
}

func fixedTrace(now time.Time) *traceStore {
	s := newMemoryTrace()
	s.now = func() time.Time { return now }
	return s
}

func traceRec(at time.Time, n int) traceRecord {
	return traceRecord{V: 1, At: traceAt(at), Layer: "hook", Event: strings.Repeat("a", 64), Step: "input", Outcome: "ok", Data: map[string]any{"n": n}}
}

func TestTraceRingIsBounded(t *testing.T) {
	now := time.Date(2026, 11, 19, 8, 0, 0, 0, time.UTC)
	t.Run("records", func(t *testing.T) {
		s := fixedTrace(now)
		for n := 0; n < 5000; n++ {
			s.add(traceRec(now, n))
		}
		recs := s.records()
		if len(recs) > traceMaxRecords || len(recs) < traceMaxRecords/2 {
			t.Fatalf("%d records", len(recs))
		}
		if last := recs[len(recs)-1].Data["n"].(float64); last != 4999 {
			t.Fatalf("newest record %v lost", last)
		}
	})
	t.Run("bytes", func(t *testing.T) {
		s := fixedTrace(now)
		big := strings.Repeat("x", 4000)
		for n := 0; n < 1500; n++ {
			r := traceRec(now, n)
			r.Data["pad"] = big
			s.add(r)
		}
		if s.size > traceMaxBytes {
			t.Fatalf("%d bytes", s.size)
		}
	})
	t.Run("age", func(t *testing.T) {
		s := fixedTrace(now)
		s.add(traceRec(now.Add(-8*24*time.Hour), 0), traceRec(now.Add(-time.Hour), 1))
		s.add(traceRec(now, 2))
		if recs := s.records(); len(recs) != 2 || recs[0].Data["n"].(float64) != 1 {
			t.Fatalf("a week-old record survived: %v", recs)
		}
	})
}

func TestTraceFileRingPersistsPrivately(t *testing.T) {
	dir := t.TempDir()
	s := openTraceStore(dir)
	now := time.Now()
	for n := 0; n < 3; n++ {
		s.add(traceRec(now, n))
	}
	s.close()
	info, err := os.Stat(filepath.Join(dir, traceFileName))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("ring file %v %v", info, err)
	}
	again := openTraceStore(dir)
	defer again.close()
	if recs := again.records(); len(recs) != 3 {
		t.Fatalf("%d records after reopen", len(recs))
	}
	recs, err := readTraceRing(dir)
	if err != nil || len(recs) != 3 {
		t.Fatalf("CLI read %d %v", len(recs), err)
	}
}

// H2: a full writer never blocks the event; the drop is counted.
func TestTraceNeverBlocks(t *testing.T) {
	s := &traceStore{ch: make(chan []traceRecord), now: time.Now} // no reader
	done := make(chan struct{})
	go func() { s.add(traceRec(time.Now(), 0)); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("add blocked")
	}
	if s.failed() != 1 {
		t.Fatalf("failures %d", s.failed())
	}
	var none *traceStore
	none.add(traceRec(time.Now(), 0)) // a nil ring records nothing and never panics
	// An unwritable directory is counted, never returned.
	ro := filepath.Join(t.TempDir(), "missing", "dir")
	w := &traceStore{path: filepath.Join(ro, traceFileName), now: time.Now}
	w.add(traceRec(time.Now(), 0))
	if w.failed() == 0 {
		t.Fatal("write error not counted")
	}
}

func TestTraceRedaction(t *testing.T) {
	r := traceRedaction{home: "/Users/someone"}
	rec := traceRecord{Data: map[string]any{
		"event": map[string]any{"title": "Which target?", "body": "", "project": "Shinsoku",
			"source": map[string]any{"hcSocket": "/Users/someone/Library/hc/core.sock", "tmux": "/private/tmp/tmux-501/default,4242,0",
				"codexHome": "/opt/codex", "hcAddress": "t7", "thread": "a1431400"}},
		"push": map[string]any{"details": map[string]any{"title": "Build fixed.", "lines": []any{"pane line"},
			"route": map[string]any{"multiplexer": "hc", "title": "claude-shinsoku", "window": "t7"}}},
		"host": "mac-mini.local", "user": "someone",
	}}
	plain := func(v any) string {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.Encode(v)
		return buf.String()
	}
	s := plain(r.record(rec).Data)
	for _, leak := range []string{"Which target?", "Build fixed.", "pane line", "/Users/someone", "/private/tmp", "/opt/codex", "mac-mini", `"someone"`} {
		if strings.Contains(s, leak) {
			t.Errorf("%q leaked: %s", leak, s)
		}
	}
	for _, kept := range []string{`"<home>/Library/hc/core.sock"`, `,4242,0"`, `"t7"`, `"a1431400"`, `"claude-shinsoku"`, `"Shinsoku"`, `"len":13`, `"body":""`, `"example-host"`, `"user"`} {
		if !strings.Contains(s, kept) {
			t.Errorf("%s missing: %s", kept, s)
		}
	}
	// A trace host (12 hex, already a hash) is kept: it joins records to
	// world.pairings.
	if d := r.record(traceRecord{Data: map[string]any{"host": "e64ea8a65e17"}}).Data; d["host"] != "e64ea8a65e17" {
		t.Errorf("trace host redacted: %v", d)
	}
	r.includeText = true
	if b := plain(r.record(rec).Data); !strings.Contains(b, "Which target?") || strings.Contains(b, "/Users/someone") {
		t.Errorf("--include-text keeps text and still redacts paths: %s", b)
	}
}

// The handler records why for a skip and a failed route, and the CLI prints
// and exports them read-only.
func TestTraceHandlerRecordsReasonsAndCLIExports(t *testing.T) {
	dir := privateTemp(t)
	q, err := openQueue(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.db.Close()
	q.trace = newMemoryTrace()
	now := time.Now().UTC().Truncate(time.Second)
	h := agentEventsHandler{dir: dir, q: q, turns: newTracker(), profiles: func() ([]string, error) { return []string{"phone"}, nil },
		now: func() time.Time { return now }, wake: func() {}, wakeInventory: func() {}}
	post := func(body string) {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/agent-events", strings.NewReader(body)))
	}
	thread := "a1431400-0000-4000-8000-000000000001"
	session := sessionKey("claude", thread)
	post(`{"agent":"claude","kind":"nope"`)
	// In hc, but the core does not answer: the route fails with a reason and the
	// event is still queued.
	post(`{"agent":"claude","kind":"question","session":"` + session + `","title":"Which target?","source":{"agent":"claude","thread":"` + thread +
		`","parentPid":4242,"hcAddress":"t7","hcSocket":"/tmp/no-such-hc/core.sock"}}`)
	now = now.Add(time.Second)
	old := runningBinaryDigest
	runningBinaryDigest = func() (string, bool) { return pipelineBinary, true }
	defer func() { runningBinaryDigest = old }()
	post(`{"agent":"claude","kind":"question","session":"` + session + `","title":"Which target?","source":{"agent":"claude","thread":"` + thread +
		`","parentPid":4242,"hcAddress":"t7","hcSocket":"/tmp/no-such-hc/core.sock"}}`)
	var got []string
	for _, r := range q.trace.records() {
		if p := validateRecord(r); p != "" {
			t.Errorf("invalid record %+v: %s", r, p)
		}
		got = append(got, r.Step+":"+r.Outcome+":"+r.Reason)
	}
	want := []string{"input:fail:input.invalid_json",
		"input:ok:", "normalized:ok:", "decision:ok:", "route:fail:route.no_managed_binary", "deliver:ok:deliver.queued",
		"input:ok:", "normalized:ok:", "decision:ok:", "route:fail:route.hc_unavailable", "deliver:ok:deliver.queued"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("trace\n got %v\nwant %v", got, want)
	}
	// Write the ring as the daemon would, then read it through the CLI.
	state := t.TempDir()
	store := openTraceStore(state)
	store.add(q.trace.records()...)
	store.close()
	before, _ := os.ReadFile(filepath.Join(state, traceFileName))
	var out bytes.Buffer
	if err = traceCLI(state, []string{"--last", "1", "--json"}, &out, now); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "\n"); n != 5 || strings.Contains(out.String(), "Which target?") || strings.Contains(out.String(), "/tmp/no-such-hc") {
		t.Fatalf("trace --last 1 --json: %s", out.String())
	}
	out.Reset()
	if err = traceCLI(state, []string{"--export", "--since", "1h"}, &out, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var b traceBundle
	if err = json.Unmarshal(out.Bytes(), &b); err != nil || len(b.Hook) != 11 || len(validateBundle(b)) > 0 {
		t.Fatalf("export: %v %d %v", err, len(b.Hook), validateBundle(b))
	}
	after, _ := os.ReadFile(filepath.Join(state, traceFileName))
	if !bytes.Equal(before, after) {
		t.Fatal("trace CLI wrote the ring")
	}
	if err = traceCLI(t.TempDir(), nil, io.Discard, now); err != nil {
		t.Fatalf("no ring is an empty trace: %v", err)
	}
}

// The relay's {error, reason} becomes a relay refuse record; an old relay's
// bare {error} still records the refusal.
func TestTraceRecordsRelayRefusal(t *testing.T) {
	for _, c := range []struct {
		answer, reason, field string
	}{
		{`{"error":"invalid_context","reason":"context.agent"}`, "relay.invalid_context", "context.agent"},
		{`{"error":"invalid_context"}`, "relay.invalid_context", ""},
		{`{"error":"something_new","reason":"/etc/passwd"}`, "relay.other", ""},
	} {
		dir := privateTemp(t)
		os.WriteFile(filepath.Join(dir, "phone.json"), []byte(`{"schema":1,"lane":"sandbox","hostId":"host","hostToken":"`+strings.Repeat("a", 43)+`"}`), 0600)
		client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 400, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(c.answer))}, nil
		})}
		r := deliver(dir, client)(t.Context(), Event{"phone", strings.Repeat("e", 64), "attention"})
		q := &queue{trace: newMemoryTrace()}
		q.traceDelivery(item{Event: Event{"phone", strings.Repeat("e", 64), "attention"}}, r, time.Now())
		recs := q.trace.records()
		if len(recs) != 2 || recs[0].Reason != "deliver.relay_refused" || recs[1].Layer != "relay" || recs[1].Reason != c.reason || (recs[1].Data["field"] != nil) != (c.field != "") {
			t.Fatalf("%s: %+v", c.answer, recs)
		}
		for _, rec := range recs {
			if p := validateRecord(rec); p != "" {
				t.Errorf("%s", p)
			}
		}
	}
}

// B3 (iter-20261126-mt-trace2): a route record says whether another Hook
// binary captured the pane's previous routed event, never which binary.
func TestRouteRecordSaysWhetherTheBinaryChanged(t *testing.T) {
	dir := privateTemp(t)
	q, err := openQueue(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.db.Close()
	q.trace = newMemoryTrace()
	socket, f := fakeHcCore(t)
	f.mu.Lock()
	f.terminal = hcTerminal{Address: "t7", Name: "claude-x", State: "live", CreatedMS: 1763540000000, PID: os.Getpid()}
	f.mu.Unlock()
	now := time.Now().UTC().Truncate(time.Second)
	h := agentEventsHandler{dir: dir, q: q, turns: newTracker(), profiles: func() ([]string, error) { return []string{"phone"}, nil },
		now: func() time.Time { return now }, wake: func() {}, wakeInventory: func() {}}
	thread := "a1431400-0000-4000-8000-000000000002"
	session := sessionKey("claude", thread)
	old := runningBinaryDigest
	defer func() { runningBinaryDigest = old }()
	for n, binary := range []string{"a", "a", "b"} {
		runningBinaryDigest = func() (string, bool) { return strings.Repeat(binary, 64), true }
		now = now.Add(time.Minute)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/agent-events", strings.NewReader(`{"agent":"claude","kind":"question","session":"`+session+
			`","title":"Which target `+strconv.Itoa(n)+`?","source":{"agent":"claude","thread":"`+thread+`","parentPid":`+strconv.Itoa(os.Getpid())+
			`,"hcAddress":"t7","hcSocket":"`+socket+`","hcSession":"default"}}`)))
	}
	var got []any
	for _, r := range q.trace.records() {
		if r.Step != "route" {
			continue
		}
		if r.Outcome != "ok" {
			t.Fatalf("route %+v", r)
		}
		for k, v := range r.Data {
			if s, ok := v.(string); ok && strings.Contains(s, strings.Repeat("a", 64)) {
				t.Fatalf("route data names the binary: %s=%v", k, v)
			}
		}
		got = append(got, r.Data["binaryChanged"])
	}
	if want := []any{false, false, true}; !reflect.DeepEqual(got, want) {
		t.Fatalf("binaryChanged %v, want %v", got, want)
	}
}

func traceLine(t *testing.T, r traceRecord) []byte {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTraceReplacesARingItCannotWrite(t *testing.T) {
	for name, deny := range map[string]func(*testing.T, string){"unwritable": traceTestUnwritable, "unappendable": traceTestUnappendable} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, traceFileName)
			now := time.Now()
			if err := os.WriteFile(path, append(traceLine(t, traceRec(now, 0)), '\n'), 0600); err != nil {
				t.Fatal(err)
			}
			deny(t, path)
			s := openTraceStore(dir)
			s.add(traceRec(now, 1))
			s.add(traceRec(now, 2))
			s.close()
			recs, err := readTraceRing(dir)
			if err != nil || len(recs) != 3 {
				t.Fatalf("ring holds %d records (%v), want the old one and both new ones", len(recs), err)
			}
			if err = privatePath(path, false); err != nil {
				t.Fatalf("replaced ring is %v", err)
			}
			again := openTraceStore(dir)
			again.add(traceRec(now, 3))
			again.close()
			if recs, _ = readTraceRing(dir); len(recs) != 4 {
				t.Fatalf("%d records after the next start", len(recs))
			}
		})
	}
}

func TestTraceReplacesARingItCannotRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, traceFileName)
	if err := os.WriteFile(path, append(traceLine(t, traceRec(time.Now(), 0)), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	traceTestUnreadable(t, path)
	s := openTraceStore(dir)
	s.add(traceRec(time.Now(), 1))
	s.close()
	if recs, err := readTraceRing(dir); err != nil || len(recs) != 1 {
		t.Fatalf("ring holds %d records (%v), want the new one", len(recs), err)
	}
	if err := privatePath(path, false); err != nil {
		t.Fatalf("replaced ring is %v", err)
	}
	if st := s.status(); st.Failures == 0 || st.Error == "" {
		t.Fatalf("status %+v", st)
	}
}

func TestTraceWriteFailureIsVisible(t *testing.T) {
	var stderr bytes.Buffer
	defer func(w io.Writer) { traceStderr = w }(traceStderr)
	traceStderr = &stderr
	s := openTraceStore(filepath.Join(t.TempDir(), "missing"))
	s.add(traceRec(time.Now(), 0))
	s.add(traceRec(time.Now(), 1))
	s.close()
	st := s.status()
	if st.Failures == 0 || st.Error != "create_not_found" {
		t.Fatalf("status %+v", st)
	}
	if got := stderr.String(); got != "trace_write_failed: create_not_found\n" {
		t.Fatalf("stderr %q, want one line", got)
	}
	ok := openTraceStore(t.TempDir())
	ok.add(traceRec(time.Now(), 0))
	ok.close()
	if st = ok.status(); st.Failures != 0 || st.Error != "" {
		t.Fatalf("healthy ring status %+v", st)
	}
}

// The App's unlock and lifecycle data codes (iter-20261128-faceid-trace) are
// closed lists in the schema; every code is documented in trace-v1.md.
func TestTraceSchemaUnlockCodesDocumented(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "schema", "trace-v1.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Codes map[string][]any `json:"x-unlock"`
	}
	if err = json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"why", "age_s", "prev", "fail"} {
		if len(schema.Codes[key]) == 0 {
			t.Errorf("x-unlock.%s is missing", key)
		}
	}
	md, _ := os.ReadFile(filepath.Join("testdata", "schema", "trace-v1.md"))
	for _, key := range []string{"why", "prev", "fail"} {
		for _, code := range schema.Codes[key] {
			if !bytes.Contains(md, []byte("`"+code.(string)+"`")) {
				t.Errorf("%s %v is not documented in trace-v1.md", key, code)
			}
		}
	}
}

// The daemon closes the ring on shutdown while goroutines it does not wait for
// (the Rex status watcher) may still trace: a late record is dropped, never a
// send on the closed channel.
func TestTraceStoreAddDuringAndAfterCloseIsDropped(t *testing.T) {
	s := openTraceStore(t.TempDir())
	now := time.Now()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
					s.add(traceRec(now, n))
				}
			}
		}()
	}
	time.Sleep(10 * time.Millisecond)
	s.close()
	s.add(traceRec(now, -1))
	close(stop)
	wg.Wait()
	s.close() // a second close is harmless too
}

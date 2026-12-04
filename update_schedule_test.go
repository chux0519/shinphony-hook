package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var jst = time.FixedZone("JST", 9*3600)

func TestDailyUpdateTimeIsInTheQuietWindowAndSpreadsHosts(t *testing.T) {
	minutes := map[int]bool{}
	for _, host := range []string{"h-alpha", "h-bravo", "h-charlie", "h-delta", "h-echo", "h-foxtrot", "h-golf", "h-hotel"} {
		m := updateDailyMinute(host)
		if m < 0 || m >= 120 {
			t.Fatalf("%s: minute %d outside the window", host, m)
		}
		if updateDailyMinute(host) != m {
			t.Fatalf("%s: minute not stable", host)
		}
		minutes[m] = true
		for _, now := range []time.Time{
			time.Date(2026, 11, 27, 1, 0, 0, 0, jst),
			time.Date(2026, 11, 27, 4, 59, 0, 0, jst),
			time.Date(2026, 11, 27, 18, 0, 0, 0, jst),
		} {
			at := nextDailyUpdate(now, host)
			if !at.After(now) || at.Sub(now) > 24*time.Hour {
				t.Fatalf("%s at %v: next %v", host, now, at)
			}
			local := at.In(jst)
			if since := local.Hour()*60 + local.Minute() - 3*60; since != m {
				t.Fatalf("%s at %v: next %v, want 03:00+%d", host, now, at, m)
			}
		}
	}
	if len(minutes) < 4 {
		t.Fatalf("hosts do not spread: %v", minutes)
	}
}

func TestDailyUpdateTimeFollowsLocalTimeAcrossDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tz database")
	}
	host := "h-dst"
	m := updateDailyMinute(host)
	now := time.Date(2026, 11, 1, 0, 30, 0, 0, ny)
	at := nextDailyUpdate(now, host).In(ny)
	if at.Day() != 1 || at.Hour()*60+at.Minute() != 3*60+m {
		t.Fatalf("next %v, want 2026-11-01 03:00+%d local", at, m)
	}
}

func TestUpdateStartDue(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, jst)
	for _, tc := range []struct {
		name  string
		s     updateState
		found bool
		want  bool
	}{
		{"never-checked", updateState{}, false, true},
		{"healthy-1h", updateState{State: "healthy", Updated: now.Add(-time.Hour).Unix()}, true, false},
		{"healthy-23h", updateState{State: "healthy", Updated: now.Add(-23 * time.Hour).Unix()}, true, false},
		{"healthy-25h", updateState{State: "healthy", Updated: now.Add(-25 * time.Hour).Unix()}, true, true},
		{"server-10-days", updateState{State: "healthy", Updated: now.Add(-240 * time.Hour).Unix()}, true, true},
		{"failed-recently", updateState{State: "failed", Updated: now.Add(-time.Hour).Unix()}, true, true},
		{"interrupted", updateState{State: "checking", Updated: now.Add(-time.Hour).Unix()}, true, true},
		{"clock-behind", updateState{State: "healthy", Updated: now.Add(48 * time.Hour).Unix()}, true, true},
	} {
		if got := updateStartDue(tc.s, tc.found, now); got != tc.want {
			t.Fatalf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

type fakeUpdateClock struct {
	now   time.Time
	waits []time.Time
	limit int
}

func (c *fakeUpdateClock) wait(_ context.Context, until time.Time) bool {
	if len(c.waits) >= c.limit {
		return false
	}
	c.waits = append(c.waits, until)
	if until.After(c.now) {
		c.now = until
	}
	return true
}

type helperCall struct {
	at      time.Time
	trigger string
}

func updateSchedulerFixture(t *testing.T, enabled bool, state *updateState, start time.Time, waits int) (*updateScheduler, *fakeUpdateClock, *[]helperCall) {
	t.Helper()
	dir := privateTemp(t)
	ud := filepath.Join(dir, "updates")
	if err := prepareDir(ud); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(updatePolicy{Enabled: enabled, MetadataURL: "https://updates.example.invalid/metadata", TargetsURL: "https://updates.example.invalid/targets"})
	if err := os.WriteFile(filepath.Join(ud, "policy.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	if state != nil {
		b, _ = json.Marshal(state)
		if err := os.WriteFile(filepath.Join(ud, "state.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	clock := &fakeUpdateClock{now: start, limit: waits}
	calls := &[]helperCall{}
	trace := newMemoryTrace()
	trace.now = func() time.Time { return clock.now }
	u := &updateScheduler{
		dir:   dir,
		now:   func() time.Time { return clock.now },
		wait:  clock.wait,
		host:  func() string { return "h-schedule" },
		trace: trace,
	}
	u.helper = func(ctx context.Context) ([]byte, []byte, error) {
		*calls = append(*calls, helperCall{clock.now, ""})
		out, _ := json.Marshal(updateState{State: "healthy", Sequence: 2026112704, NextCheck: clock.now.Add(6 * time.Hour).Unix(), Updated: clock.now.Unix()})
		_ = os.WriteFile(filepath.Join(ud, "state.json"), out, 0600)
		return append(out, '\n'), nil, nil
	}
	return u, clock, calls
}

func updateRecords(u *updateScheduler) []traceRecord {
	out := []traceRecord{}
	for _, r := range u.trace.records() {
		if r.Step == "update" {
			out = append(out, r)
		}
	}
	return out
}

func TestUpdateSchedulerChecksOnceADayAtTheHostTime(t *testing.T) {
	start := time.Date(2026, 11, 27, 18, 0, 0, 0, jst)
	u, clock, calls := updateSchedulerFixture(t, true, &updateState{State: "healthy", Sequence: 2026112704, Updated: start.Add(-time.Hour).Unix(), NextCheck: start.Add(5 * time.Hour).Unix()}, start, 1+4)
	u.run(context.Background())
	m := updateDailyMinute("h-schedule")
	if len(*calls) != 4 {
		t.Fatalf("helper ran %d times over four days, want 4: %v", len(*calls), *calls)
	}
	for i, c := range *calls {
		want := time.Date(2026, 11, 28+i, 3, m, 0, 0, jst)
		if !c.at.Equal(want) {
			t.Fatalf("check %d at %v, want %v", i, c.at, want)
		}
	}
	recs := updateRecords(u)
	if len(recs) != 4 {
		t.Fatalf("records %v", recs)
	}
	for _, r := range recs {
		if r.Outcome != "ok" || r.Reason != "update.checked" || r.Layer != "hook" || r.Data["trigger"] != "daily" || r.Data["sequence"] != float64(2026112704) {
			t.Fatalf("record %+v", r)
		}
		if !knownTraceReason(r.Layer, r.Step, r.Reason) {
			t.Fatalf("reason %q not in the closed list", r.Reason)
		}
	}
	if !clock.waits[0].Equal(start.Add(updateStartDelay)) {
		t.Fatalf("first wait %v, want the start delay", clock.waits[0])
	}
}

func TestUpdateSchedulerChecksAtStartWhenTheLastCheckIsOld(t *testing.T) {
	start := time.Date(2026, 11, 27, 18, 0, 0, 0, jst)
	u, _, calls := updateSchedulerFixture(t, true, &updateState{State: "healthy", Sequence: 2026111602, Updated: start.Add(-240 * time.Hour).Unix(), NextCheck: start.Add(-239 * time.Hour).Unix()}, start, 1)
	u.run(context.Background())
	if len(*calls) != 1 || !(*calls)[0].at.Equal(start.Add(updateStartDelay)) {
		t.Fatalf("calls %v", *calls)
	}
	recs := updateRecords(u)
	if len(recs) != 1 || recs[0].Reason != "update.checked" || recs[0].Data["trigger"] != "start" {
		t.Fatalf("records %v", recs)
	}
}

func TestUpdateSchedulerChecksAtStartWhenNeverChecked(t *testing.T) {
	start := time.Date(2026, 11, 27, 18, 0, 0, 0, jst)
	u, _, calls := updateSchedulerFixture(t, true, nil, start, 1)
	u.run(context.Background())
	if len(*calls) != 1 {
		t.Fatalf("calls %v", *calls)
	}
}

func TestUpdateSchedulerKeepsTheCooldown(t *testing.T) {
	start := time.Date(2026, 11, 27, 18, 0, 0, 0, jst)
	m := updateDailyMinute("h-schedule")
	daily := time.Date(2026, 11, 28, 3, m, 0, 0, jst)
	u, _, calls := updateSchedulerFixture(t, true, &updateState{State: "healthy", Updated: start.Unix(), NextCheck: daily.Add(time.Hour).Unix()}, start, 2)
	u.run(context.Background())
	if len(*calls) != 0 {
		t.Fatalf("helper ran inside the cooldown: %v", *calls)
	}
	recs := updateRecords(u)
	if len(recs) != 1 || recs[0].Outcome != "skip" || recs[0].Reason != "update.skipped" || recs[0].Data["cause"] != "cooldown" || recs[0].Data["trigger"] != "daily" {
		t.Fatalf("records %v", recs)
	}
}

func TestUpdateSchedulerHonoursThePolicy(t *testing.T) {
	start := time.Date(2026, 11, 27, 18, 0, 0, 0, jst)
	u, _, calls := updateSchedulerFixture(t, false, nil, start, 3)
	u.run(context.Background())
	if len(*calls) != 0 || len(updateRecords(u)) != 0 {
		t.Fatalf("disabled policy: calls %v records %v", *calls, updateRecords(u))
	}
	u, _, calls = updateSchedulerFixture(t, true, nil, start, 3)
	if err := os.WriteFile(filepath.Join(u.dir, "updates-disabled"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	u.run(context.Background())
	if len(*calls) != 0 || len(updateRecords(u)) != 0 {
		t.Fatalf("uninstall marker: calls %v records %v", *calls, updateRecords(u))
	}
	u, _, calls = updateSchedulerFixture(t, true, nil, start, 3)
	if err := os.Remove(filepath.Join(u.dir, "updates", "policy.json")); err != nil {
		t.Fatal(err)
	}
	u.run(context.Background())
	recs := updateRecords(u)
	if len(*calls) != 0 || len(recs) != 3 {
		t.Fatalf("no policy: calls %v records %v", *calls, recs)
	}
	for i, r := range recs {
		want := "daily"
		if i == 0 {
			want = "start"
		}
		if r.Outcome != "skip" || r.Reason != "update.skipped" || r.Data["cause"] != "not_configured" || r.Data["trigger"] != want {
			t.Fatalf("no policy: record %d %+v", i, r)
		}
	}
}

func TestUpdateSchedulerNeverRunsBesideAnotherCheck(t *testing.T) {
	start := time.Date(2026, 11, 27, 18, 0, 0, 0, jst)
	u, _, _ := updateSchedulerFixture(t, true, nil, start, 1)
	unlock, err := lockDir(filepath.Join(u.dir, "updates"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ran := 0
	u.helper = func(context.Context) ([]byte, []byte, error) {
		ran++
		err := checkUpdate(u.dir, u.dir, 0)
		if err == nil {
			return nil, nil, nil
		}
		return nil, []byte(err.Error() + "\n"), errors.New("exit status 1")
	}
	u.run(context.Background())
	recs := updateRecords(u)
	if ran != 1 || len(recs) != 1 || recs[0].Outcome != "skip" || recs[0].Reason != "update.skipped" || recs[0].Data["cause"] != "busy" {
		t.Fatalf("ran %d records %v", ran, recs)
	}
}

func TestUpdateSchedulerTracesAFailureWithoutDetails(t *testing.T) {
	start := time.Date(2026, 11, 27, 18, 0, 0, 0, jst)
	u, _, _ := updateSchedulerFixture(t, true, nil, start, 1)
	secret := "https://user:pa55@updates.example.invalid/metadata/2.root.json?token=abc"
	u.helper = func(context.Context) ([]byte, []byte, error) {
		return nil, []byte("Get \"" + secret + "\": dial tcp: lookup updates.example.invalid: no such host\n"), errors.New("exit status 1")
	}
	u.run(context.Background())
	recs := updateRecords(u)
	if len(recs) != 1 || recs[0].Outcome != "fail" || recs[0].Reason != "update.failed" || recs[0].Data["cause"] != "network" || recs[0].Data["trigger"] != "start" {
		t.Fatalf("records %v", recs)
	}
	b, _ := json.Marshal(recs)
	for _, leak := range []string{"https", "example", "pa55", "token", "root.json"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("trace carries %q: %s", leak, b)
		}
	}
}

func TestUpdateFailureCause(t *testing.T) {
	for msg, want := range map[string]string{
		"update_busy":                          "busy",
		"update_not_configured":                "not_configured",
		"automatic_updates_disabled":           "disabled",
		"invalid_update_state":                 "invalid_state",
		"invalid_update_origin":                "not_configured",
		"release_downgrade_refused":            "downgrade_refused",
		"release_identity_mismatch":            "identity_mismatch",
		"incompatible_release":                 "incompatible_release",
		"update_too_large":                     "download_refused",
		"update_download_refused":              "download_refused",
		"service_unavailable_update_cancelled": "apply_failed",
		"exit status 1":                        "apply_failed",
		"Get \"https://x/y\": dial tcp 10.0.0.1:443: connect: connection refused":         "network",
		"Get \"https://x/y\": context deadline exceeded (Client.Timeout exceeded)":        "timeout",
		"Get \"https://x/y\": tls: failed to verify certificate: x509: unknown authority": "tls",
		"failed to download https://x/timestamp.json, http status code: 503":              "http",
		"expired metadata: timestamp.json is expired":                                     "metadata_expired",
		"signature verification failed: threshold not met":                                "metadata_invalid",
		"Failed to start transient scope unit: Access denied":                             "launch_failed",
		"":                             "other",
		"something nobody planned for": "other",
	} {
		if got := updateFailureCause(msg); got != want {
			t.Errorf("%q: %q, want %q", msg, got, want)
		}
	}
}

func TestServeStartsTheUpdateScheduler(t *testing.T) {
	dir, creds := privateTemp(t), privateTemp(t)
	started := make(chan string, 1)
	old := startUpdateScheduler
	startUpdateScheduler = func(ctx context.Context, dir, creds, exe string, trace *traceStore) {
		started <- creds
	}
	defer func() { startUpdateScheduler = old }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, dir, func(context.Context, Event) result { return result{Code: "accepted"} }, creds)
	}()
	select {
	case got := <-started:
		if got != creds {
			t.Fatalf("scheduler for %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("scheduler not started")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

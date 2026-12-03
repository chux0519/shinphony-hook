package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"net.potafree/shinphony/hook/internal/notifier"
)

const (
	updateWindowStart   = 3 * 60
	updateWindowMinutes = 120
	updateStartDelay    = 2 * time.Minute
	updateStaleAfter    = 24 * time.Hour
	updateWaitStep      = 10 * time.Minute
	updateHelperOutput  = 64 * 1024
)

var errNoSystemdRun = errors.New("systemd_run_unavailable")

func updateDailyMinute(host string) int {
	sum := sha256.Sum256([]byte("shinphony-update\x00" + host))
	return int(binary.BigEndian.Uint64(sum[:8]) % updateWindowMinutes)
}

func nextDailyUpdate(now time.Time, host string) time.Time {
	m := updateWindowStart + updateDailyMinute(host)
	y, mo, d := now.Date()
	for i := 0; i < 3; i++ {
		at := time.Date(y, mo, d+i, m/60, m%60, 0, 0, now.Location())
		if at.After(now) {
			return at
		}
	}
	return now.Add(24 * time.Hour)
}

func updateStartDue(s updateState, found bool, now time.Time) bool {
	if !found || s.State != "healthy" {
		return true
	}
	last := time.Unix(s.Updated, 0)
	return last.After(now.Add(time.Hour)) || now.Sub(last) >= updateStaleAfter
}

type updateScheduler struct {
	dir    string
	now    func() time.Time
	wait   func(context.Context, time.Time) bool
	host   func() string
	helper func(context.Context) ([]byte, []byte, error)
	trace  *traceStore
}

var startUpdateScheduler = func(ctx context.Context, dir, creds, exe string, trace *traceStore) {
	u := &updateScheduler{
		dir:   dir,
		now:   time.Now,
		wait:  wallClockWait,
		host:  func() string { return updateHostKey(creds) },
		trace: trace,
		helper: func(ctx context.Context) ([]byte, []byte, error) {
			return runUpdateHelper(exe, dir, creds)
		},
	}
	go u.run(ctx)
}

func wallClockWait(ctx context.Context, until time.Time) bool {
	for {
		left := time.Until(until)
		if left <= 0 {
			return ctx.Err() == nil
		}
		if left > updateWaitStep {
			left = updateWaitStep
		}
		t := time.NewTimer(left)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
	}
}

func updateHostKey(creds string) string {
	if pairings, err := (notifier.Manager{Directory: creds}).Pairings(); err == nil && len(pairings) > 0 {
		hosts := make([]string, 0, len(pairings))
		for _, p := range pairings {
			hosts = append(hosts, p.Host)
		}
		sort.Strings(hosts)
		return hosts[0]
	}
	if name, err := os.Hostname(); err == nil && name != "" {
		return name
	}
	return creds
}

func (u *updateScheduler) run(ctx context.Context) {
	if !u.wait(ctx, u.now().Add(updateStartDelay)) {
		return
	}
	if s, found := u.state(); updateStartDue(s, found, u.now()) {
		u.check(ctx, "start")
	}
	for {
		if !u.wait(ctx, nextDailyUpdate(u.now(), u.host())) {
			return
		}
		u.check(ctx, "daily")
	}
}

func (u *updateScheduler) state() (updateState, bool) {
	s := updateState{}
	if err := readPrivateJSON(filepath.Join(u.dir, "updates", "state.json"), &s); err != nil {
		return updateState{}, false
	}
	return s, true
}

func (u *updateScheduler) policy() (bool, string) {
	if _, err := os.Lstat(filepath.Join(u.dir, "updates-disabled")); err == nil || !os.IsNotExist(err) {
		return false, ""
	}
	var p updatePolicy
	if readPrivateJSON(filepath.Join(u.dir, "updates", "policy.json"), &p) != nil {
		return false, "not_configured"
	}
	return p.Enabled, ""
}

func (u *updateScheduler) check(ctx context.Context, trigger string) {
	if on, cause := u.policy(); !on {
		if cause != "" {
			u.record("skip", "update.skipped", map[string]any{"trigger": trigger, "cause": cause})
		}
		return
	}
	if s, _ := u.state(); !updateDue(s, 0, u.now()) {
		u.record("skip", "update.skipped", map[string]any{"trigger": trigger, "cause": "cooldown"})
		return
	}
	out, errOut, err := u.helper(ctx)
	if err == nil {
		var s updateState
		if json.Unmarshal(lastLine(out), &s) != nil {
			s, _ = u.state()
		}
		u.record("ok", "update.checked", map[string]any{"trigger": trigger, "sequence": s.Sequence, "installed": sequence()})
		return
	}
	cause := updateFailureCause(string(lastLine(errOut)))
	if len(bytes.TrimSpace(errOut)) == 0 && !strings.HasPrefix(err.Error(), "exit status") {
		cause = "launch_failed"
	}
	if cause == "busy" {
		u.record("skip", "update.skipped", map[string]any{"trigger": trigger, "cause": cause})
		return
	}
	u.record("fail", "update.failed", map[string]any{"trigger": trigger, "cause": cause})
}

func (u *updateScheduler) record(outcome, reason string, data map[string]any) {
	at := u.now()
	tr := &eventTrace{store: u.trace}
	tr.add(at, "update", outcome, reason, data)
	b, _ := json.Marshal(data)
	tr.flush("", append([]byte(reason), b...), at)
}

func lastLine(b []byte) []byte {
	lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	return bytes.TrimSpace(lines[len(lines)-1])
}

func updateFailureCause(msg string) string {
	msg = strings.TrimSpace(msg)
	switch msg {
	case "update_busy":
		return "busy"
	case "update_not_configured", "invalid_update_origin":
		return "not_configured"
	case "automatic_updates_disabled":
		return "disabled"
	case "invalid_update_state":
		return "invalid_state"
	case "release_downgrade_refused":
		return "downgrade_refused"
	case "release_identity_mismatch":
		return "identity_mismatch"
	case "incompatible_release":
		return "incompatible_release"
	case "update_too_large", "update_download_refused", "update_redirect_refused", "unsafe_update_target":
		return "download_refused"
	}
	lower := strings.ToLower(msg)
	contains := func(parts ...string) bool {
		for _, p := range parts {
			if strings.Contains(lower, p) {
				return true
			}
		}
		return false
	}
	switch {
	case msg == "":
		return "other"
	case strings.HasPrefix(msg, "exit status") || strings.HasPrefix(msg, "service_"):
		return "apply_failed"
	case contains("deadline exceeded", "timeout"):
		return "timeout"
	case contains("x509", "tls:"):
		return "tls"
	case contains("http status code"):
		return "http"
	case contains("dial tcp", "no such host", "connection refused", "network is unreachable", "connection reset", "eof"):
		return "network"
	case contains("expired"):
		return "metadata_expired"
	case contains("signature", "threshold"):
		return "metadata_invalid"
	case strings.HasPrefix(msg, "Failed to"):
		return "launch_failed"
	}
	return "other"
}

func runUpdateHelper(exe, dir, creds string) ([]byte, []byte, error) {
	cmd, err := updateHelperCommand(exe, dir, creds, exec.LookPath)
	if err != nil {
		return nil, nil, err
	}
	out := &tailBuffer{limit: updateHelperOutput}
	errOut := &tailBuffer{limit: updateHelperOutput}
	cmd.Stdout, cmd.Stderr = out, errOut
	err = cmd.Run()
	return out.buf, errOut.buf, err
}

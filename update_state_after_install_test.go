package main

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// A failed self-update left updates/state.json at "failed"; a later install
// of this release from the phone (install-service / ensure-service) worked,
// yet `update --json` and the status kept reporting the old failure.
func seedUpdateState(t *testing.T, dir string, s updateState) {
	t.Helper()
	ud := filepath.Join(dir, "updates")
	if err := prepareDir(ud); err != nil {
		t.Fatal(err)
	}
	if err := saveUpdateState(ud, s); err != nil {
		t.Fatal(err)
	}
}

func lastUpdateState(t *testing.T, dir string) map[string]any {
	t.Helper()
	m, err := runUpdateCLI(t, dir, "--json")
	if err != nil {
		t.Fatal(err)
	}
	last, _ := m["last"].(map[string]any)
	return last
}

func TestServiceInstallClearsAnOlderUpdateFailure(t *testing.T) {
	releaseBuild(t, false)
	withSequence(t, "2026120402")
	dir := privateTemp(t)
	next := time.Now().Add(time.Hour).Unix()
	seedUpdateState(t, dir, updateState{State: "failed", Code: "update_failed_previous_service_retained_or_recovery_required", Sequence: 0, NextCheck: next})

	if err := afterServiceInstall(dir, errors.New("service_task_register_failed")); err == nil {
		t.Fatal("the install error must come through")
	}
	if last := lastUpdateState(t, dir); last["state"] != "failed" {
		t.Fatalf("a failed install must not clear the failure: %v", last)
	}

	if err := afterServiceInstall(dir, nil); err != nil {
		t.Fatal(err)
	}
	last := lastUpdateState(t, dir)
	if last["state"] != "healthy" || last["sequence"] != float64(2026120402) {
		t.Fatalf("after a successful install: %v, want healthy at 2026120402", last)
	}
	var s updateState
	if err := readPrivateJSON(filepath.Join(dir, "updates", "state.json"), &s); err != nil || s.Code != "" || s.NextCheck != next {
		t.Fatalf("state.json = %+v, %v: no code left, the next check kept", s, err)
	}
}

func TestServiceInstallKeepsTheFailureOfANewerRelease(t *testing.T) {
	releaseBuild(t, false)
	withSequence(t, "2026120402")
	dir := privateTemp(t)
	seedUpdateState(t, dir, updateState{State: "failed", Code: "update_failed_previous_service_retained_or_recovery_required", Sequence: 2026120501})
	if err := afterServiceInstall(dir, nil); err != nil {
		t.Fatal(err)
	}
	if last := lastUpdateState(t, dir); last["state"] != "failed" || last["sequence"] != float64(2026120501) {
		t.Fatalf("a newer release that failed is still news: %v", last)
	}
}

func TestDevBuildInstallLeavesTheUpdateStateAlone(t *testing.T) {
	releaseBuild(t, false)
	withSequence(t, "0")
	dir := privateTemp(t)
	seedUpdateState(t, dir, updateState{State: "failed", Code: "update_failed_previous_service_retained_or_recovery_required"})
	if err := afterServiceInstall(dir, nil); err != nil {
		t.Fatal(err)
	}
	if last := lastUpdateState(t, dir); last["state"] != "failed" {
		t.Fatalf("a dev build is no release: %v", last)
	}
}

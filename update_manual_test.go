package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func withUpdateClient(t *testing.T, c *http.Client) {
	t.Helper()
	old := updateHTTPClient
	updateHTTPClient = c
	t.Cleanup(func() { updateHTTPClient = old })
}

func withSequence(t *testing.T, s string) {
	t.Helper()
	old := releaseSequence
	releaseSequence = s
	t.Cleanup(func() { releaseSequence = old })
}

func runUpdateCLI(t *testing.T, dir string, args ...string) (map[string]any, error) {
	t.Helper()
	var out bytes.Buffer
	err := updateCLI(dir, dir, args, &out)
	var m map[string]any
	if e := json.Unmarshal(out.Bytes(), &m); e != nil {
		t.Fatalf("%v: output %q is not one JSON object", args, out.String())
	}
	return m, err
}

func TestUpdateCLIUsage(t *testing.T) {
	dir := privateTemp(t)
	for _, args := range [][]string{nil, {"--check"}, {"--now"}, {"--check", "--now", "--json"}, {"--auto", "--json"}, {"--auto", "maybe", "--json"}, {"--json", "x"}} {
		var out bytes.Buffer
		if err := updateCLI(dir, dir, args, &out); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
}

func TestUpdateCLIStatusAndAutoSwitch(t *testing.T) {
	releaseBuild(t, false)
	withSequence(t, "2026113001")
	dir := privateTemp(t)
	m, err := runUpdateCLI(t, dir, "--json")
	if err != nil || m["configured"] != false || m["automatic"] != false || m["installed"] != float64(2026113001) {
		t.Fatalf("status = %v, %v", m, err)
	}
	if _, err = runUpdateCLI(t, dir, "--auto", "off", "--json"); err == nil {
		t.Fatal("switched without a policy")
	}
	p, _ := signedFixture(t, false, false)
	writePolicy(t, dir, p)
	m, err = runUpdateCLI(t, dir, "--auto", "off", "--json")
	if err != nil || m["automatic"] != false {
		t.Fatalf("off = %v, %v", m, err)
	}
	got, _ := readPolicy(t, dir)
	if got.Enabled || got.MetadataURL != p.MetadataURL || got.TargetsURL != p.TargetsURL || !bytes.Equal(got.Root, p.Root) {
		t.Fatalf("policy after off = %+v", got)
	}
	m, _ = runUpdateCLI(t, dir, "--json")
	if m["configured"] != true || m["automatic"] != false {
		t.Fatalf("status = %v", m)
	}
	if m, err = runUpdateCLI(t, dir, "--auto", "on", "--json"); err != nil || m["automatic"] != true {
		t.Fatalf("on = %v, %v", m, err)
	}
	if got, _ = readPolicy(t, dir); !got.Enabled {
		t.Fatal("not enabled")
	}
}

func TestUpdateCLICheckWorksWithAutomaticOffAndDownloadsNothing(t *testing.T) {
	releaseBuild(t, false)
	withSequence(t, "0")
	dir := privateTemp(t)
	p, c := signedFixture(t, false, false)
	p.Enabled = false
	writePolicy(t, dir, p)
	withUpdateClient(t, c)
	m, err := runUpdateCLI(t, dir, "--check", "--json")
	if err != nil || m["installed"] != float64(0) || m["available"] != float64(1) || m["updateAvailable"] != true {
		t.Fatalf("check = %v, %v", m, err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "updates", "targets"))
	if len(entries) != 0 {
		t.Fatalf("check downloaded %v", entries)
	}
	withSequence(t, "5")
	if m, _ = runUpdateCLI(t, dir, "--check", "--json"); m["updateAvailable"] != false {
		t.Fatalf("check = %v", m)
	}
}

func TestUpdateCLICheckRefusesTamperedMetadata(t *testing.T) {
	releaseBuild(t, false)
	dir := privateTemp(t)
	p, c := signedFixture(t, false, true) // expired
	writePolicy(t, dir, p)
	withUpdateClient(t, c)
	if m, err := runUpdateCLI(t, dir, "--check", "--json"); err == nil || m["error"] == nil {
		t.Fatalf("expired metadata accepted: %v", m)
	}
}

func TestUpdateCLINowIgnoresAutomaticOffAndCooldown(t *testing.T) {
	releaseBuild(t, false)
	withSequence(t, "0")
	dir := privateTemp(t)
	p, c := signedFixture(t, false, false)
	p.Enabled = false
	writePolicy(t, dir, p)
	withUpdateClient(t, c)
	if err := saveUpdateState(filepath.Join(dir, "updates"), updateState{State: "healthy", NextCheck: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	// The fixture target is not a real Hook binary: the update gets past the
	// switch and the cooldown, downloads, and stops at the identity check.
	m, err := runUpdateCLI(t, dir, "--now", "--json")
	if err == nil || m["error"] == nil {
		t.Fatalf("now = %v, %v", m, err)
	}
	var s updateState
	if e := readPrivateJSON(filepath.Join(dir, "updates", "state.json"), &s); e != nil || s.State != "failed" {
		t.Fatalf("state = %+v, %v", s, e)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "updates", "targets"))
	if len(entries) == 0 {
		t.Fatal("nothing downloaded")
	}
	// The automatic path still refuses while switched off.
	if err = checkUpdate(dir, dir, 0); err == nil || err.Error() != "automatic_updates_disabled" {
		t.Fatal(err)
	}
}

func TestUpdateCLINowUpToDate(t *testing.T) {
	releaseBuild(t, false)
	withSequence(t, "5")
	dir := privateTemp(t)
	p, c := signedFixture(t, false, false)
	writePolicy(t, dir, p)
	withUpdateClient(t, c)
	m, err := runUpdateCLI(t, dir, "--now", "--json")
	if err != nil || m["updated"] != false || m["installed"] != float64(5) || m["available"] != float64(1) {
		t.Fatalf("now = %v, %v", m, err)
	}
}

func TestUpdateCLINowRespectsUninstall(t *testing.T) {
	releaseBuild(t, false)
	dir := privateTemp(t)
	p, c := signedFixture(t, false, false)
	writePolicy(t, dir, p)
	withUpdateClient(t, c)
	os.WriteFile(filepath.Join(dir, "updates-disabled"), nil, 0600)
	m, err := runUpdateCLI(t, dir, "--now", "--json")
	if err == nil || !strings.Contains(m["error"].(string), "uninstalled") {
		t.Fatalf("now = %v, %v", m, err)
	}
}

// run() rejects long argument lists before dispatch, except for commands
// that validate their own arguments.
func TestUpdateValidatesItsOwnArguments(t *testing.T) {
	for _, cmd := range []string{"update", "pairings", "check-update", "app"} {
		if !validatesOwnArgs(cmd) {
			t.Fatalf("%s is cut off by the generic usage check", cmd)
		}
	}
	if validatesOwnArgs("status") {
		t.Fatal("status takes no arguments")
	}
}

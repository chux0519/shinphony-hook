package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theupdateframework/go-tuf/v2/metadata"
)

func releaseBuild(t *testing.T, on bool) {
	t.Helper()
	old := updateSelfConfigure
	updateSelfConfigure = func() bool { return on }
	t.Cleanup(func() { updateSelfConfigure = old })
}

func readPolicy(t *testing.T, dir string) (updatePolicy, bool) {
	t.Helper()
	var p updatePolicy
	if err := readPrivateJSON(filepath.Join(dir, "updates", "policy.json"), &p); err != nil {
		if os.IsNotExist(err) {
			return p, false
		}
		t.Fatal(err)
	}
	return p, true
}

func writePolicy(t *testing.T, dir string, p updatePolicy) {
	t.Helper()
	if err := prepareDir(filepath.Join(dir, "updates")); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p)
	if err := os.WriteFile(filepath.Join(dir, "updates", "policy.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultUpdatePolicyIsTheShippedRoot(t *testing.T) {
	p := defaultUpdatePolicy()
	want, err := os.ReadFile(filepath.Join("deploy", "root.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !p.Enabled || p.MetadataURL != "https://downloads.potafree.net/agent/stable/metadata/" || p.TargetsURL != "https://downloads.potafree.net/agent/targets/" {
		t.Fatalf("policy %+v", p)
	}
	if !bytes.Equal(bytes.TrimSpace(p.Root), bytes.TrimSpace(want)) {
		t.Fatal("embedded root differs from deploy/root.json")
	}
	root, err := metadata.Root().FromBytes(p.Root)
	if err != nil || root.VerifyDelegate("root", root) != nil {
		t.Fatalf("root does not verify: %v", err)
	}
}

func TestEnsureUpdatesConfiguredWritesTheDefaultOnlyWhenMissing(t *testing.T) {
	releaseBuild(t, true)
	dir := privateTemp(t)
	if err := ensureUpdatesConfigured(dir); err != nil {
		t.Fatal(err)
	}
	p, ok := readPolicy(t, dir)
	if !ok || !p.Enabled || p.MetadataURL != defaultUpdatePolicy().MetadataURL {
		t.Fatalf("policy %+v %v", p, ok)
	}

	off := privateTemp(t)
	writePolicy(t, off, updatePolicy{Enabled: false})
	if err := ensureUpdatesConfigured(off); err != nil {
		t.Fatal(err)
	}
	if p, _ := readPolicy(t, off); p.Enabled || p.MetadataURL != "" {
		t.Fatalf("a disabled policy was overwritten: %+v", p)
	}

	custom := privateTemp(t)
	writePolicy(t, custom, updatePolicy{Enabled: true, MetadataURL: "https://mirror.example.invalid/m/", TargetsURL: "https://mirror.example.invalid/t/"})
	if err := ensureUpdatesConfigured(custom); err != nil {
		t.Fatal(err)
	}
	if p, _ := readPolicy(t, custom); p.MetadataURL != "https://mirror.example.invalid/m/" {
		t.Fatalf("a configured policy was overwritten: %+v", p)
	}

	removed := privateTemp(t)
	if err := os.WriteFile(filepath.Join(removed, "updates-disabled"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := ensureUpdatesConfigured(removed); err != nil {
		t.Fatal(err)
	}
	if _, ok := readPolicy(t, removed); ok {
		t.Fatal("configured after an uninstall")
	}

	releaseBuild(t, false)
	dev := privateTemp(t)
	if err := ensureUpdatesConfigured(dev); err != nil {
		t.Fatal(err)
	}
	if _, ok := readPolicy(t, dev); ok {
		t.Fatal("a dev build configured updates")
	}
}

func TestCheckUpdateConfiguresAMissingPolicy(t *testing.T) {
	releaseBuild(t, true)
	dir := privateTemp(t)
	if err := prepareDir(filepath.Join(dir, "updates")); err != nil {
		t.Fatal(err)
	}
	if err := saveUpdateState(filepath.Join(dir, "updates"), updateState{State: "healthy", NextCheck: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	if err := checkUpdate(dir, dir, 0); err != nil {
		t.Fatalf("check-update on an unconfigured release: %v", err)
	}
	if _, ok := readPolicy(t, dir); !ok {
		t.Fatal("check-update left the install unconfigured")
	}
}

func TestStartUpdateConfiguresAMissingPolicy(t *testing.T) {
	releaseBuild(t, true)
	dir := privateTemp(t)
	if err := startUpdate(dir, dir); err != nil {
		t.Fatal(err)
	}
	if _, ok := readPolicy(t, dir); !ok {
		t.Fatal("start-update left the install unconfigured")
	}
}

func TestEnsureServiceConfiguresUpdates(t *testing.T) {
	releaseBuild(t, true)
	dir := privateTemp(t)
	if err := ensureServiceMode(dir, dir, true); err == nil {
		t.Fatal("no service to update")
	}
	if _, ok := readPolicy(t, dir); !ok {
		t.Fatal("ensure-service left the install unconfigured")
	}
}

func TestStatusSaysWhetherUpdatesAreConfigured(t *testing.T) {
	releaseBuild(t, false)
	dir, creds := privateTemp(t), privateTemp(t)
	old := startUpdateScheduler
	startUpdateScheduler = func(context.Context, string, string, string, *traceStore) {}
	defer func() { startUpdateScheduler = old }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, dir, func(context.Context, Event) result { return result{Code: "accepted"} }, creds)
	}()
	defer func() {
		cancel()
		<-done
	}()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dialLocal(ctx, dir) }}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: time.Second}
	read := func() map[string]any {
		deadline := time.Now().Add(5 * time.Second)
		for {
			resp, err := client.Get("http://local/v1/status")
			if err == nil {
				var s map[string]any
				err = json.NewDecoder(resp.Body).Decode(&s)
				resp.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			if time.Now().After(deadline) {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if s := read(); s["updatesConfigured"] != false {
		t.Fatalf("unconfigured: %v", s["updatesConfigured"])
	}
	writePolicy(t, dir, updatePolicy{Enabled: false})
	if s := read(); s["updatesConfigured"] != true {
		t.Fatalf("configured (disabled): %v", s["updatesConfigured"])
	}
}

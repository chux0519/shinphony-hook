package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
)

//go:embed deploy/root.json
var shippedUpdateRoot []byte

const (
	defaultUpdateMetadataURL = "https://downloads.potafree.net/agent/stable/metadata/"
	defaultUpdateTargetsURL  = "https://downloads.potafree.net/agent/targets/"
)

var updateSelfConfigure = func() bool { return sequence() > 0 }

func defaultUpdatePolicy() updatePolicy {
	return updatePolicy{Enabled: true, MetadataURL: defaultUpdateMetadataURL, TargetsURL: defaultUpdateTargetsURL, Root: json.RawMessage(bytes.TrimSpace(shippedUpdateRoot))}
}

func ensureUpdatesConfigured(dir string) error {
	if !updateSelfConfigure() {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(dir, "updates-disabled")); err == nil || !os.IsNotExist(err) {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(dir, "updates", "policy.json")); err == nil || !os.IsNotExist(err) {
		return nil
	}
	return storeUpdatePolicy(dir, defaultUpdatePolicy(), true)
}

func updatesConfigured(dir string) bool {
	var p updatePolicy
	return readPrivateJSON(filepath.Join(dir, "updates", "policy.json"), &p) == nil
}

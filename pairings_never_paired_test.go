package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A computer that never paired has no credentials directory yet: its list is
// empty, not an error (the Hook App then says "No phone is paired yet").
func TestPairingsNeverPairedIsEmpty(t *testing.T) {
	creds := filepath.Join(privateTemp(t), "credentials")
	var out bytes.Buffer
	if err := pairingsLocal(creds, nil, pairingsJSON, pairingsInput{}, &out); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if strings.TrimSpace(out.String()) != `{"pairings":[]}` {
		t.Fatalf("out = %s", out.String())
	}
	if _, err := os.Stat(creds); !os.IsNotExist(err) {
		t.Fatal("listing created the credentials directory")
	}
	// Nothing to retire there.
	out.Reset()
	if err := pairingsLocal(creds, nil, pairingsRetireOne, pairingsInput{RetireProfiles: []string{"A"}}, &out); err == nil ||
		!strings.Contains(out.String(), `"error":"unknown_profile"`) {
		t.Fatalf("retire = %v, %s", err, out.String())
	}
}

// An unsafe credentials directory is still an error.
func TestPairingsUnsafeDirectoryStaysAnError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	creds := filepath.Join(privateTemp(t), "credentials")
	if err := os.Mkdir(creds, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(creds, 0755); err != nil { // not through the umask
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := pairingsLocal(creds, nil, pairingsJSON, pairingsInput{}, &out); err == nil ||
		!strings.Contains(out.String(), `"error":"pairings_unavailable"`) {
		t.Fatalf("out = %v, %s", err, out.String())
	}
}

//go:build windows

package notifier

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func foreignACE(t *testing.T, path string, dir bool) {
	t.Helper()
	sid, err := currentSID()
	if err != nil {
		t.Fatal(err)
	}
	flags := ""
	if dir {
		flags = "OICI"
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;" + flags + ";FA;;;" + sid.String() + ")(A;" + flags + ";0x1200a9;;;BU)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func pairedStore(t *testing.T) store {
	t.Helper()
	s := store{filepath.Join(t.TempDir(), ".shinphony-notify")}
	if err := s.initialize(); err != nil {
		t.Fatal(err)
	}
	if err := s.saveNew("codex", credential{Schema: 1, Lane: "testflight", Host: "host-1", Token: strings.Repeat("a", 43)}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCredentialsDirWithForeignACEIsRepairedAndRecorded(t *testing.T) {
	s := pairedStore(t)
	foreignACE(t, s.dir, true)
	foreignACE(t, filepath.Join(s.dir, "codex.json"), false)
	var recorded [][]string
	defer SetRepairDirectory(s.dir, func(removed []string, files int) { recorded = append(recorded, removed) })()

	if err := (Manager{Directory: s.dir}).ValidateReset("codex", "testflight", "host-1"); err != nil {
		t.Fatalf("a foreign ACE on the credentials dir is repaired, not refused: %v", err)
	}
	if err := checkPrivate(s.dir, true); err != nil {
		t.Fatalf("dir still unsafe after repair: %v", err)
	}
	if err := checkPrivate(filepath.Join(s.dir, "codex.json"), false); err != nil {
		t.Fatalf("credential still unsafe after repair: %v", err)
	}
	if len(recorded) == 0 {
		t.Fatal("the repair was not recorded")
	}
}

func TestCredentialsDirLoadFailureNamesItsReasonNotAMismatch(t *testing.T) {
	s := pairedStore(t)
	foreignACE(t, s.dir, true)
	err := (Manager{Directory: s.dir}).ValidateReset("codex", "testflight", "host-1")
	if err == nil || errors.Is(err, ErrPairingMismatch) || err.Error() != "credentials_unsafe_acl" {
		t.Fatalf("an unsafe credentials dir must name itself, got %v", err)
	}
	other := pairedStore(t)
	if err = (Manager{Directory: other.dir}).ValidateReset("codex", "testflight", "host-2"); !errors.Is(err, ErrPairingMismatch) {
		t.Fatalf("a different host is a mismatch, got %v", err)
	}
}

func TestCredentialsRepairStaysInsideTheDirectory(t *testing.T) {
	s := pairedStore(t)
	outside := store{filepath.Join(t.TempDir(), "other")}
	if err := outside.initialize(); err != nil {
		t.Fatal(err)
	}
	foreignACE(t, outside.dir, true)
	defer SetRepairDirectory(s.dir, nil)()
	if err := checkPrivate(outside.dir, true); err == nil {
		t.Fatal("a directory outside the credentials dir was repaired")
	}
}

//go:build windows

package notifier

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func setDACL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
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

func setOwner(t *testing.T, path, sid string) {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("changing an owner to Administrators needs an elevated token")
	}
	owner, err := windows.StringToSid(sid)
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, owner, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func descriptor(t *testing.T, path string) (owner string, dacl string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	o, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	s := sd.String()
	return o.String(), s[strings.Index(s, "D:"):]
}

func me(t *testing.T) string {
	t.Helper()
	sid, err := currentSID()
	if err != nil {
		t.Fatal(err)
	}
	return sid.String()
}

func TestNewCredentialsDirInheritsUserOnly(t *testing.T) {
	s := store{filepath.Join(t.TempDir(), ".shinphony-notify")}
	if err := s.initialize(); err != nil {
		t.Fatal(err)
	}
	owner, dacl := descriptor(t, s.dir)
	if owner != me(t) || !strings.HasPrefix(dacl, "D:P") || !strings.Contains(dacl, "(A;OICI;FA;;;"+me(t)+")") {
		t.Fatalf("a new credentials dir must let files inside inherit user-only, got O:%s %s", owner, dacl)
	}
}

func TestCredentialsDirInEveryPrivateFormIsAccepted(t *testing.T) {
	for _, form := range []string{
		"D:P(A;;FA;;;%s)",
		"D:PAI(A;OICI;FA;;;%s)",
		"D:P(A;OICI;FA;;;%s)",
	} {
		s := pairedStore(t)
		sddl := strings.ReplaceAll(form, "%s", me(t))
		setDACL(t, s.dir, sddl)
		defer SetRepairDirectory(s.dir, nil)()
		if err := (Manager{Directory: s.dir}).ValidateReset("codex", "testflight", "host-1"); err != nil {
			t.Fatalf("%s is private and must be accepted: %v", sddl, err)
		}
		if _, dacl := descriptor(t, s.dir); !strings.Contains(dacl, "(A;OICI;FA;;;"+me(t)+")") || !strings.HasPrefix(dacl, "D:P") {
			t.Fatalf("%s was not made canonical, got %s", sddl, dacl)
		}
	}
}

func TestCredentialsFileInheritedFromThePrivateDirIsAccepted(t *testing.T) {
	s := pairedStore(t)
	setDACL(t, s.dir, "D:P(A;OICI;FA;;;"+me(t)+")")
	path := filepath.Join(s.dir, "codex.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = checkPrivate(path, false); err != nil {
		t.Fatalf("a file that inherits only the user's ACE is private: %v", err)
	}
}

func TestAdministratorsOwnedCredentialsDirIsAdopted(t *testing.T) {
	s := pairedStore(t)
	setOwner(t, s.dir, "S-1-5-32-544")
	defer SetRepairDirectory(s.dir, nil)()
	if err := (Manager{Directory: s.dir}).ValidateReset("codex", "testflight", "host-1"); err != nil {
		t.Fatalf("an Administrators-owned dir of an administrator is accepted: %v", err)
	}
	if owner, _ := descriptor(t, s.dir); owner != me(t) {
		t.Fatalf("the dir is handed back to the user, owner %s", owner)
	}
}

func TestAdministratorsOwnedSetupFilesAreAdopted(t *testing.T) {
	s := pairedStore(t)
	setup := filepath.Join(s.dir, "setup-host-0123.json")
	if err := os.WriteFile(setup, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	setOwner(t, setup, "S-1-5-32-544")
	setDACL(t, setup, "D:(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1200a9;;;S-1-5-5-0-1)")
	var recorded []string
	defer SetRepairDirectory(s.dir, func(removed []string, files int) { recorded = append(recorded, removed...) })()
	if err := (Manager{Directory: s.dir}).ValidateReset("codex", "testflight", "host-1"); err != nil {
		t.Fatal(err)
	}
	owner, dacl := descriptor(t, setup)
	if owner != me(t) || dacl != "D:P(A;;FA;;;"+me(t)+")" && dacl != "D:PAI(A;;FA;;;"+me(t)+")" {
		t.Fatalf("an elevated setup file is adopted, got O:%s %s", owner, dacl)
	}
	if len(recorded) == 0 {
		t.Fatal("the adoption was not recorded")
	}
}

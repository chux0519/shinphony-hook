//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func traceTestSetDACL(t *testing.T, path, sddl string) {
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

func traceTestUnwritable(t *testing.T, path string) {
	t.Helper()
	sid, err := currentSID()
	if err != nil {
		t.Fatal(err)
	}
	traceTestSetDACL(t, path, "D:P(A;;FA;;;BA)(A;;FA;;;SY)(A;;0x1200a9;;;"+sid.String()+")")
}

func traceTestUnappendable(t *testing.T, path string) {
	t.Helper()
	sid, err := currentSID()
	if err != nil {
		t.Fatal(err)
	}
	traceTestSetDACL(t, path, "D:P(A;;0x1200a9;;;"+sid.String()+")")
}

func TestWindowsStateDirWithoutAnInheritableEntryIsRepaired(t *testing.T) {
	_, state := repairTestSetup(t)
	repairTestDir(t, state, "")
	sid, err := currentSID()
	if err != nil {
		t.Fatal(err)
	}
	traceTestSetDACL(t, state, "D:P(A;;FA;;;"+sid.String()+")")
	if err = privatePath(state, true); err != nil {
		t.Fatal(err)
	}
	if got := stateDirRepairs.pending; len(got) != 1 || len(got[0].removed) != 1 || got[0].removed[0] != "self" {
		t.Fatalf("noted repairs = %v, want the non-inheritable entry of this account", got)
	}
	path := filepath.Join(state, "new.txt")
	if err = os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = privatePathCheck(path, false); err != nil {
		out, _ := exec.Command("icacls", state).CombinedOutput()
		out2, _ := exec.Command("icacls", path).CombinedOutput()
		t.Fatalf("a file created in the repaired dir is %v\n%s\n%s", err, out, out2)
	}
}

func TestWindowsTraceRingWithAnElevatedDefaultDACLIsReplaced(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, traceFileName)
	if err := os.WriteFile(path, append(traceLine(t, traceRec(time.Now(), 0)), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	traceTestUnwritable(t, path)
	s := openTraceStore(dir)
	s.add(traceRec(time.Now(), 1))
	s.close()
	if err := privatePathCheck(path, false); err != nil {
		t.Fatalf("ring still %v", err)
	}
}

func traceTestUnreadable(t *testing.T, path string) {
	t.Helper()
	traceTestSetDACL(t, path, "D:P(A;;FA;;;SY)")
	if f, err := os.Open(path); err == nil {
		f.Close()
		t.Skip("this token reads a file only SYSTEM may read")
	}
}

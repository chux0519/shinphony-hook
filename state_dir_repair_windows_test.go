//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

const repairTestGroup = "S-1-5-32-545"

func repairTestSDDL(t *testing.T, extra string) *windows.SecurityAttributes {
	t.Helper()
	sid, err := currentSID()
	if err != nil {
		t.Fatal(err)
	}
	aces := "(A;OICI;FA;;;" + sid.String() + ")" + extra
	if len(extra) > 3 && extra[:3] == "(D;" {
		aces = extra + "(A;OICI;FA;;;" + sid.String() + ")"
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P" + aces)
	if err != nil {
		t.Fatal(err)
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
}

func repairTestDir(t *testing.T, path, extra string) {
	t.Helper()
	p, _ := windows.UTF16PtrFromString(path)
	if err := windows.CreateDirectory(p, repairTestSDDL(t, extra)); err != nil {
		t.Fatal(err)
	}
}

func repairTestFile(t *testing.T, path, extra string) {
	t.Helper()
	p, _ := windows.UTF16PtrFromString(path)
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, repairTestSDDL(t, extra), windows.CREATE_NEW, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(h)
}

func repairTestAceCount(t *testing.T, path string) int {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		t.Fatal(err)
	}
	return int(acl.AceCount)
}

func repairTestGroupName(t *testing.T) string {
	t.Helper()
	sid, _ := windows.StringToSid(repairTestGroup)
	name, _, _, err := sid.LookupAccount("")
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func repairTestSetup(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	state := filepath.Join(root, "state")
	t.Cleanup(setPrivateRepairRoots(state))
	t.Cleanup(func() { stateDirRepairs.pending, stateDirRepairs.sink = nil, nil })
	return root, state
}

func TestStateDirWithAnExtraACEIsRepaired(t *testing.T) {
	_, state := repairTestSetup(t)
	repairTestDir(t, state, "(A;OICI;0x1200a9;;;"+repairTestGroup+")")
	if err := privatePath(state, true); err != nil {
		t.Fatalf("privatePath = %v, want the extra ACE removed", err)
	}
	if n := repairTestAceCount(t, state); n != 1 {
		t.Fatalf("ACEs after repair = %d, want 1", n)
	}
	if got, want := stateDirRepairs.pending, []stateDirRepair{{removed: []string{repairTestGroupName(t)}}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("noted repairs = %v, want %v", got, want)
	}
	if err := prepareDir(state); err != nil || len(stateDirRepairs.pending) != 1 {
		t.Fatalf("a repaired dir is not repaired again: %v %v", err, stateDirRepairs.pending)
	}
	db := filepath.Join(state, "state.db")
	repairTestFile(t, db, "(A;;0x1200a9;;;"+repairTestGroup+")")
	if err := privatePath(db, false); err != nil || repairTestAceCount(t, db) != 1 {
		t.Fatalf("file under the state dir: %v", err)
	}
}

func TestStateDirRepairViaPrepareDir(t *testing.T) {
	_, state := repairTestSetup(t)
	repairTestDir(t, state, "(A;OICI;0x1200a9;;;"+repairTestGroup+")")
	if err := prepareDir(state); err != nil {
		t.Fatalf("prepareDir = %v", err)
	}
}

func TestStateDirRepairRefusesOutsideTheRoots(t *testing.T) {
	root, _ := repairTestSetup(t)
	other := filepath.Join(root, "other")
	repairTestDir(t, other, "(A;OICI;0x1200a9;;;"+repairTestGroup+")")
	if err := privatePath(other, true); err == nil || err.Error() != "unsafe_acl" {
		t.Fatalf("privatePath = %v, want unsafe_acl", err)
	}
	if n := repairTestAceCount(t, other); n != 2 || len(stateDirRepairs.pending) != 0 {
		t.Fatalf("a dir outside the roots was changed: %d ACEs", n)
	}
}

func TestStateDirRepairRefusesAReparsePoint(t *testing.T) {
	root, state := repairTestSetup(t)
	target := filepath.Join(root, "target")
	repairTestDir(t, target, "(A;OICI;0x1200a9;;;"+repairTestGroup+")")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", state, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	defer os.Remove(state)
	if err := privatePath(state, true); err == nil || err.Error() != "unsafe_reparse_path" {
		t.Fatalf("privatePath = %v, want unsafe_reparse_path", err)
	}
	if n := repairTestAceCount(t, target); n != 2 || len(stateDirRepairs.pending) != 0 {
		t.Fatalf("the junction's target was changed: %d ACEs", n)
	}
}

func TestStateDirRepairRefusesAHardLinkedFile(t *testing.T) {
	root, state := repairTestSetup(t)
	repairTestDir(t, state, "")
	outside := filepath.Join(root, "outside")
	repairTestFile(t, outside, "(A;;0x1200a9;;;"+repairTestGroup+")")
	inside := filepath.Join(state, "state.db")
	if err := os.Link(outside, inside); err != nil {
		t.Fatal(err)
	}
	if err := privatePath(inside, false); err == nil || err.Error() != "unsafe_acl" {
		t.Fatalf("privatePath = %v, want unsafe_acl", err)
	}
	if n := repairTestAceCount(t, outside); n != 2 {
		t.Fatalf("the linked file was changed: %d ACEs", n)
	}
}

func TestStateDirRepairFailureKeepsTheError(t *testing.T) {
	_, state := repairTestSetup(t)
	repairTestDir(t, state, "(A;OICI;0x1200a9;;;"+repairTestGroup+")")
	previous := windowsSetPrivateDACL
	windowsSetPrivateDACL = func(windows.Handle, *windows.ACL) error { return windows.ERROR_ACCESS_DENIED }
	defer func() { windowsSetPrivateDACL = previous }()
	if err := privatePath(state, true); err == nil || err.Error() != "unsafe_acl" {
		t.Fatalf("privatePath = %v, want unsafe_acl", err)
	}
	if err := prepareDir(state); stateDirectoryError(err).Error() != "unsafe_state_directory_acl" {
		t.Fatalf("prepareDir = %v, want the acl reason", err)
	}
	if n := repairTestAceCount(t, state); n != 2 || len(stateDirRepairs.pending) != 0 {
		t.Fatalf("a failed repair changed or noted something: %d ACEs, %v", n, stateDirRepairs.pending)
	}
}

func repairTestSetOwner(t *testing.T, path string, owner *windows.SID) {
	t.Helper()
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_ADJUST_PRIVILEGES, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	name, _ := windows.UTF16PtrFromString("SeRestorePrivilege")
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		t.Fatal(err)
	}
	enable := windows.Tokenprivileges{PrivilegeCount: 1, Privileges: [1]windows.LUIDAndAttributes{{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}}}
	var previous windows.Tokenprivileges
	var size uint32
	if err := windows.AdjustTokenPrivileges(token, false, &enable, uint32(unsafe.Sizeof(previous)), &previous, &size); err != nil {
		t.Skip("SeRestorePrivilege is needed to give a test folder another owner: ", err)
	}
	defer windows.AdjustTokenPrivileges(token, false, &previous, 0, nil, nil)
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, owner, nil, nil, nil); err != nil {
		t.Skip("cannot give a test folder another owner: ", err)
	}
}

func TestStateDirRepairRefusesAnotherOwner(t *testing.T) {
	_, state := repairTestSetup(t)
	repairTestDir(t, state, "(A;OICI;0x1200a9;;;"+repairTestGroup+")")
	system, _ := windows.StringToSid("S-1-5-18")
	repairTestSetOwner(t, state, system)
	if err := privatePath(state, true); err == nil || err.Error() != "unsafe_owner" {
		t.Fatalf("privatePath = %v, want unsafe_owner", err)
	}
	if n := repairTestAceCount(t, state); n != 2 || len(stateDirRepairs.pending) != 0 {
		t.Fatalf("a folder of another owner was changed: %d ACEs", n)
	}
	if _, err := windowsRepairPrivateACL(state, true); err == nil || err.Error() != "unsafe_owner" {
		t.Fatalf("repair of another owner's folder = %v, want unsafe_owner", err)
	}
}

func TestStateDirRepairAlsoRepairsTheFilesDirectlyInside(t *testing.T) {
	root, state := repairTestSetup(t)
	repairTestDir(t, state, "(A;OICI;0x1200a9;;;"+repairTestGroup+")")
	for _, name := range []string{"service.log", "trace.jsonl"} {
		repairTestFile(t, filepath.Join(state, name), "(A;;0x1200a9;;;"+repairTestGroup+")")
	}
	inherited := filepath.Join(state, "inherited")
	if err := os.WriteFile(inherited, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	clean := filepath.Join(state, "clean")
	repairTestFile(t, clean, "")
	sub := filepath.Join(state, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(sub, "nested")
	repairTestFile(t, nested, "(A;;0x1200a9;;;"+repairTestGroup+")")
	outside := filepath.Join(root, "outside")
	repairTestFile(t, outside, "(A;;0x1200a9;;;"+repairTestGroup+")")
	if err := os.Link(outside, filepath.Join(state, "linked")); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "other")
	repairTestDir(t, other, "(A;OICI;0x1200a9;;;"+repairTestGroup+")")
	if err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(state, "junction"), other).Run(); err != nil {
		t.Fatal(err)
	}
	if err := privatePath(state, true); err != nil {
		t.Fatalf("privatePath = %v", err)
	}
	for path, want := range map[string]int{state: 1, filepath.Join(state, "service.log"): 1, filepath.Join(state, "trace.jsonl"): 1, inherited: 1, clean: 1, nested: 2, outside: 2, other: 2} {
		if n := repairTestAceCount(t, path); n != want {
			t.Errorf("%s: %d ACEs, want %d", path, n, want)
		}
	}
	if got, want := stateDirRepairs.pending, []stateDirRepair{{removed: []string{repairTestGroupName(t)}, files: 2}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("noted repairs = %v, want one record for the dir and its two files %v", got, want)
	}
}

func TestWindowsAdoptPrivateOwnerHandsBackAnAdministratorsFolder(t *testing.T) {
	_, state := repairTestSetup(t)
	repairTestDir(t, state, "")
	administrators, err := windowsAdministratorsSID()
	if err != nil {
		t.Fatal(err)
	}
	repairTestSetOwner(t, state, administrators)
	me, _ := currentSID()
	windowsAdoptPrivateOwner(state, me)
	sd, err := windows.GetNamedSecurityInfo(state, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if owner, _, _ := sd.Owner(); !owner.Equals(me) {
		t.Fatalf("owner = %v, want this account", owner)
	}
}

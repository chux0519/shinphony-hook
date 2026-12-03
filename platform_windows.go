//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"net.potafree/shinphony/hook/internal/winacl"
)

// Elevated SSH tokens can otherwise create SQLite files owned by Administrators.
// Set only this process token's default owner, never weaken an existing ACL.
func privateUmask() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT, &token); err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	owner := struct{ Owner *windows.SID }{user.User.Sid}
	return windows.SetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&owner)), uint32(unsafe.Sizeof(owner)))
}
func currentSID() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return u.User.Sid, nil
}
func attributes() (*windows.SecurityAttributes, error) {
	sid, err := currentSID()
	if err != nil {
		return nil, err
	}
	sd, err := winacl.Descriptor(sid, true)
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}
func noReparse(path string) error {
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		ptr, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return err
		}
		a, err := windows.GetFileAttributes(ptr)
		if err != nil {
			return err
		}
		if a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return errors.New("unsafe_reparse_path")
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return nil
}

// windowsPrivateOwnerAccepted reports whether an owner SID is acceptable for a
// path only this account may use. An elevated administrator process creates
// objects owned by BUILTIN\Administrators rather than by the user (that is the
// default owner of an elevated token), so for an account that is itself an
// administrator the group owner is the same trust boundary: such an account can
// take ownership of anything anyway. A standard user's path must stay owned by
// the user, and SYSTEM or another account never passes.
func windowsPrivateOwnerAccepted(owner, account *windows.SID, administrator bool) bool {
	return winacl.OwnerAccepted(owner, account, administrator)
}

// windowsAdoptPrivateOwner hands a path back to this account when an elevated
// administrator process created it under BUILTIN\Administrators. Changing an
// owner needs SeRestorePrivilege, so the privilege is enabled for this one call
// and the token is put back afterwards; only an elevated token can enable it.
// A refusal is not an error: the owner rule already accepted the path and the
// DACL stays this account's.
func windowsAdoptPrivateOwner(path string, account *windows.SID) {
	winacl.AdoptOwner(path, account)
}

const windowsInheritFlags = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE

func privatePath(path string, dir bool) error {
	err := privatePathCheck(path, dir)
	if err == nil || err.Error() != "unsafe_acl" || !privateRepairAllowed(path) {
		return err
	}
	removed, repairErr := windowsRepairPrivateACL(path, dir)
	if repairErr != nil {
		return err
	}
	if err = privatePathCheck(path, dir); err == nil {
		files := 0
		if dir && privateRepairRoot(path) {
			removed, files = windowsRepairPrivateFiles(path, removed)
		}
		noteStateDirRepair(removed, files)
	}
	return err
}

func windowsRepairPrivateFiles(dir string, removed []string) ([]string, int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return removed, 0
	}
	names := map[string]bool{}
	for _, n := range removed {
		names[n] = true
	}
	files := 0
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if !e.Type().IsRegular() || !privateRepairAllowed(path) {
			continue
		}
		if err = privatePathCheck(path, false); err == nil || err.Error() != "unsafe_acl" {
			continue
		}
		more, err := windowsRepairPrivateACL(path, false)
		if err != nil || privatePathCheck(path, false) != nil {
			continue
		}
		files++
		for _, n := range more {
			names[n] = true
		}
	}
	removed = removed[:0:0]
	for n := range names {
		removed = append(removed, n)
	}
	sort.Strings(removed)
	return removed, files
}

func windowsRepairPrivateACL(path string, dir bool) ([]string, error) {
	if err := noReparse(path); err != nil {
		return nil, err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || (!dir && info.NumberOfLinks != 1) {
		return nil, errors.New("unsafe_path")
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	sid, err := currentSID()
	if err != nil {
		return nil, err
	}
	owner, _, err := sd.Owner()
	if err != nil || !windowsPrivateOwnerAccepted(owner, sid, windowsIsAdministrator()) {
		return nil, errors.New("unsafe_owner")
	}
	removed := map[string]bool{}
	if acl, _, e := sd.DACL(); e == nil && acl != nil {
		for n := uint32(0); n < uint32(acl.AceCount); n++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err = windows.GetAce(acl, n, (**windows.ACCESS_ALLOWED_ACE)(unsafe.Pointer(&ace))); err != nil {
				return nil, err
			}
			if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) && (!dir || ace.Header.AceFlags&windowsInheritFlags == windowsInheritFlags) {
				continue
			}
			removed[windowsAceAccountName(ace, sid)] = true
		}
	}
	want, err := windows.SecurityDescriptorFromString(winacl.DACL(sid, dir))
	if err != nil {
		return nil, err
	}
	dacl, _, err := want.DACL()
	if err != nil {
		return nil, err
	}
	if err = windowsSetPrivateDACL(h, dacl); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(removed))
	for name := range removed {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

var windowsSetPrivateDACL = func(h windows.Handle, dacl *windows.ACL) error {
	return windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func windowsAceAccountName(ace *windows.ACCESS_ALLOWED_ACE, self *windows.SID) string {
	switch ace.Header.AceType {
	case windows.ACCESS_ALLOWED_ACE_TYPE, windows.ACCESS_DENIED_ACE_TYPE:
	default:
		return "unknown"
	}
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if sid.Equals(self) {
		return "self"
	}
	name, _, _, err := sid.LookupAccount("")
	if err != nil || name == "" {
		return "unknown"
	}
	return name
}

func privatePathCheck(path string, dir bool) error {
	if err := noReparse(path); err != nil {
		return err
	}
	s, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if s.IsDir() != dir || (!dir && !s.Mode().IsRegular()) {
		return errors.New("unsafe_path")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	sid, err := currentSID()
	if err != nil {
		return err
	}
	// The owner rule accepts Administrators for an administrator account; the
	// DACL below still has to be this account's alone, with no inherited entry.
	owner, _, err := sd.Owner()
	if err != nil || !windowsPrivateOwnerAccepted(owner, sid, windowsIsAdministrator()) {
		return errors.New("unsafe_owner")
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return errors.New("unsafe_acl")
	}
	for n := uint32(0); n < uint32(acl.AceCount); n++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(acl, n, (**windows.ACCESS_ALLOWED_ACE)(unsafe.Pointer(&ace))); err != nil {
			return err
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) {
			return errors.New("unsafe_acl")
		}
		if dir && ace.Header.AceFlags&windowsInheritFlags != windowsInheritFlags && privateRepairRoot(path) {
			return errors.New("unsafe_acl")
		}
	}
	if !dir {
		p, _ := windows.UTF16PtrFromString(path)
		h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(h)
		var info windows.ByHandleFileInformation
		if err = windows.GetFileInformationByHandle(h, &info); err != nil {
			return err
		}
		if info.NumberOfLinks != 1 {
			return errors.New("unsafe_links")
		}
	}
	if !owner.Equals(sid) {
		// Accepted because this account is an administrator; hand it back so a
		// later non-elevated run sees exactly what it always expects.
		windowsAdoptPrivateOwner(path, sid)
	}
	return nil
}
func prepareDir(dir string) error {
	if !filepath.IsAbs(dir) || strings.HasPrefix(dir, `\\`) {
		return errors.New("local_absolute_path_required")
	}
	if err := noReparse(filepath.Dir(dir)); err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	a, err := attributes()
	if err != nil {
		return err
	}
	if err = windows.CreateDirectory(p, a); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	return privatePath(dir, true)
}
func lockDir(dir string) (func(), error) {
	p, err := windows.UTF16PtrFromString(filepath.Join(dir, "service.lock"))
	if err != nil {
		return nil, err
	}
	a, err := attributes()
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, a, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	if err = privatePath(filepath.Join(dir, "service.lock"), false); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	var ov windows.Overlapped
	if err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov); err != nil {
		windows.CloseHandle(h)
		return nil, errors.New("already_running")
	}
	return func() { windows.CloseHandle(h) }, nil
}

// lockFilePath takes an exclusive lock on one private file without waiting.
// Closing the handle releases it; the file itself stays, so two callers never
// lock different files for the same name.
func lockFilePath(path string) (func(), error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	a, err := attributes()
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, a, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	if err = privatePath(path, false); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	var ov windows.Overlapped
	if err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov); err != nil {
		windows.CloseHandle(h)
		return nil, errRefreshBusy
	}
	return func() { windows.CloseHandle(h) }, nil
}
func createPrivateFile(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	a, err := attributes()
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, windows.FILE_SHARE_READ, a, windows.CREATE_NEW, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
func pipePath(dir string) string {
	sid, _ := currentSID()
	sum := sha256.Sum256([]byte(sid.String() + ":" + strings.ToLower(filepath.Clean(dir))))
	return `\\.\pipe\shinphony-agent-` + hex.EncodeToString(sum[:16])
}
func listenLocal(dir string) (net.Listener, error) {
	sid, err := currentSID()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(pipePath(dir), &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + sid.String() + ")", InputBufferSize: 4096, OutputBufferSize: 4096})
}
func dialLocal(ctx context.Context, dir string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, pipePath(dir))
}

// fileOwnedByCurrentUser: the file's owner SID is this process's user. A
// FileInfo carries no owner on Windows: the path's security info is read.
func fileOwnedByCurrentUser(path string, _ os.FileInfo) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	me, err := currentSID()
	return err == nil && owner.Equals(me)
}

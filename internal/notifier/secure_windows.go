//go:build windows

package notifier

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"net.potafree/shinphony/hook/internal/winacl"
)

var errNotCanonical = errors.New("credentials_not_canonical")

var swept sync.Map

func currentSID() (*windows.SID, error) {
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return nil, e
	}
	return u.User.Sid, nil
}
func checkConfigParents(path string) error { return checkParents(path) }
func privateAttributes(dir bool) (*windows.SecurityAttributes, error) {
	sid, e := currentSID()
	if e != nil {
		return nil, e
	}
	sd, e := winacl.Descriptor(sid, dir)
	if e != nil {
		return nil, e
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}
func checkParents(path string) error {
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		ptr, e := windows.UTF16PtrFromString(p)
		if e != nil {
			return errUnsafe
		}
		a, e := windows.GetFileAttributes(ptr)
		if e != nil || a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || a&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			return errUnsafe
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return nil
}
func checkPrivate(path string, dir bool) error {
	err := checkPrivateOnce(path, dir)
	allowed := repairAllowed(path, dir)
	if err == errNotCanonical && !allowed {
		return nil
	}
	if err == errUnsafeACL || err == errNotCanonical {
		if !allowed {
			return err
		}
		removed, repairErr := repairPrivate(path, dir)
		if repairErr != nil {
			return err
		}
		if err = checkPrivateOnce(path, dir); err == errNotCanonical {
			err = nil
		}
		if err != nil {
			return err
		}
		files := 0
		if !dir {
			files = 1
		}
		if len(removed) > 0 || files > 0 {
			noteRepair(removed, files)
		}
	}
	if err != nil {
		return err
	}
	if dir && allowed {
		sweepPrivateFiles(path)
	}
	return nil
}

func sweepPrivateFiles(dir string) {
	if _, done := swept.LoadOrStore(filepath.Clean(dir), true); done {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	names := map[string]bool{}
	files := 0
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if !e.Type().IsRegular() {
			continue
		}
		if err = checkPrivateOnce(path, false); err != errUnsafeACL && err != errNotCanonical {
			continue
		}
		removed, err := repairPrivate(path, false)
		if err != nil {
			continue
		}
		if err = checkPrivateOnce(path, false); err != nil && err != errNotCanonical {
			continue
		}
		files++
		for _, n := range removed {
			names[n] = true
		}
	}
	if files == 0 {
		return
	}
	removed := make([]string, 0, len(names))
	for n := range names {
		removed = append(removed, n)
	}
	sort.Strings(removed)
	noteRepair(removed, files)
}

func repairPrivate(path string, dir bool) ([]string, error) {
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
		return nil, errUnsafe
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
	if err != nil || !winacl.OwnerAccepted(owner, sid, winacl.IsAdministrator()) {
		return nil, errUnsafeOwner
	}
	names := map[string]bool{}
	if acl, _, e := sd.DACL(); e == nil && acl != nil {
		for n := uint32(0); n < uint32(acl.AceCount); n++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err = windows.GetAce(acl, n, (**windows.ACCESS_ALLOWED_ACE)(unsafe.Pointer(&ace))); err != nil {
				return nil, err
			}
			who := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && who.Equals(sid) {
				continue
			}
			name, _, _, e := who.LookupAccount("")
			if e != nil || name == "" {
				name = "unknown"
			}
			names[name] = true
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
	if err = windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return nil, err
	}
	if !owner.Equals(sid) {
		winacl.AdoptOwner(path, sid)
	}
	removed := make([]string, 0, len(names))
	for name := range names {
		removed = append(removed, name)
	}
	sort.Strings(removed)
	return removed, nil
}
func checkPrivateOnce(path string, dir bool) error {
	if e := checkParents(filepath.Dir(path)); e != nil {
		return e
	}
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return errUnsafe
	}
	a, e := windows.GetFileAttributes(p)
	if e != nil {
		return e
	}
	if a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (a&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir {
		return errUnsafe
	}
	sd, e := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if e != nil {
		return errUnsafe
	}
	sid, e := currentSID()
	if e != nil {
		return errUnsafe
	}
	canonical, e := winacl.Inspect(sd, sid, winacl.IsAdministrator(), dir)
	if e == winacl.ErrOwner {
		return errUnsafeOwner
	}
	if e != nil {
		return errUnsafeACL
	}
	if !canonical {
		return errNotCanonical
	}
	return nil
}
func makePrivateDir(path string) error {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	a, e := privateAttributes(true)
	if e != nil {
		return e
	}
	return windows.CreateDirectory(p, a)
}
func createPrivate(path string) (*os.File, error) {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	a, e := privateAttributes(false)
	if e != nil {
		return nil, e
	}
	h, e := windows.CreateFile(p, windows.GENERIC_WRITE, 0, a, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(h), path), nil
}

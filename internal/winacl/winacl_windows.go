//go:build windows

package winacl

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

const fileAllAccess = 0x1f01ff

var (
	ErrOwner = errors.New("owner")
	ErrACL   = errors.New("acl")
)

func DACL(account *windows.SID, dir bool) string {
	if dir {
		return "D:P(A;OICI;FA;;;" + account.String() + ")"
	}
	return "D:P(A;;FA;;;" + account.String() + ")"
}

func Descriptor(account *windows.SID, dir bool) (*windows.SECURITY_DESCRIPTOR, error) {
	return windows.SecurityDescriptorFromString("O:" + account.String() + DACL(account, dir))
}

func Administrators() (*windows.SID, error) {
	return windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
}

func IsAdministrator() bool {
	admin, err := Administrators()
	if err != nil {
		return false
	}
	groups, err := windows.GetCurrentProcessToken().GetTokenGroups()
	if err != nil {
		return false
	}
	for _, group := range groups.AllGroups() {
		if group.Sid != nil && group.Sid.Equals(admin) {
			return true
		}
	}
	return false
}

func OwnerAccepted(owner, account *windows.SID, administrator bool) bool {
	if owner == nil || account == nil {
		return false
	}
	if owner.Equals(account) {
		return true
	}
	if !administrator {
		return false
	}
	administrators, err := Administrators()
	return err == nil && owner.Equals(administrators)
}

func Inspect(sd *windows.SECURITY_DESCRIPTOR, account *windows.SID, administrator, dir bool) (bool, error) {
	owner, _, err := sd.Owner()
	if err != nil || !OwnerAccepted(owner, account, administrator) {
		return false, ErrOwner
	}
	control, _, err := sd.Control()
	if err != nil {
		return false, ErrACL
	}
	protected := control&windows.SE_DACL_PROTECTED != 0
	if dir && !protected {
		return false, ErrACL
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return false, ErrACL
	}
	canonical := owner.Equals(account) && protected && acl.AceCount == 1
	for n := uint32(0); n < uint32(acl.AceCount); n++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(acl, n, (**windows.ACCESS_ALLOWED_ACE)(unsafe.Pointer(&ace))); err != nil {
			return false, ErrACL
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(account) {
			return false, ErrACL
		}
		want := uint8(0)
		if dir {
			want = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
		}
		if ace.Header.AceFlags != want || ace.Mask != fileAllAccess {
			canonical = false
		}
	}
	return canonical, nil
}

func AdoptOwner(path string, account *windows.SID) {
	if windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, account, nil, nil, nil) == nil {
		return
	}
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_ADJUST_PRIVILEGES, &token); err != nil {
		return
	}
	defer token.Close()
	name, err := windows.UTF16PtrFromString("SeRestorePrivilege")
	if err != nil {
		return
	}
	var luid windows.LUID
	if err = windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		return
	}
	enable := windows.Tokenprivileges{PrivilegeCount: 1, Privileges: [1]windows.LUIDAndAttributes{{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}}}
	var previous windows.Tokenprivileges
	var size uint32
	if err = windows.AdjustTokenPrivileges(token, false, &enable, uint32(unsafe.Sizeof(previous)), &previous, &size); err != nil {
		return
	}
	defer func() { _ = windows.AdjustTokenPrivileges(token, false, &previous, 0, nil, nil) }()
	_ = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, account, nil, nil, nil)
}

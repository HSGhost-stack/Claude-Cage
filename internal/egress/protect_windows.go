//go:build windows

package egress

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// ProtectDir denies programs started for Claude all access to dir and
// everything in it, by the command marker, which runs with network access
// carry too: Cage's own settings (the capability table, grants and tokens)
// cannot be changed by the commands they govern. It needs no
// administrator rights for a folder the user owns, and adding the entry
// again changes nothing.
func ProtectDir(dir string) error {
	marker, err := windows.StringToSid(ProtectedFromSID)
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if denies(dacl, marker) {
		return nil
	}
	entry := windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.DENY_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(marker)},
	}
	updated, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, dacl)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, updated, nil)
}

// denies says acl already has a deny entry for sid.
func denies(acl *windows.ACL, sid *windows.SID) bool {
	if acl == nil {
		return false
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		aceSid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if aceSid.Equals(sid) {
			return true
		}
	}
	return false
}

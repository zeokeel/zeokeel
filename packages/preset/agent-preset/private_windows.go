//go:build windows

// Windows half of the materialized package directory's trust check.
//
// The Go file mode says nothing about a Windows directory's access control: it
// reflects the read-only attribute, so `MkdirAll(root, 0o700)` leaves a mode
// that describes nothing about who may write there, and a parent's inheritable
// ACEs can make `Mode().Perm()` report a write bit for a directory nobody else
// can write to. Judging privacy from it therefore did both things wrong — it
// accepted directories other users could write to and refused private ones. On
// one machine the second case is what made every session start fail with
// "… is not a directory private to the current user".
//
// This check asks the question it means: does the directory's DACL grant a
// write right to a principal every local user belongs to (Everyone,
// Authenticated Users, the built-in Users group)? And because `MkdirAll` never
// touches an existing directory, an ACL that fails the check is repaired first,
// so a directory left behind by an earlier run cannot poison every later start.

package agentpreset

import (
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Write rights: everything that lets a principal add, change, or delete what
// is under the directory (winnt.h spells FILE_ADD_FILE as FILE_WRITE_DATA).
const (
	fileWriteData       = 0x00000002
	fileAppendData      = 0x00000004
	fileAddSubdirectory = fileAppendData
	fileDeleteChild     = 0x00000040
	fileWriteEA         = 0x00000010
	fileWriteAttrs      = 0x00000100
	standardDelete      = 0x00010000
	standardWriteDAC    = 0x00040000
	standardWriteOwner  = 0x00080000
	writeRights         = fileWriteData | fileAppendData | fileDeleteChild |
		fileWriteEA | fileWriteAttrs | standardDelete | standardWriteDAC | standardWriteOwner
)

// procSetEntriesInAcl is SetEntriesInAclW; x/sys declares it but does not
// export it.
var procSetEntriesInAcl = windows.NewLazySystemDLL("advapi32.dll").NewProc("SetEntriesInAclW")

// privateToUser reports whether no other local user can modify a directory this
// FileInfo describes. The DACL check needs a path, so the materializer calls
// checkPrivateDir with the name it already holds; this keeps the shared
// signature for the other call sites.
func privateToUser(info fs.FileInfo) bool {
	if info == nil || !info.IsDir() {
		return false
	}
	named, ok := info.Sys().(interface{ Name() string })
	if !ok || named.Name() == "" {
		// Without a path there is nothing to read the ACL from, and the
		// alternative — trusting a mode that does not describe access — is what
		// this file exists to stop doing.
		return false
	}
	open, err := everybodyCanWrite(named.Name())
	return err == nil && !open
}

// checkPrivateDir is the Windows implementation of "root is a private
// directory": it verifies the DACL and repairs it when an earlier run left a
// broader one behind.
func checkPrivateDir(root string) error {
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", root)
	}
	open, err := everybodyCanWrite(root)
	if err != nil {
		return fmt.Errorf("read the ACL of %s: %w", root, err)
	}
	if !open {
		return nil
	}
	// Tightening cannot make the directory less trustworthy: its contents are
	// verified byte for byte after this, and the name is content-addressed.
	return tightenToUser(root)
}

// tightenToUser replaces the all-users write grants with an owner-only DACL.
func tightenToUser(root string) error {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		return err
	}
	authenticated, err := windows.CreateWellKnownSid(windows.WinAuthenticatedUserSid)
	if err != nil {
		return err
	}
	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		return err
	}
	entries := make([]windows.EXPLICIT_ACCESS, 0, 4)
	for _, sid := range []*windows.SID{everyone, authenticated, users} {
		entries = append(entries, explicitAccess(sid, windows.DENY_ACCESS, writeRights, windows.NO_INHERITANCE))
	}
	// The owner keeps everything, inherited by the files inside.
	entries = append(entries, explicitAccess(user.User.Sid, windows.GRANT_ACCESS,
		windows.GENERIC_ALL, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT))
	var merged *windows.ACL
	if code := setEntriesInAcl(entries, nil, &merged); code != 0 {
		return fmt.Errorf("SetEntriesInAclW: %w", windows.Errno(code))
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(merged)))
	return windows.SetNamedSecurityInfo(root, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, merged, nil)
}

// setEntriesInAcl calls SetEntriesInAclW and returns its Win32 result.
func setEntriesInAcl(entries []windows.EXPLICIT_ACCESS, old *windows.ACL, out **windows.ACL) uint32 {
	if len(entries) == 0 {
		return 0
	}
	result, _, _ := procSetEntriesInAcl.Call(
		uintptr(len(entries)), uintptr(unsafe.Pointer(&entries[0])),
		uintptr(unsafe.Pointer(old)), uintptr(unsafe.Pointer(out)))
	return uint32(result)
}

// explicitAccess packs one EXPLICIT_ACCESS_W for a SID.
func explicitAccess(sid *windows.SID, mode windows.ACCESS_MODE, permissions uint32, inheritance uint32) windows.EXPLICIT_ACCESS {
	return windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.ACCESS_MASK(permissions),
		AccessMode:        mode,
		Inheritance:       inheritance,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}
}

// everybodyCanWrite reports whether the DACL grants a write right to a
// principal every local user belongs to.
func everybodyCanWrite(path string) (bool, error) {
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	if descriptor == nil {
		return false, fmt.Errorf("no security descriptor")
	}
	defer runtime.KeepAlive(descriptor)
	dacl, _, err := descriptor.DACL()
	if err != nil || dacl == nil {
		// A null DACL grants everyone everything.
		return true, nil
	}
	everyone := map[string]bool{}
	for _, kind := range []windows.WELL_KNOWN_SID_TYPE{
		windows.WinWorldSid, windows.WinAuthenticatedUserSid, windows.WinBuiltinUsersSid,
	} {
		if sid, sidErr := windows.CreateWellKnownSid(kind); sidErr == nil {
			everyone[sid.String()] = true
		}
	}
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &ace); err != nil || ace == nil {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		if uint32(ace.Mask)&writeRights == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if everyone[sid.String()] {
			return true, nil
		}
	}
	return false, nil
}

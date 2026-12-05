//go:build windows

// Port of DSH packages/sandbox/sandbox-windows-acl/src/token.ts.
//
// Restricted-token construction: open the current process token, extract its
// logon SID, build the well-known SIDs, and call CreateRestrictedToken with
// the POC's restricting-SID allowlist. Every API call is checked; any failure
// returns with the API name and the exact Win32 code — the original POC
// ignored all of these and silently ran children with the FULL, unrestricted
// token.

package sandboxwindowsacl

import (
	"encoding/binary"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// openCurrentProcessToken opens the current process's access token with the
// rights CreateRestrictedToken requires, through a real OpenProcess handle
// (as DSH does).
func openCurrentProcessToken() (windows.Token, error) {
	pid := windows.GetCurrentProcessId()
	process, err := windows.OpenProcess(PROCESS_QUERY_INFORMATION, false, pid)
	if err != nil || process == 0 {
		return 0, newWin32Error("OpenProcess", lastError(err), fmt.Sprintf("pid %d", pid))
	}
	var token windows.Token
	if err := windows.OpenProcessToken(process, TOKEN_QUERY|TOKEN_DUPLICATE|TOKEN_ADJUST_DEFAULT|TOKEN_ASSIGN_PRIMARY, &token); err != nil {
		code := lastError(err)
		_ = windows.CloseHandle(process) // best-effort on the error path
		return 0, newWin32Error("OpenProcessToken", code, fmt.Sprintf("pid %d", pid))
	}
	if err := windows.CloseHandle(process); err != nil {
		_ = token.Close()
		return 0, newWin32Error("CloseHandle", lastError(err), "OpenProcess process handle")
	}
	if token == 0 {
		return 0, newWin32Error("OpenProcessToken", lastError(nil), "null token handle")
	}
	return token, nil
}

// tokenInformation runs GetTokenInformation's size probe then read, with
// DSH's failure details.
func tokenInformation(token windows.Token, class uint32, label string) ([]byte, error) {
	var needed uint32
	_ = windows.GetTokenInformation(token, class, nil, 0, &needed) // expected to fail with ERROR_INSUFFICIENT_BUFFER
	if needed == 0 {
		return nil, newWin32Error("GetTokenInformation", lastError(nil), label+" size query")
	}
	if class == TokenGroups && needed < TOKEN_GROUPS_OFFSET {
		return nil, newWin32Error("GetTokenInformation", lastError(nil), fmt.Sprintf("implausible TokenGroups size %d", needed))
	}
	buffer := make([]byte, needed)
	if err := windows.GetTokenInformation(token, class, &buffer[0], needed, &needed); err != nil {
		return nil, newWin32Error("GetTokenInformation", lastError(err), label)
	}
	return buffer, nil
}

// findLogonSid finds and copies the token's logon session SID (S-1-5-5-x-y,
// attribute SE_GROUP_LOGON_ID). The restricted token needs it for
// WinSta0/desktop and other per-logon objects; the POC extracts it the same
// way.
func findLogonSid(token windows.Token) (*windows.SID, error) {
	groups, err := tokenInformation(token, TokenGroups, "TokenGroups")
	if err != nil {
		return nil, err
	}
	groupCount := binary.LittleEndian.Uint32(groups)
	entries := unsafe.Slice((*windows.SIDAndAttributes)(unsafe.Pointer(&groups[TOKEN_GROUPS_OFFSET])), groupCount)
	for index, entry := range entries {
		isLogonID := entry.Attributes&SE_GROUP_LOGON_ID == SE_GROUP_LOGON_ID
		if entry.Sid == nil || !isLogonID {
			continue
		}
		if entry.Sid.Len() == 0 {
			return nil, newWin32Error("GetLengthSid", lastError(nil), fmt.Sprintf("logon SID group %d", index))
		}
		copied, err := entry.Sid.Copy()
		if err != nil {
			return nil, newWin32Error("CopySid", lastError(err), fmt.Sprintf("logon SID group %d", index))
		}
		return copied, nil
	}
	return nil, fmt.Errorf("CreateRestrictedToken prerequisite failed: no logon SID found among %d token groups", groupCount)
}

// makeWellKnownSid creates one well-known SID and asserts its validity.
func makeWellKnownSid(kind windows.WELL_KNOWN_SID_TYPE) (*windows.SID, error) {
	sid, err := windows.CreateWellKnownSid(kind)
	if err != nil {
		return nil, newWin32Error("CreateWellKnownSid", lastError(err), fmt.Sprintf("type %d", kind))
	}
	if !sid.IsValid() {
		return nil, newWin32Error("IsValidSid", lastError(nil), fmt.Sprintf("CreateWellKnownSid type %d", kind))
	}
	return sid, nil
}

// setTokenDefaultDaclGrant merges one full-access allow ACE for sid into the
// token's DEFAULT DACL — the DACL every NEW object the token holder creates
// (without an explicit security descriptor) takes. The restricted token
// inherits the user's default DACL verbatim, which names no restricting SID:
// a new anonymous pipe (child stdio) would therefore fail the write pass-2
// check at creation (ERROR_ACCESS_DENIED), breaking every piped-stdio
// grandchild spawn. The merged ACE names a RESTRICTING SID, so each new
// object's own DACL passes pass-2 while object creation itself stays gated
// by the parent container's DACL. Fails closed before the spawn.
func setTokenDefaultDaclGrant(token windows.Token, sid *windows.SID) error {
	buffer, err := tokenInformation(token, TokenDefaultDacl, "TokenDefaultDacl")
	if err != nil {
		return err
	}
	// TOKEN_DEFAULT_DACL { PACL DefaultDacl; } — the ACL lives inside buffer.
	currentDacl := *(**windows.ACL)(unsafe.Pointer(&buffer[0]))
	if currentDacl == nil {
		return errString("setTokenDefaultDaclGrant: the token carries no default DACL to extend")
	}
	var newDacl *windows.ACL
	result := setEntriesInAcl([]windows.EXPLICIT_ACCESS{buildExplicitAccess(sid, GRANT_ACCESS, FILE_ALL_ACCESS, SUB_CONTAINERS_AND_OBJECTS_INHERIT)}, currentDacl, &newDacl)
	if result != ERROR_SUCCESS {
		return newWin32Error("SetEntriesInAclW", result, "default DACL merge")
	}
	if newDacl == nil {
		return newWin32Error("SetEntriesInAclW", result, "null merged default DACL")
	}
	// SetTokenInformation copies the ACL before returning.
	information := struct{ DefaultDacl *windows.ACL }{newDacl}
	if err := windows.SetTokenInformation(token, TokenDefaultDacl, (*byte)(unsafe.Pointer(&information)), uint32(unsafe.Sizeof(information))); err != nil {
		code := lastError(err)
		_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(newDacl)))
		return newWin32Error("SetTokenInformation", code, "TokenDefaultDacl")
	}
	_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(newDacl)))
	return nil
}

// restrictTokenIntegrity lowers the restricted token's integrity level to
// Low (S-1-16-4096), the level grantWrite's mandatory labels are matched
// against; a token left at Medium would ignore them.
func restrictTokenIntegrity(token windows.Token, lowLabelSid *windows.SID) error {
	sidLength := lowLabelSid.Len()
	if sidLength == 0 {
		return newWin32Error("GetLengthSid", lastError(nil), "Low integrity label SID")
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: lowLabelSid, Attributes: SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(token, TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), uint32(TOKEN_MANDATORY_LABEL_SIZE+sidLength)); err != nil {
		return newWin32Error("SetTokenInformation", lastError(err), "TokenIntegrityLevel (Low)")
	}
	return nil
}

// createRestrictedTokenFor creates the write-restricted token with the
// mode-selected restricting list (verified on Win11 26200):
//   - read-only:       [logon SID, EVERYONE]
//   - workspace-write: [logon SID, EVERYONE, workspace SID, optional temp SID]
//
// The logon SID + EVERYONE keep-alive group is shared by both modes: early
// DLL init dies with 0xC0000142 and CNG fails without them. The write SIDs
// join ONLY workspace-write — a standing grant ACE from an earlier
// workspace-write period stays INERT under read-only, while the unrevoked
// ACE keeps the re-upgrade free. Authenticated Users, INTERACTIVE and LOCAL
// are absent from BOTH lists (CIM unavailable; the C:\-root tree-creation and
// Public-tree escapes closed). S-1-2-1 (console logon) is intentionally
// absent. FAILS CLOSED: any failure returns — never spawn unrestricted.
func createRestrictedTokenFor(currentToken windows.Token, logonSid *windows.SID, writeSids []*windows.SID, world *windows.SID, mode string) (windows.Token, error) {
	sids, err := restrictingSidList(mode, logonSid, world, writeSids)
	if err != nil {
		return 0, err
	}
	// SID_AND_ATTRIBUTES[count] (16-byte stride; Attributes stay 0).
	restricting := make([]windows.SIDAndAttributes, len(sids))
	for index, sid := range sids {
		restricting[index].Sid = sid
	}
	var token windows.Token
	if err := createRestrictedToken(currentToken, DISABLE_MAX_PRIVILEGE|WRITE_RESTRICTED, restricting, &token); err != nil {
		return 0, newWin32Error("CreateRestrictedToken", lastError(err), fmt.Sprintf("restricting SIDs: %d", len(restricting)))
	}
	if token == 0 {
		return 0, newWin32Error("CreateRestrictedToken", lastError(nil), "null token handle")
	}
	return token, nil
}

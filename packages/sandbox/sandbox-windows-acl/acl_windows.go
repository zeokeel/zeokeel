//go:build windows

// Port of DSH packages/sandbox/sandbox-windows-acl/src/acl.ts.
//
// ACL editing helpers: grant/revoke a capability SID on a directory via
// SetEntriesInAclW + SetNamedSecurityInfoW (the same calls the POC uses, with
// the failure handling the POC lacks). Every API call is checked and every
// failure is reported with the API name, the exact Win32 code, and the
// affected path.
//
// Each grant applies three edits in ONE SetNamedSecurityInfoW call: the
// capability-SID allow ACE, a Deny ACE that removes the ambient
// FILE_DELETE_CHILD right from the world SID, and a Low no-write-up mandatory
// label (buildLowLabelAcl). The deny is what keeps one granted root out of
// another's reach: Windows also authorizes a delete from the parent
// directory's FILE_DELETE_CHILD right, which the token's write-restricted
// intersection does not reach, and every granted root carries the Low label
// that clears the integrity check.
//
// Concurrency: grants are read-merge-write against the directory's CURRENT
// DACL, and the whole get-merge-set sequence runs under a per-path exclusive
// LockFileEx lock (withPathLock) so concurrent sandbox instances cannot
// clobber each other's ACEs.

package sandboxwindowsacl

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// buildExplicitAccess packs one EXPLICIT_ACCESS_W (48 bytes on x64: perms@0,
// mode@4, inheritance@8, Trustee@16). permissions is the access mask; 0 for
// REVOKE_ACCESS removes every ACE for the trustee. The ambient-delete deny
// narrows inheritance to containers because FILE_DELETE_CHILD is meaningless
// on a file and its bit would otherwise spread through the file's inherited
// mask.
func buildExplicitAccess(sid *windows.SID, mode uint32, permissions uint32, inheritance uint32) windows.EXPLICIT_ACCESS {
	return windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.ACCESS_MASK(permissions),
		AccessMode:        windows.ACCESS_MODE(mode),
		Inheritance:       inheritance,
		Trustee: windows.TRUSTEE{
			MultipleTrusteeOperation: NO_MULTIPLE_TRUSTEE,
			TrusteeForm:              TRUSTEE_IS_SID,
			TrusteeType:              TRUSTEE_IS_UNKNOWN,
			TrusteeValue:             windows.TrusteeValueFromSID(sid),
		},
	}
}

// explicitAccessEntries materializes the portable grant plan (grant_plan.go)
// into the packed records SetEntriesInAclW merges, in the plan's order.
func explicitAccessEntries(entries []grantEntry, capability, world *windows.SID) []windows.EXPLICIT_ACCESS {
	packed := make([]windows.EXPLICIT_ACCESS, 0, len(entries))
	for _, entry := range entries {
		var sid *windows.SID
		switch entry.Trustee {
		case trusteeWorld:
			sid = world
		case trusteeCapability:
			sid = capability
		case trusteeLowLabel:
			// The Low label is an AddMandatoryAce record, never an
			// EXPLICIT_ACCESS entry; a nil trustee keeps a coding error
			// failing loudly in SetEntriesInAclW instead of naming the
			// capability SID.
			sid = nil
		}
		packed = append(packed, buildExplicitAccess(sid, entry.AccessMode, entry.Permissions, entry.Inheritance))
	}
	return packed
}

// withPathLock runs action holding the per-path exclusive lock: CreateFileW
// (OPEN_ALWAYS, shared read/write but NOT delete — a deletable lock file
// could be removed and recreated under the holder), then a one-byte
// LockFileEx (LOCKFILE_EXCLUSIVE_LOCK, zeroed OVERLAPPED = lock from offset 0
// on the synchronous handle), then UnlockFileEx + CloseHandle. Fail-closed:
// open/lock/unlock/close failures return like every other Win32 call in this
// package; an action failure still unlocks (best-effort) and returns the
// original error.
func withPathLock[T any](path string, action func() (T, error)) (T, error) {
	var zero T
	tempPath, err := getTempPath()
	if err != nil {
		return zero, err
	}
	lockPath := lockFilePath(tempPath, path)
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o777); err != nil {
		return zero, err
	}
	name, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return zero, err
	}
	handle, err := windows.CreateFile(name, GENERIC_READ|GENERIC_WRITE, FILE_SHARE_READ|FILE_SHARE_WRITE, nil, OPEN_ALWAYS, 0, 0)
	if err != nil || handle == windows.InvalidHandle || handle == 0 {
		return zero, newWin32Error("CreateFileW", lastError(err), lockPath)
	}
	overlapped := new(windows.Overlapped) // stays zeroed: offset 0, hEvent NULL
	if err := windows.LockFileEx(handle, LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, overlapped); err != nil {
		code := lastError(err)
		_ = windows.CloseHandle(handle) // best-effort on the lock-failure path
		return zero, newWin32Error("LockFileEx", code, lockPath)
	}
	result, actionErr := action()
	if actionErr != nil {
		// Best-effort release on the action-failure path: cleanup failures
		// must not mask the action's error.
		_ = windows.UnlockFileEx(handle, 0, 1, 0, overlapped)
		_ = windows.CloseHandle(handle)
		return zero, actionErr
	}
	if err := windows.UnlockFileEx(handle, 0, 1, 0, overlapped); err != nil {
		code := lastError(err)
		_ = windows.CloseHandle(handle) // best-effort on the unlock-failure path
		return zero, newWin32Error("UnlockFileEx", code, lockPath)
	}
	if err := windows.CloseHandle(handle); err != nil {
		return zero, newWin32Error("CloseHandle", lastError(err), "lock file "+lockPath)
	}
	return result, nil
}

// currentSecurity is the directory's current explicit DACL and mandatory
// label (nil when the directory carries none). x/sys copies the descriptor
// into Go memory and frees the LocalAlloc'd original itself, so — unlike
// DSH — there is no descriptor allocation for the caller to release; the ACL
// pointers stay valid while descriptor is reachable.
type currentSecurity struct {
	descriptor *windows.SECURITY_DESCRIPTOR
	dacl       *windows.ACL
	label      *windows.ACL
}

// readCurrentSecurity reads the directory's DACL and label via
// GetNamedSecurityInfoW.
func readCurrentSecurity(path string) (*currentSecurity, error) {
	descriptor, err := windows.GetNamedSecurityInfo(path, SE_FILE_OBJECT, DACL_SECURITY_INFORMATION|LABEL_SECURITY_INFORMATION)
	if err != nil {
		return nil, newWin32Error("GetNamedSecurityInfoW", win32Code(err), path)
	}
	current := &currentSecurity{descriptor: descriptor}
	if descriptor == nil {
		return current, nil
	}
	if dacl, _, err := descriptor.DACL(); err == nil {
		current.dacl = dacl
	}
	if label, _, err := descriptor.SACL(); err == nil {
		current.label = label
	}
	return current, nil
}

// buildLowLabelAcl builds the Low mandatory label applied with every write
// grant: one SYSTEM_MANDATORY_LABEL_ACE naming lowLabelSid with the
// no-write-up policy, inheriting to subcontainers and objects so later
// children carry the same label. The caller frees the returned ACL with
// LocalFree (SetNamedSecurityInfoW copies it); a half-built ACL is released
// before the error returns.
func buildLowLabelAcl(lowLabelSid *windows.SID) (uintptr, error) {
	sidLength := uint32(lowLabelSid.Len())
	if sidLength == 0 {
		return 0, newWin32Error("GetLengthSid", lastError(nil), "Low mandatory label SID")
	}
	aclLength := ACL_HEADER_SIZE + MANDATORY_ACE_OVERHEAD + sidLength
	acl, err := windows.LocalAlloc(LPTR, aclLength)
	if err != nil || acl == 0 {
		return 0, newWin32Error("LocalAlloc", lastError(err), "Low mandatory label ACL")
	}
	if err := initializeAcl(acl, aclLength, ACL_REVISION); err != nil {
		code := lastError(err)
		_, _ = windows.LocalFree(windows.Handle(acl)) // best-effort on the error path
		return 0, newWin32Error("InitializeAcl", code, "Low mandatory label ACL")
	}
	label := lowLabelEntry()
	if err := addMandatoryAce(acl, label.AclRevision, label.Inheritance, label.Policy, lowLabelSid); err != nil {
		code := lastError(err)
		_, _ = windows.LocalFree(windows.Handle(acl)) // best-effort on the error path
		return 0, newWin32Error("AddMandatoryAce", code, "Low mandatory label ACL")
	}
	return acl, nil
}

// labelEdit is the label half of an apply (acl is set for labelApply).
type labelEdit struct {
	kind labelEditKind
	acl  uintptr
}

// mergeAndApply is the shared tail of grantWrite and revokeWrite: merge
// entries into oldAcl (nil = no explicit DACL yet; SetEntriesInAclW builds
// one from scratch), apply the merged DACL together with the label edit in
// one SetNamedSecurityInfoW call, then free every ACL this call owns —
// checking each call and reporting with the caller's label.
func mergeAndApply(path string, entries []windows.EXPLICIT_ACCESS, oldAcl *windows.ACL, edit labelEdit, label string) error {
	freeLabel := func() {
		if edit.kind == labelApply {
			_, _ = windows.LocalFree(windows.Handle(edit.acl))
		}
	}
	var newAcl *windows.ACL
	if result := setEntriesInAcl(entries, oldAcl, &newAcl); result != ERROR_SUCCESS {
		freeLabel()
		return newWin32Error("SetEntriesInAclW", result, fmt.Sprintf("%s(%s)", label, path))
	}
	if newAcl == nil {
		freeLabel()
		return newWin32Error("SetEntriesInAclW", lastError(nil), fmt.Sprintf("%s(%s): null new ACL", label, path))
	}
	information := windows.SECURITY_INFORMATION(DACL_SECURITY_INFORMATION | LABEL_SECURITY_INFORMATION)
	if edit.kind == labelKeep {
		information = DACL_SECURITY_INFORMATION
	}
	var sacl *windows.ACL
	if edit.kind == labelApply {
		sacl = aclFromAddress(edit.acl)
	}
	applyErr := windows.SetNamedSecurityInfo(path, SE_FILE_OBJECT, information, nil, nil, newAcl, sacl)
	freedNew, freeNewErr := windows.LocalFree(windows.Handle(unsafe.Pointer(newAcl)))
	var freedLabel windows.Handle
	var freeLabelErr error
	if edit.kind == labelApply {
		freedLabel, freeLabelErr = windows.LocalFree(windows.Handle(edit.acl))
	}
	if applyErr != nil {
		return newWin32Error("SetNamedSecurityInfoW", win32Code(applyErr), fmt.Sprintf("%s(%s)", label, path))
	}
	if freedNew != 0 {
		return newWin32Error("LocalFree", lastError(freeNewErr), fmt.Sprintf("%s(%s) new ACL", label, path))
	}
	if freedLabel != 0 {
		return newWin32Error("LocalFree", lastError(freeLabelErr), fmt.Sprintf("%s(%s) label ACL", label, path))
	}
	return nil
}

// grantWrite grants GRANT_MASK (Write+Delete, displays as "Modify") to the
// capability SID on path, denies the world SID the ambient
// FILE_DELETE_CHILD right, and applies the Low mandatory label — one merge.
// The deny inherits to containers only: the right is evaluated on
// directories, and inheriting its bit onto files would deny every
// FILE_ALL_ACCESS/GENERIC_ALL open inside the root. The capability ACE's
// DELETE bit is then the only delete authority inside the root.
//
// Idempotent: the exact ACE, deny, and label together SKIP the
// SetNamedSecurityInfoW apply, which would otherwise re-propagate the
// identical descriptor across the whole tree (eager inheritance; minutes on
// large workspaces). Otherwise read-merge-write, so pre-existing explicit
// ACEs survive. Runs under the per-path lock. The directory must be owned by
// the caller AND grant WRITE_OWNER (the label lives in the SACL).
func grantWrite(path string, sid, lowLabelSid, worldSid *windows.SID) error {
	_, err := withPathLock(path, func() (struct{}, error) {
		current, err := readCurrentSecurity(path)
		if err != nil {
			return struct{}{}, err
		}
		if grantIsStanding(aclView(current.dacl), aclView(current.label), sidBytes(sid), sidBytes(lowLabelSid), sidBytes(worldSid)) {
			// The exact ACE, deny, and label stand: nothing to apply.
			return struct{}{}, nil
		}
		label, err := buildLowLabelAcl(lowLabelSid)
		if err != nil {
			return struct{}{}, err
		}
		err = mergeAndApply(path, explicitAccessEntries(grantWriteEntries(), sid, worldSid),
			current.dacl, labelEdit{kind: labelApply, acl: label}, "grantWrite")
		keepAlive(current)
		return struct{}{}, err
	})
	return err
}

// revokeWrite removes every ACE for the capability SID from the directory
// DACL (REVOKE_ACCESS merge — other entries are preserved). The shared Low
// label is cleared only when no other capability grant remains on the
// directory. It reports whether an ACE removal was attempted (false when the
// directory carries no DACL at all). Runs under the per-path lock.
func revokeWrite(path string, sid *windows.SID) (bool, error) {
	return withPathLock(path, func() (bool, error) {
		current, err := readCurrentSecurity(path)
		if err != nil {
			return false, err
		}
		if current.dacl == nil {
			return false, nil
		}
		edit := labelEdit{kind: revokeLabelEdit(aclView(current.dacl), sidBytes(sid))}
		err = mergeAndApply(path, explicitAccessEntries(revokeWriteEntries(), sid, nil),
			current.dacl, edit, "revokeWrite")
		keepAlive(current)
		return err == nil, err
	})
}

// keepAlive keeps the Go-heap descriptor (which owns the DACL/label memory)
// reachable until the native calls that read it have returned.
func keepAlive(current *currentSecurity) { runtime.KeepAlive(current) }

// aclFromAddress views a LocalAlloc'd native ACL address as an ACL pointer.
func aclFromAddress(address uintptr) *windows.ACL {
	return *(**windows.ACL)(unsafe.Pointer(&address))
}

// Pure halves of DSH packages/sandbox/sandbox-windows-acl/src/acl.ts and
// src/ffi.ts: the ACL walks (hasExactEntry, hasForeignGrant, sameSidAt), the
// lock-file path, and the grant/revoke plans. DSH reads these fields through
// koffi.decode at pointer offsets; here they read a byte view of the native
// ACL (see aclView in acl_windows.go), with bounds checks where DSH would read
// past a malformed record.

package sandboxwindowsacl

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// maxPlausibleAclSize bounds the ACL header size before any walk.
const maxPlausibleAclSize = 1_048_576

func readUint8(buffer []byte, offset int) (byte, bool) {
	if offset < 0 || offset >= len(buffer) {
		return 0, false
	}
	return buffer[offset], true
}

func readUint16(buffer []byte, offset int) (uint16, bool) {
	if offset < 0 || offset+2 > len(buffer) {
		return 0, false
	}
	return binary.LittleEndian.Uint16(buffer[offset:]), true
}

func readUint32(buffer []byte, offset int) (uint32, bool) {
	if offset < 0 || offset+4 > len(buffer) {
		return 0, false
	}
	return binary.LittleEndian.Uint32(buffer[offset:]), true
}

// sameSidAt compares two in-memory SID records without allocating strings:
// true when revision, authority, and every sub-authority match.
func sameSidAt(left []byte, leftOffset int, right []byte, rightOffset int) bool {
	leftRevision, ok1 := readUint8(left, leftOffset)
	rightRevision, ok2 := readUint8(right, rightOffset)
	if !ok1 || !ok2 || leftRevision != rightRevision {
		return false
	}
	leftCount, ok1 := readUint8(left, leftOffset+1)
	rightCount, ok2 := readUint8(right, rightOffset+1)
	if !ok1 || !ok2 || leftCount != rightCount || leftCount > SID_MAX_SUB_AUTHORITIES {
		return false
	}
	for index := 0; index < 6; index++ {
		a, ok1 := readUint8(left, leftOffset+2+index)
		b, ok2 := readUint8(right, rightOffset+2+index)
		if !ok1 || !ok2 || a != b {
			return false
		}
	}
	for index := 0; index < int(leftCount); index++ {
		a, ok1 := readUint32(left, leftOffset+8+index*4)
		b, ok2 := readUint32(right, rightOffset+8+index*4)
		if !ok1 || !ok2 || a != b {
			return false
		}
	}
	return true
}

// aclWalk yields every ACE offset of a plausible ACL; ok is false for a
// malformed header or a lying ACE size (the callers' "implausible" fallback).
func aclWalk(acl []byte, visit func(offset int) bool) (ok bool) {
	aclSize, ok1 := readUint16(acl, 2)
	aceCount, ok2 := readUint16(acl, 4)
	if !ok1 || !ok2 || aclSize < 8 || int(aclSize) > maxPlausibleAclSize {
		return false
	}
	offset := 8 // the first ACE follows the 8-byte ACL header
	for index := 0; index < int(aceCount); index++ {
		// ACE_HEADER: AceType@0, AceFlags@1, AceSize@2 (WORD); Mask@4, inline SID@8.
		aceSize, ok := readUint16(acl, offset+2)
		if !ok || aceSize < 8 || offset+int(aceSize) > int(aclSize) {
			return false
		}
		if visit(offset) {
			return true
		}
		offset += int(aceSize)
	}
	return true
}

// hasExactEntry reports whether the ACL already carries the EXACT entry
// (aceType, inheritance, mask, trustee SID). The ACE's SID is INLINE
// (embedded after the 4-byte mask), so it is compared field-by-field against
// the trustee SID. Allowed and denied ACEs share the Mask@4/SID@8 layout. A
// malformed header reads as "no exact entry" so the caller falls back to the
// merge-apply path, which owns the robust failure handling.
func hasExactEntry(acl []byte, aceType, inheritance byte, mask uint32, sid []byte) bool {
	found := false
	aclWalk(acl, func(offset int) bool {
		kind, _ := readUint8(acl, offset)
		flags, _ := readUint8(acl, offset+1)
		aceMask, ok := readUint32(acl, offset+4)
		if ok && kind == aceType && flags == inheritance && aceMask == mask && sameSidAt(acl, offset+8, sid, 0) {
			found = true
			return true
		}
		return false
	})
	return found
}

// hasExactGrant: the Allow ACE for GRANT_MASK naming the capability SID.
func hasExactGrant(dacl, sid []byte) bool {
	return hasExactEntry(dacl, ACCESS_ALLOWED_ACE_TYPE, SUB_CONTAINERS_AND_OBJECTS_INHERIT, GRANT_MASK, sid)
}

// hasExactDeny: the container-inherited Deny ACE for FILE_DELETE_CHILD naming
// the world SID. It is part of the idempotent skip, so a root granted by an
// earlier build receives the deny on its next provision.
func hasExactDeny(dacl, worldSid []byte) bool {
	return hasExactEntry(dacl, ACCESS_DENIED_ACE_TYPE, CONTAINER_INHERIT_ACE, FILE_DELETE_CHILD, worldSid)
}

// hasExactLabel: the label ACL already carries the EXACT label this module
// would add (mandatory-label ACE, OI|CI inheritance, no-write-up policy, the
// Low SID).
func hasExactLabel(labelAcl, lowLabelSid []byte) bool {
	return hasExactEntry(labelAcl, SYSTEM_MANDATORY_LABEL_ACE_TYPE, SUB_CONTAINERS_AND_OBJECTS_INHERIT, SYSTEM_MANDATORY_LABEL_NO_WRITE_UP, lowLabelSid)
}

// hasForeignGrant reports whether a capability grant for a SID OTHER than
// sid stands on this DACL — the condition under which a revoke must leave
// the shared Low label in place.
func hasForeignGrant(dacl, sid []byte) bool {
	found := false
	if !aclWalk(dacl, func(offset int) bool {
		kind, _ := readUint8(dacl, offset)
		mask, ok := readUint32(dacl, offset+4)
		if ok && kind == ACCESS_ALLOWED_ACE_TYPE && mask == GRANT_MASK && !sameSidAt(dacl, offset+8, sid, 0) {
			found = true
			return true
		}
		return false
	}) {
		return false // implausible: leave the label alone
	}
	return found
}

// grantIsStanding reports whether grantWrite can skip the apply: the exact
// ACE, deny, and label already stand (nil = the directory carries none).
func grantIsStanding(dacl, labelAcl, sid, lowLabelSid, worldSid []byte) bool {
	return dacl != nil && labelAcl != nil &&
		hasExactGrant(dacl, sid) && hasExactDeny(dacl, worldSid) && hasExactLabel(labelAcl, lowLabelSid)
}

// labelEditKind is the mandatory-label half of an apply: set the given label
// ACL, clear the label, or leave it untouched. `clear` is what a revoke does
// when the directory carries no other capability grant; `keep` is what it
// does while another grant still relies on the shared Low level.
type labelEditKind int

const (
	labelApply labelEditKind = iota
	labelClear
	labelKeep
)

// revokeLabelEdit picks the revoke's label edit.
func revokeLabelEdit(dacl, sid []byte) labelEditKind {
	if hasForeignGrant(dacl, sid) {
		return labelKeep
	}
	return labelClear
}

// lockFilePath is the one lock file per protected path:
// `<GetTempPathW()>\dsh-acl-locks\<first 16 hex of sha256(lowercased path)>.lock`.
// The lock root derives from GetTempPathW (never from runner argv or
// DSH_HOME), and the lowercasing maps Windows's case-insensitive path
// spellings onto one lock.
func lockFilePath(tempPath, path string) string {
	digest := sha256.Sum256([]byte(strings.ToLower(path)))
	return filepath.Join(tempPath, "dsh-acl-locks", hex.EncodeToString(digest[:])[:16]+".lock")
}

// restrictingSidList selects the restricted token's restricting list:
//   - read-only:       [logon SID, EVERYONE]
//   - workspace-write: [logon SID, EVERYONE, workspace SID, optional temp SID]
//
// See createRestrictedToken (token_windows.go) for the verified rationale.
func restrictingSidList[T any](mode string, logon, world T, writeSids []T) ([]T, error) {
	if mode == "read-only" {
		return []T{logon, world}, nil
	}
	if len(writeSids) == 0 {
		return nil, errString("createRestrictedToken: workspace-write restricting list requires at least one write SID")
	}
	return append([]T{logon, world}, writeSids...), nil
}

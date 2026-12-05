// Port of the grant/revoke entry shape of DSH
// packages/sandbox/sandbox-windows-acl/src/acl.ts (grantWrite, revokeWrite,
// and buildLowLabelAcl). DSH packs the records inline with Buffer writes; here
// one portable planner states the shape and the Windows path materializes it,
// so the exact entry order, access modes, masks, and inheritance flags are
// comparable byte-for-byte on a host without Win32.

package sandboxwindowsacl

import (
	"fmt"
	"strings"
)

// grantTrustee names which SID one packed EXPLICIT_ACCESS_W record names.
type grantTrustee int

const (
	// trusteeCapability is the sandbox's capability (workspace/temp) SID.
	trusteeCapability grantTrustee = iota
	// trusteeWorld is the Everyone SID the ambient-delete deny names.
	trusteeWorld
	// trusteeLowLabel is the Low integrity SID the mandatory label names.
	trusteeLowLabel
)

// String is the trustee name used by the golden shape.
func (t grantTrustee) String() string {
	switch t {
	case trusteeWorld:
		return "world"
	case trusteeLowLabel:
		return "low-label"
	default:
		return "capability"
	}
}

// grantEntry is one EXPLICIT_ACCESS_W record: permissions@0, mode@4,
// inheritance@8, trustee SID@40.
type grantEntry struct {
	Trustee     grantTrustee
	AccessMode  uint32
	Permissions uint32
	Inheritance uint32
}

func accessModeName(mode uint32) string {
	switch mode {
	case GRANT_ACCESS:
		return "GRANT_ACCESS"
	case DENY_ACCESS:
		return "DENY_ACCESS"
	case REVOKE_ACCESS:
		return "REVOKE_ACCESS"
	default:
		return fmt.Sprintf("ACCESS_MODE(%d)", mode)
	}
}

func inheritanceName(inheritance uint32) string {
	switch inheritance {
	case SUB_CONTAINERS_AND_OBJECTS_INHERIT:
		return "SUB_CONTAINERS_AND_OBJECTS_INHERIT"
	case CONTAINER_INHERIT_ACE:
		return "CONTAINER_INHERIT_ACE"
	default:
		return fmt.Sprintf("INHERIT(%#x)", inheritance)
	}
}

// String renders one entry the way the DSH golden does.
func (e grantEntry) String() string {
	return fmt.Sprintf("%s %s 0x%08x %s(%#x)",
		e.Trustee, accessModeName(e.AccessMode), e.Permissions,
		inheritanceName(e.Inheritance), e.Inheritance)
}

// grantWriteEntries is grantWrite's single merge, in DSH's order: the
// ambient-delete deny first, then the capability write grant.
func grantWriteEntries() []grantEntry {
	return []grantEntry{
		{Trustee: trusteeWorld, AccessMode: DENY_ACCESS, Permissions: FILE_DELETE_CHILD, Inheritance: CONTAINER_INHERIT_ACE},
		{Trustee: trusteeCapability, AccessMode: GRANT_ACCESS, Permissions: GRANT_MASK, Inheritance: SUB_CONTAINERS_AND_OBJECTS_INHERIT},
	}
}

// revokeWriteEntries is revokeWrite's REVOKE_ACCESS merge: mask 0 removes
// every ACE for the trustee, and other entries are preserved by the merge.
func revokeWriteEntries() []grantEntry {
	return []grantEntry{
		{Trustee: trusteeCapability, AccessMode: REVOKE_ACCESS, Permissions: 0, Inheritance: SUB_CONTAINERS_AND_OBJECTS_INHERIT},
	}
}

// mandatoryLabelEntry is the Low mandatory label applied with every write
// grant: one SYSTEM_MANDATORY_LABEL_ACE with the no-write-up policy,
// inheriting to subcontainers and objects.
type mandatoryLabelEntry struct {
	Trustee     grantTrustee
	Policy      uint32
	Inheritance uint32
	AceType     uint32
	AclRevision uint32
}

// lowLabelEntry is buildLowLabelAcl's single ACE.
func lowLabelEntry() mandatoryLabelEntry {
	return mandatoryLabelEntry{
		Trustee:     trusteeLowLabel,
		Policy:      SYSTEM_MANDATORY_LABEL_NO_WRITE_UP,
		Inheritance: SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		AceType:     SYSTEM_MANDATORY_LABEL_ACE_TYPE,
		AclRevision: ACL_REVISION,
	}
}

func (e mandatoryLabelEntry) String() string {
	policy := fmt.Sprintf("POLICY(%#x)", e.Policy)
	if e.Policy == SYSTEM_MANDATORY_LABEL_NO_WRITE_UP {
		policy = "NO_WRITE_UP"
	}
	return fmt.Sprintf("%s %s %s(%#x) ace=%s(%#x) acl-revision=%d",
		e.Trustee, policy, inheritanceName(e.Inheritance), e.Inheritance,
		"SYSTEM_MANDATORY_LABEL_ACE_TYPE", e.AceType, e.AclRevision)
}

// grantShape renders the complete grant/revoke shape this module applies; it
// is the text compared against testdata/grant-plan.golden.
func grantShape() string {
	var out strings.Builder
	out.WriteString("grantWrite\n")
	for _, entry := range grantWriteEntries() {
		out.WriteString("  " + entry.String() + "\n")
	}
	out.WriteString("label\n")
	out.WriteString("  " + lowLabelEntry().String() + "\n")
	out.WriteString("revokeWrite\n")
	for _, entry := range revokeWriteEntries() {
		out.WriteString("  " + entry.String() + "\n")
	}
	return out.String()
}

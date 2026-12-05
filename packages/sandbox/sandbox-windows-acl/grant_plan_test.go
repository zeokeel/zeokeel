// Verifies the ACL grant/revoke shape against a golden sample. Every entry
// field below is transcribed from DSH
// packages/sandbox/sandbox-windows-acl/src/acl.ts (grantWrite, revokeWrite,
// and buildLowLabelAcl) and src/win32-abi.ts; the test is the Linux-side
// equivalent of DSH's acl.spec.ts assertions on the packed EXPLICIT_ACCESS_W
// records, which otherwise need a Windows host.

package sandboxwindowsacl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGrantShapeMatchesTheDSHGolden(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "grant-plan.golden"))
	if err != nil {
		t.Fatal(err)
	}
	got := grantShape()
	if got != string(want) {
		t.Fatalf("grant shape differs from the golden sample:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestGrantWriteMergesTheDenyBeforeTheCapabilityGrant(t *testing.T) {
	entries := grantWriteEntries()
	if len(entries) != 2 {
		t.Fatalf("%d entries", len(entries))
	}
	deny, grant := entries[0], entries[1]
	if deny.Trustee != trusteeWorld || deny.AccessMode != DENY_ACCESS ||
		deny.Permissions != FILE_DELETE_CHILD || deny.Inheritance != CONTAINER_INHERIT_ACE {
		t.Fatalf("deny entry %+v", deny)
	}
	// The deny inherits to containers only: FILE_DELETE_CHILD is meaningless
	// on a file, and its bit would otherwise spread through a file's
	// inherited mask and deny every FILE_ALL_ACCESS open inside the root.
	if deny.Inheritance&SUB_CONTAINERS_AND_OBJECTS_INHERIT == SUB_CONTAINERS_AND_OBJECTS_INHERIT {
		t.Fatal("the ambient-delete deny must not inherit to objects")
	}
	if grant.Trustee != trusteeCapability || grant.AccessMode != GRANT_ACCESS ||
		grant.Permissions != GRANT_MASK || grant.Inheritance != SUB_CONTAINERS_AND_OBJECTS_INHERIT {
		t.Fatalf("grant entry %+v", grant)
	}
	// The grant is Write+Delete, displays as "Modify", and excludes DACL and
	// ownership writes.
	if grant.Permissions != 0x00110156 || grant.Permissions&DELETE == 0 || grant.Permissions&FILE_DELETE_CHILD == 0 {
		t.Fatalf("grant mask %#x", grant.Permissions)
	}
	for _, excluded := range []uint32{0x00040000, 0x00080000, STANDARD_RIGHTS_WRITE} {
		if grant.Permissions&excluded != 0 {
			t.Fatalf("grant mask %#x includes %#x", grant.Permissions, excluded)
		}
	}
}

func TestRevokeWriteRemovesOnlyTheCapabilitySid(t *testing.T) {
	entries := revokeWriteEntries()
	if len(entries) != 1 {
		t.Fatalf("%d entries", len(entries))
	}
	entry := entries[0]
	if entry.Trustee != trusteeCapability || entry.AccessMode != REVOKE_ACCESS ||
		entry.Permissions != 0 || entry.Inheritance != SUB_CONTAINERS_AND_OBJECTS_INHERIT {
		t.Fatalf("%+v", entry)
	}
}

func TestLowLabelEntryCarriesTheNoWriteUpPolicy(t *testing.T) {
	label := lowLabelEntry()
	if label.Trustee != trusteeLowLabel || label.Policy != SYSTEM_MANDATORY_LABEL_NO_WRITE_UP ||
		label.Inheritance != SUB_CONTAINERS_AND_OBJECTS_INHERIT || label.AceType != SYSTEM_MANDATORY_LABEL_ACE_TYPE ||
		label.AclRevision != ACL_REVISION {
		t.Fatalf("%+v", label)
	}
}

func TestGrantShapeRoundsTripThroughNamedEntries(t *testing.T) {
	// The rendered names are what a reader compares; keep them stable.
	if trusteeCapability.String() != "capability" || trusteeWorld.String() != "world" || trusteeLowLabel.String() != "low-label" {
		t.Fatalf("%s/%s/%s", trusteeCapability, trusteeWorld, trusteeLowLabel)
	}
	if !strings.Contains(grantShape(), "world DENY_ACCESS") || !strings.HasSuffix(grantShape(), "\n") {
		t.Fatal(grantShape())
	}
}

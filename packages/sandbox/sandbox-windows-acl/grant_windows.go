//go:build windows

// Port of DSH packages/sandbox/sandbox-windows-acl/src/grant.ts.
//
// Server-side write-grant materialization. The sandbox seam holds one
// standing workspace grant per workspace and one revocable temp grant per
// live session/workspace pair. Workspace identities survive by deterministic
// derivation and their standing ACE; temp identities derive from random
// private paths and are deliberately new after a restart.
//
// Fail-closed: Add fails on any grant failure and the caller disposes the
// instance (revoking every path granted so far); Dispose revokes every
// revocable grant, leaves the standing workspace edits in place, and reports
// every cleanup failure.

package sandboxwindowsacl

import (
	"fmt"
	"sync"

	"golang.org/x/sys/windows"
)

// AclWriteGrant is one write SID's provider-lifetime grant materialization:
// the parsed SID plus every directory whose DACL currently carries its ACE
// and whose label ACL carries the Low mandatory label. Workspace paths are
// added STANDING (their security descriptor edits are the cross-session
// reuse cache and outlive the grant); temp paths are revocable. Create with
// NewAclWriteGrant; Dispose revokes the revocable paths.
type AclWriteGrant struct {
	// WriteSid is the write SID in SDDL string form.
	WriteSid string

	sid         *windows.SID
	lowLabelSid *windows.SID
	worldSid    *windows.SID

	mu             sync.Mutex
	revocablePaths []string
	standingPaths  []string
}

// NewAclWriteGrant parses the SID string and creates the Low integrity SID
// the grants label with and the world SID their ambient-delete deny names.
// Fail-closed: any failure returns — nothing is granted yet.
func NewAclWriteGrant(writeSid string) (*AclWriteGrant, error) {
	sid, err := windows.StringToSid(writeSid)
	if err != nil {
		return nil, newWin32Error("ConvertStringSidToSidW", lastError(err), writeSid)
	}
	if sid == nil {
		return nil, newWin32Error("ConvertStringSidToSidW", lastError(nil), "null SID for "+writeSid)
	}
	lowLabelSid, err := makeWellKnownSid(WinLowLabelSid)
	if err != nil {
		return nil, err
	}
	worldSid, err := makeWellKnownSid(WinWorldSid)
	if err != nil {
		return nil, err
	}
	return &AclWriteGrant{WriteSid: writeSid, sid: sid, lowLabelSid: lowLabelSid, worldSid: worldSid}, nil
}

// Add grants the write ACE, the ambient-delete deny, and the Low mandatory
// label on one directory (idempotent: an already-standing exact ACE, deny,
// and label skip the eager full-tree re-propagation) and records the path
// for Dispose unless it is standing. The path is recorded BEFORE the grant:
// a post-apply failure must still revoke it, and revoking an ungranted path
// is a no-op merge.
func (g *AclWriteGrant) Add(path string, standing bool) error {
	g.mu.Lock()
	if standing {
		g.standingPaths = append(g.standingPaths, path)
	} else {
		g.revocablePaths = append(g.revocablePaths, path)
	}
	g.mu.Unlock()
	return grantWrite(path, g.sid, g.lowLabelSid, g.worldSid)
}

// Paths is every directory currently carrying the grant, in grant order
// (standing first).
func (g *AclWriteGrant) Paths() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append(append([]string{}, g.standingPaths...), g.revocablePaths...)
}

// Dispose revokes every revocable grant (standing security descriptor edits
// stay) and reports every cleanup failure.
func (g *AclWriteGrant) Dispose() error {
	g.mu.Lock()
	paths := append([]string{}, g.revocablePaths...)
	g.mu.Unlock()
	var failures []error
	for _, path := range paths {
		if _, err := revokeWrite(path, g.sid); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		return &AggregateError{Message: fmt.Sprintf("AclWriteGrant dispose completed with %d cleanup failure(s)", len(failures)), Errors: failures}
	}
	return nil
}

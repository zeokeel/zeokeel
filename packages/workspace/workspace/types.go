// Port of DSH packages/workspace/workspace/src/types.ts.
//
// Public type vocabulary of the workspace entity: the WorkspaceID brand and
// the Workspace consumer interface.

package workspace

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// WorkspaceID identifies one workspace record: a generated uuid, never the
// path.
type WorkspaceID string

// SessionActivityItem is one active item of a family that has per-item
// identity.
type SessionActivityItem struct {
	// ID is family-specific identity: a session id, a job id, or a schedule id.
	ID string `json:"id"`
	// Label is the display label when the family carries one.
	Label string `json:"label,omitempty"`
}

// SessionActivity is one reason a session counts as active for archive
// admission. Kind is a provider-declared family key (`turn`, `job`,
// `subagent`, `schedule`).
type SessionActivity struct {
	Kind string `json:"kind"`
	// Items are the active items of the family; nil for a family without
	// per-item identity (`turn`).
	Items []SessionActivityItem `json:"items,omitempty"`
}

// Status is the result of Workspace.Status.
type Status string

// Workspace statuses.
const (
	StatusOK         Status = "ok"
	StatusMissingDir Status = "missing-dir"
)

// Workspace is one workspace: a stable id over an existing directory, a
// display title, and an ordered candidate account of sessions. Membership
// validates header cwd against the workspace path, but preserves an existing
// account when its fully qualified cwd is missing.
type Workspace interface {
	// ID is the stable record id (generated uuid).
	ID() WorkspaceID
	// Path is the canonical directory path stamped at create time.
	Path() string
	// Title is the display title.
	Title() string
	// CreatedAt is the ISO-8601 creation instant.
	CreatedAt() string
	// UpdatedAt is the ISO-8601 instant of the last durable mutation.
	UpdatedAt() string
	// SessionIDs are the header-validated sessions in manually owned order.
	SessionIDs() []session.SessionID
	// GetSessionHeaders lists the stored headers of the current members.
	GetSessionHeaders() []session.SessionHeader
	// SetTitle replaces the display title durably.
	SetTitle(title string) error
	// AttachSession prepends a session to this workspace's candidate account.
	AttachSession(sessionID session.SessionID) error
	// InsertSessionBefore moves an accounted session, DOM-insertBefore-like;
	// an empty before appends.
	InsertSessionBefore(sessionID, beforeSessionID session.SessionID) error
	// DetachSession removes a session from this workspace's account.
	DetachSession(sessionID session.SessionID) error
	// Status is the live, uncached directory check.
	Status() Status
}

// CodeNotFound is the Remote error code this package declares: no
// registration carries that Workspace identity (details `{workspaceId}`).
const CodeNotFound = "workspace/not-found"

// ResourceKind is the typert resource kind of one Workspace; the Workspace
// Controller registers its default `workspaceId` wire field.
const ResourceKind = "workspace"

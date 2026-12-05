// Port of DSH packages/api/workspace-controller/src/types.ts.
//
// Request, result, and state-stream vocabulary for the Workspace and
// directory-picking Remote namespaces this package owns. JSON tags are the
// wire field names.

package workspacecontroller

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// WorkspaceView is one durable Workspace projected for browser consumers.
type WorkspaceView struct {
	WorkspaceID workspace.WorkspaceID `json:"workspaceId"`
	// Path is the canonical host directory path.
	Path string `json:"path"`
	// Title is the user-visible title.
	Title string `json:"title"`
	// SessionIDs are the Sessions accounted to this Workspace in manual order.
	SessionIDs []session.SessionID `json:"sessionIds"`
	// CreatedAt is the ISO-8601 creation instant.
	CreatedAt string `json:"createdAt"`
	// UpdatedAt is the ISO-8601 last-mutation instant.
	UpdatedAt string `json:"updatedAt"`
}

// Remote error codes this package declares.
const (
	CodeNotFound           = "workspace/not-found"
	CodeInvalidPath        = "workspace/invalid-path"
	CodeNameConflict       = "workspace/name-conflict"
	CodeSessionActive      = "workspace/session-active"
	CodeMoveInvalid        = "workspace/move-invalid"
	CodePickerUnavailable  = "directory-picker/unavailable"
	CodePickerUnreadable   = "directory-picker/unreadable"
	CodePickerExists       = "directory-picker/exists"
	CodePickerCreateFailed = "directory-picker/create-failed"
	codeBadRequest         = "gateway/bad-request"
	codeSessionNotFound    = "session/not-found"
)

// WorkspaceCreateRequest is the existing directory requested for adoption.
type WorkspaceCreateRequest struct {
	Path string `json:"path"`
}

// WorkspaceCreateValue is the created or previously registered Workspace.
type WorkspaceCreateValue struct {
	Workspace WorkspaceView `json:"workspace"`
	Created   bool          `json:"created"`
}

// WorkspaceRenameRequest is a Workspace title mutation.
type WorkspaceRenameRequest struct {
	WorkspaceID workspace.WorkspaceID `json:"workspaceId"`
	Title       string                `json:"title"`
}

// WorkspaceValue is a Workspace mutation returning the complete changed row.
type WorkspaceValue struct {
	Workspace WorkspaceView `json:"workspace"`
}

// WorkspaceDeleteRequest is a Workspace registration deletion.
type WorkspaceDeleteRequest struct {
	WorkspaceID workspace.WorkspaceID `json:"workspaceId"`
}

// WorkspaceDeleteValue is the receipt after one deletion (`deleted: true`).
type WorkspaceDeleteValue struct {
	Deleted bool `json:"deleted"`
}

// WorkspaceInsertBeforeRequest is a DOM-insertBefore-like order mutation.
type WorkspaceInsertBeforeRequest struct {
	WorkspaceID       workspace.WorkspaceID `json:"workspaceId"`
	BeforeWorkspaceID workspace.WorkspaceID `json:"beforeWorkspaceId,omitempty"`
}

// WorkspaceOrderValue is the complete registry order after a mutation.
type WorkspaceOrderValue struct {
	WorkspaceIDs []workspace.WorkspaceID `json:"workspaceIds"`
}

// WorkspaceInsertSessionBeforeRequest is a Session membership order mutation.
type WorkspaceInsertSessionBeforeRequest struct {
	WorkspaceID     workspace.WorkspaceID `json:"workspaceId"`
	SessionID       session.SessionID     `json:"sessionId"`
	BeforeSessionID session.SessionID     `json:"beforeSessionId,omitempty"`
}

// WorkspaceArchiveSessionRequest is a Session requested for archival.
type WorkspaceArchiveSessionRequest struct {
	SessionID session.SessionID `json:"sessionId"`
	// StopActivity stops the Session's running work instead of refusing the
	// archive as `workspace/session-active`.
	StopActivity *bool `json:"stopActivity,omitempty"`
}

// WorkspaceUnarchiveSessionRequest is a Session requested for restoration.
type WorkspaceUnarchiveSessionRequest struct {
	SessionID session.SessionID `json:"sessionId"`
}

// WorkspaceArchiveValue is the complete archived Session set after a mutation.
type WorkspaceArchiveValue struct {
	ArchivedSessionIDs []session.SessionID `json:"archivedSessionIds"`
}

// WorkspacePinSessionRequest is a Session requested for pinning.
type WorkspacePinSessionRequest struct {
	SessionID session.SessionID `json:"sessionId"`
}

// WorkspaceUnpinSessionRequest is a Session requested for unpinning.
type WorkspaceUnpinSessionRequest struct {
	SessionID session.SessionID `json:"sessionId"`
}

// WorkspacePinValue is the complete pinned Session set after a mutation.
type WorkspacePinValue struct {
	PinnedSessionIDs []session.SessionID `json:"pinnedSessionIds"`
}

// WorkspaceBaseline is the complete reconnect baseline.
type WorkspaceBaseline struct {
	Items              []WorkspaceView     `json:"items"`
	ArchivedSessionIDs []session.SessionID `json:"archivedSessionIds"`
	PinnedSessionIDs   []session.SessionID `json:"pinnedSessionIds"`
}

// WorkspaceFollowFrame is one frame of the Workspace state stream: `baseline`
// and `replace` carry Value; `upsert` Workspace; `remove` WorkspaceID;
// `order` WorkspaceIDs; `archived` ArchivedSessionIDs; `pinned`
// PinnedSessionIDs. MarshalJSON writes only the members of its type.
type WorkspaceFollowFrame struct {
	Type               string
	Value              *WorkspaceBaseline
	Workspace          *WorkspaceView
	WorkspaceID        workspace.WorkspaceID
	WorkspaceIDs       []workspace.WorkspaceID
	ArchivedSessionIDs []session.SessionID
	PinnedSessionIDs   []session.SessionID
}

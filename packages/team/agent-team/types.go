// Port of DSH packages/team/agent-team/src/types.ts.
//
// Public Agent Teams identities, durable records, and service request values.

package agentteam

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// TeamID identifies the implicit team rooted at one top-level Session
// (DSH `Branded<'TeamId'>`; Go keeps the underlying Session id).
type TeamID = session.SessionID

// NewTeamID brands one root Session identity as its implicit Team identity.
func NewTeamID(id session.SessionID) TeamID { return id }

// TeamTaskID is the stable identifier for one task in a Team.
type TeamTaskID = string

// NewTeamTaskID brands a validated task id.
func NewTeamTaskID(id string) TeamTaskID { return id }

// TeamMessageID is the stable identifier for one durable peer message.
type TeamMessageID = string

// NewTeamMessageID brands a generated peer-message id.
func NewTeamMessageID(id string) TeamMessageID { return id }

// TeamMemberPhase is the teammate lifecycle. Continuable children of the Lead
// are always `active`; `provisioning` and `failed` appear only in historical
// roster records.
type TeamMemberPhase = string

// Team member phases.
const (
	MemberProvisioning TeamMemberPhase = "provisioning"
	MemberActive       TeamMemberPhase = "active"
	MemberFailed       TeamMemberPhase = "failed"
)

// TeamMemberSnapshot is the historical roster value written by earlier Team
// builds on every teammate lifecycle change.
type TeamMemberSnapshot struct {
	ID          session.SessionID `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Provider    string            `json:"provider"`
	Context     string            `json:"context"`
	Phase       TeamMemberPhase   `json:"phase"`
	Error       string            `json:"error,omitempty"`
}

// TeamTaskStatus is the durable task lifecycle.
type TeamTaskStatus = string

// Durable task statuses.
const (
	TaskPending    TeamTaskStatus = "pending"
	TaskInProgress TeamTaskStatus = "in_progress"
	TaskCompleted  TeamTaskStatus = "completed"
	TaskDeleted    TeamTaskStatus = "deleted"
)

// TeamTaskSnapshot is the whole durable task snapshot; every mutation
// increments Revision.
type TeamTaskSnapshot struct {
	ID          TeamTaskID     `json:"id"`
	Revision    int64          `json:"revision"`
	Subject     string         `json:"subject"`
	Description string         `json:"description"`
	Status      TeamTaskStatus `json:"status"`
	// OwnerID is the owning Session identity ("" = unowned).
	OwnerID string `json:"ownerId,omitempty"`
	// OwnerName is the immutable agent path captured at assignment (absent on
	// unnamed historical owners).
	OwnerName   string       `json:"ownerName,omitempty"`
	BlockedBy   []TeamTaskID `json:"blockedBy"`
	WriteScopes []string     `json:"writeScopes"`
}

// TeamTaskView is the runtime-enriched task view returned to tools and hosts.
type TeamTaskView struct {
	ID                 TeamTaskID     `json:"id"`
	Revision           int64          `json:"revision"`
	Subject            string         `json:"subject"`
	Description        string         `json:"description"`
	Status             TeamTaskStatus `json:"status"`
	BlockedBy          []TeamTaskID   `json:"blockedBy"`
	WriteScopes        []string       `json:"writeScopes"`
	OwnerID            string         `json:"ownerId,omitempty"`
	OwnerName          string         `json:"ownerName,omitempty"`
	Ready              bool           `json:"ready"`
	WriteScopeWarnings []string       `json:"writeScopeWarnings"`
}

// TeamProjection is the durable Team state published to browser clients
// through the Lead Session's `agentTeam` projection. Failure names the first
// rejected persisted Team record; tasks then stay at the last valid state.
type TeamProjection struct {
	Enabled bool           `json:"enabled"`
	Tasks   []TeamTaskView `json:"tasks"`
	Failure string         `json:"failure,omitempty"`
}

// TeamMessageSnapshot is one peer message recorded by the historical Team
// mailbox.
type TeamMessageSnapshot struct {
	ID         TeamMessageID      `json:"id"`
	SenderID   session.SessionID  `json:"senderId"`
	SenderName string             `json:"senderName"`
	TargetID   session.SessionID  `json:"targetId"`
	Content    []llm.ContentBlock `json:"content"`
}

// TeamMessageSource is the source recorded by a target Session for one
// historical Team mailbox delivery (DSH `team-message` source kind; the
// package no longer enqueues messages, so it is written only by logs).
type TeamMessageSource struct {
	Kind       string            `json:"kind"`
	TeamID     TeamID            `json:"teamId"`
	MessageID  TeamMessageID     `json:"messageId"`
	SenderID   session.SessionID `json:"senderId"`
	SenderName string            `json:"senderName"`
}

// Config is the Team-service defaults and deployment limits.
type Config struct {
	// DefaultEnabled enables new roots without a saved selection before their
	// first step; defaults to false. Resumes retain saved mode.
	DefaultEnabled *bool `json:"defaultEnabled"`
	// MaxTasks is the maximum non-deleted tasks retained by one Team
	// (nil = 256).
	MaxTasks *int64 `json:"maxTasks"`
}

// CreateTeamTaskRequest is the input for creating one shared task.
type CreateTeamTaskRequest struct {
	Subject     string       `json:"subject"`
	Description string       `json:"description"`
	BlockedBy   []TeamTaskID `json:"blockedBy,omitempty"`
	WriteScopes []string     `json:"writeScopes,omitempty"`
}

// TeamTaskAction is one supported task mutation action.
type TeamTaskAction = string

// Supported task mutation actions.
const (
	ActionClaim           TeamTaskAction = "claim"
	ActionRelease         TeamTaskAction = "release"
	ActionEdit            TeamTaskAction = "edit"
	ActionSetDependencies TeamTaskAction = "set_dependencies"
	ActionComplete        TeamTaskAction = "complete"
	ActionReopen          TeamTaskAction = "reopen"
	ActionReassign        TeamTaskAction = "reassign"
	ActionDelete          TeamTaskAction = "delete"
)

// UpdateTeamTaskRequest is a compare-and-set mutation of one shared task.
type UpdateTeamTaskRequest struct {
	TaskID           TeamTaskID         `json:"taskId"`
	ExpectedRevision int64              `json:"expectedRevision"`
	Action           TeamTaskAction     `json:"action"`
	Subject          *string            `json:"subject,omitempty"`
	Description      *string            `json:"description,omitempty"`
	BlockedBy        []TeamTaskID       `json:"blockedBy,omitempty"`
	WriteScopes      []string           `json:"writeScopes,omitempty"`
	Owner            *session.SessionID `json:"owner,omitempty"`
}

// Team mode event data (`team/mode`).
type TeamModeEvent struct {
	Enabled bool `json:"enabled"`
}

// TeamMemberEvent is the historical teammate lifecycle event (`team/member`).
type TeamMemberEvent struct {
	Version int                `json:"version"`
	TeamID  TeamID             `json:"teamId"`
	Member  TeamMemberSnapshot `json:"member"`
}

// TeamTaskEvent is the whole shared-task event (`team/task`), stored only in
// the Team Lead Session.
type TeamTaskEvent struct {
	Version int              `json:"version"`
	TeamID  TeamID           `json:"teamId"`
	Task    TeamTaskSnapshot `json:"task"`
}

// TeamMessageQueuedEvent is the historical mailbox enqueue event
// (`team/message/queued`).
type TeamMessageQueuedEvent struct {
	Version int                 `json:"version"`
	TeamID  TeamID              `json:"teamId"`
	Message TeamMessageSnapshot `json:"message"`
}

// TeamMessageDeliveredEvent is the historical acknowledgement that the target
// Session recorded a queued message (`team/message/delivered`).
type TeamMessageDeliveredEvent struct {
	Version   int               `json:"version"`
	TeamID    TeamID            `json:"teamId"`
	MessageID TeamMessageID     `json:"messageId"`
	TargetID  session.SessionID `json:"targetId"`
}

// Session event types of the Team domain.
const (
	EventMode             = "team/mode"
	EventMember           = "team/member"
	EventTask             = "team/task"
	EventMessageQueued    = "team/message/queued"
	EventMessageDelivered = "team/message/delivered"
)

// marshalEventData encodes event data for a strict selector read.
func marshalEventData(data any) (json.RawMessage, error) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

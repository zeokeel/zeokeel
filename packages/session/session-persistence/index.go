// Port of DSH packages/session/session-persistence/src/index.ts.
//
// Durable session-persistence Service Definition (`ctx.sessionPersistence`).
// Backends store SessionEvents as the event-sourced log and carry
// non-replayable SessionHeader metadata separately; callers address one stored
// session through a SessionHandle obtained from Create/Open.

package sessionpersistence

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// ServiceName is the Cordis service name (`ctx.sessionPersistence`).
const ServiceName = "sessionPersistence"

// Key is the abstract `sessionPersistence` service; a backend provides it.
var Key = cordis.NewServiceKey[SessionPersistence](ServiceName)

// FormatStatus is the header-only format classification of a snapshot.
type FormatStatus string

const (
	// FormatCurrent: the stored artifact is the current generation.
	FormatCurrent FormatStatus = "current"
	// FormatMigrationRequired: opening would migrate a historical generation.
	FormatMigrationRequired FormatStatus = "migration-required"
)

// SessionPersistenceSnapshot is a lightweight stored-session observation
// returned by Stat and List without reading the full event log.
type SessionPersistenceSnapshot struct {
	// Header is detached metadata for one stored session.
	Header session.SessionHeader
	// FormatStatus is empty without versioned artifact metadata.
	FormatStatus FormatStatus
	// Revision is the opaque change token; see SessionPersistence.Stat.
	Revision SessionPersistenceRevision
	// EventCount is the logical event count when cheaply known (nil otherwise).
	EventCount *int
	// SizeBytes is the physical artifact byte size when cheaply known.
	SizeBytes *int64
	// Location is the selected materialized per-Session artifact, nil when the
	// backend has none (including an unmaterialized pending Session).
	Location *SessionLocation
}

// ParentSource is the fork history stored before Create returns.
type ParentSource struct {
	// SessionID is the parent Session identity.
	SessionID session.SessionID
	// EndSeq is the exclusive end of the parent prefix within Events.
	EndSeq session.SessionLogOffset
	// Events is the complete child history from seq 0.
	Events []session.SessionEvent
}

// SessionPersistenceCreateOptions are the options for Create.
type SessionPersistenceCreateOptions struct {
	// InheritedEventCount is the exact fork-inherited prefix length. Required
	// when header.IsSeeded and nil (or 0) otherwise.
	InheritedEventCount *session.SessionLogOffset
	// ParentSource is optional fork history; nil creates an empty session.
	ParentSource *ParentSource
}

// SessionStorageMetadata is the logical Session header paired with its exact
// inherited cut for body-bearing storage operations.
type SessionStorageMetadata struct {
	Meta                session.SessionHeader
	InheritedEventCount session.SessionLogOffset
}

// SessionInspection is an immutable logical session read: storage metadata
// plus the complete validated event log.
type SessionInspection struct {
	SessionStorageMetadata
	Events []session.SessionEvent
}

// SessionPersistence is durable append-only session storage addressed through
// per-session handles.
//
// Storage semantics shared by every backend: events are contiguous from seq 0
// and never rewritten; a torn physical tail is never returned to a reader and
// is truncated by the write path before its first append; reads validate
// current-format records only and refuse unknown vocabulary fail-closed.
// Append persists best-effort; Flush — per handle or service-wide — is the
// durability barrier.
//
// Visibility: a created session is observable through Stat/List/Open in this
// process from the moment Create returns, even while a backend defers
// physical materialization; other processes see it only once it materializes.
//
// Freshness: once an Append or Flush returns, reads started afterwards on this
// backend instance observe at least that prefix.
type SessionPersistence interface {
	// Create creates a new stored session and takes its write ownership.
	// Fails with *SessionAlreadyExistsError when the id already exists.
	Create(ctx context.Context, header session.SessionHeader, options *SessionPersistenceCreateOptions) (SessionHandle, error)
	// Open opens an existing stored session. Fails with
	// *SessionPersistenceNotFoundError when absent and *SessionAlreadyOwnedError
	// for write when ownership is taken.
	Open(ctx context.Context, id session.SessionID, access SessionAccess) (SessionHandle, error)
	// Flush flushes every active write handle owned by this instance; the
	// returned error joins each failed session's error (DSH AggregateError).
	Flush(ctx context.Context) error
	// Stat observes one stored session without reading its event log or
	// taking ownership; nil when the session does not exist.
	Stat(ctx context.Context, id session.SessionID) (*SessionPersistenceSnapshot, error)
	// List lists every stored session visible to this process, in no promised
	// order.
	List(ctx context.Context) ([]SessionPersistenceSnapshot, error)
}

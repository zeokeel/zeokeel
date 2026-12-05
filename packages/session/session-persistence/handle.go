// Port of DSH packages/session/session-persistence/src/handle.ts.
//
// The per-session storage handle: one open channel onto a stored session's
// append-only event log, returned by SessionPersistence.Create/Open. DSH
// AbortSignal options become a context.Context argument.

package sessionpersistence

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// SessionAccess is the log access granted by an open. `write` is read-write:
// the session's single mutator, which also reads its own log. `read` only
// observes — it never takes ownership and works while another handle or
// process holds `write`.
type SessionAccess string

const (
	// AccessRead observes without ownership.
	AccessRead SessionAccess = "read"
	// AccessWrite claims single-writer ownership.
	AccessWrite SessionAccess = "write"
)

// ReadAll is the default Read length: the rest of the log.
const ReadAll = 1<<53 - 1

// SessionHandleReadResult is one persistence event slice returned by
// SessionHandle.Read.
type SessionHandleReadResult struct {
	// EventState reports whether event values are exclusively owned or shared
	// (frozen). Slicing preserves the producer's state even when no events remain.
	EventState session.SessionSeedEventState
	// Events is a caller-owned outer slice.
	Events []session.SessionEvent
}

// SessionHandle is one open channel onto a stored session. A handle is
// single-owner state: Read never backtracks below what this handle already
// observed, a write handle reads its own successful appends, and Close is the
// one teardown (idempotent, uncancellable). Every operation on a closed
// handle fails with *SessionHandleClosedError.
//
// Freshness across handles: once an Append or Flush returns on a write
// handle, every read started afterwards on the same backend instance — on any
// handle, or through Stat/List — observes at least that prefix.
type SessionHandle interface {
	// ID is the stored session this handle addresses.
	ID() session.SessionID
	// Header is the immutable stored header, fixed at create/open.
	Header() session.SessionHeader
	// InheritedEventCount is the exact fork-inherited prefix length stored with
	// the log; 0 when Header().IsSeeded is false.
	InheritedEventCount() session.SessionLogOffset
	// Access reports whether this handle may mutate the log.
	Access() SessionAccess

	// Read returns a slice of the valid contiguous logical log starting at
	// offset, at most length events (ReadAll = the rest of the log; DSH's
	// defaults are offset 0 and Number.MAX_SAFE_INTEGER). Negative arguments
	// fail. An offset at or past the end returns an empty list. A torn
	// physical tail is never returned.
	Read(ctx context.Context, offset, length int) (SessionHandleReadResult, error)

	// Append appends a contiguous batch continuing the current logical end.
	// Persistence is best-effort; only Flush promises crash survival. Fails
	// with *SessionReadOnlyError on a read handle and
	// *SessionOwnershipLostError when write ownership is gone.
	Append(ctx context.Context, events []session.SessionEvent) error

	// Flush is the durability barrier: every acknowledged append is durable
	// and the session is materialized for other processes. Fails with
	// *SessionReadOnlyError on a read handle.
	Flush(ctx context.Context) error

	// Close releases the handle: a read handle frees local resources; a write
	// handle completes pending durability and releases write ownership.
	// Idempotent and deliberately not cancellable.
	Close() error
}

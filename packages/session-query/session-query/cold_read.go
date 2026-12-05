// Port of DSH packages/session-query/session-query/src/cold-read.ts:
// one-shot cold session read through the handle-based persistence seam.

package sessionquery

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/core/session"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// ColdSessionLog is a stored session log balanced for read-only viewing.
type ColdSessionLog struct {
	// EventState is the aliasing state of the persisted events; synthetic
	// closers are locally owned.
	EventState session.SessionSeedEventState
	// Header is the stored header, fixed when the read handle opened.
	Header session.SessionHeader
	// InheritedEventCount is the exact fork-inherited event count paired with Header.
	InheritedEventCount session.SessionLogOffset
	// PersistedEventCount is how many of Events are stored; the rest are the
	// synthetic interrupted-turn closers appended in memory.
	PersistedEventCount session.SessionLogOffset
	// Events are stored events plus deterministic in-memory closers for an
	// interrupted final turn; nothing is written back.
	Events []session.SessionEvent
}

// ReadColdSessionLog reads one complete stored session log without retaining
// write ownership: read the validated contiguous log, close the handle, and
// append InterruptedTurnClosers so a log whose writer crashed mid-turn folds
// as a balanced transcript. Backend failures propagate unmapped.
func ReadColdSessionLog(c context.Context, store persistence.SessionPersistence, sessionID session.SessionID) (*ColdSessionLog, error) {
	c = orBackground(c)
	handle, err := store.Open(c, sessionID, persistence.AccessRead)
	if err != nil {
		return nil, err
	}
	read, err := handle.Read(c, 0, persistence.ReadAll)
	if err != nil {
		// The read failure is the actionable cause; a close failure on the
		// same broken handle adds nothing.
		_ = handle.Close()
		return nil, err
	}
	if err := handle.Close(); err != nil {
		return nil, err
	}
	events := read.Events
	closers := session.InterruptedTurnClosers(events)
	all := make([]session.SessionEvent, 0, len(events)+len(closers))
	all = append(append(all, events...), closers...)
	return &ColdSessionLog{
		EventState:          read.EventState,
		Header:              handle.Header(),
		InheritedEventCount: handle.InheritedEventCount(),
		PersistedEventCount: session.SessionLogOffset(len(events)),
		Events:              all,
	}, nil
}

func orBackground(c context.Context) context.Context {
	if c == nil {
		return context.Background()
	}
	return c
}

// abortCause is `signal.throwIfAborted()`: the signal's reason once aborted.
func abortCause(c context.Context) error {
	if c != nil && c.Err() != nil {
		return context.Cause(c)
	}
	return nil
}

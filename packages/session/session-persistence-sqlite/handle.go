// Port of the SqliteSessionHandle class of DSH
// packages/session/session-persistence-sqlite/src/sqlite.ts.

package sessionpersistencesqlite

import (
	"context"
	"errors"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// SqliteSessionHandle is one SessionHandle over a logical SQLite event stream.
type SqliteSessionHandle struct {
	header    session.SessionHeader
	access    sessionpersistence.SessionAccess
	store     *SqliteStore
	inherited session.SessionLogOffset
	buffer    *liveWriteBuffer

	release      func() error
	acquireLease func() error

	// opMu is DSH's per-handle `pending` promise chain.
	opMu sync.Mutex

	mu        sync.Mutex
	closed    bool
	closing   bool
	closeDone chan struct{}
	closeErr  error
	failure   error
	primed    []session.SessionEvent
}

var _ sessionpersistence.SessionHandle = (*SqliteSessionHandle)(nil)

func newHandle(header session.SessionHeader, access sessionpersistence.SessionAccess, store *SqliteStore, inherited session.SessionLogOffset) *SqliteSessionHandle {
	h := &SqliteSessionHandle{header: header, access: access, store: store, inherited: inherited}
	h.buffer = &liveWriteBuffer{options: liveWriteOptions{
		delay:     liveWriteBatchMaxDelay,
		maxEvents: liveWriteBatchMaxEvents,
		enqueue:   h.enqueue,
		persist:   func(batch []session.SessionEvent) error { return store.append(h.header, batch) },
		retry: func(err error) bool {
			if HarnessCode(err) == "SESSION_STORAGE_PUBLICATION" {
				h.setFailure(err)
				return false
			}
			return true
		},
		canSchedule: func() bool {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.failure == nil && !h.closing
		},
	}}
	return h
}

// ID implements SessionHandle.
func (h *SqliteSessionHandle) ID() session.SessionID { return h.header.ID }

// Header implements SessionHandle.
func (h *SqliteSessionHandle) Header() session.SessionHeader { return h.header }

// InheritedEventCount implements SessionHandle.
func (h *SqliteSessionHandle) InheritedEventCount() session.SessionLogOffset { return h.inherited }

// Access implements SessionHandle.
func (h *SqliteSessionHandle) Access() sessionpersistence.SessionAccess { return h.access }

func (h *SqliteSessionHandle) setFailure(err error) {
	h.mu.Lock()
	h.failure = err
	h.mu.Unlock()
}

func (h *SqliteSessionHandle) check() error {
	h.mu.Lock()
	closing, failure := h.closing, h.failure
	h.mu.Unlock()
	if closing {
		return &sessionpersistence.SessionHandleClosedError{SessionID: h.header.ID, Operation: "access"}
	}
	if err := h.store.assertHealthy(); err != nil {
		return err
	}
	return failure
}

// awaitClosing waits for an already-started close and reports its failure
// (DSH `closeCompletion`), so a read open that joined a closing writer sees the
// batch failure instead of the rows the failed batch never wrote.
func (h *SqliteSessionHandle) awaitClosing() error {
	h.mu.Lock()
	done := h.closeDone
	h.mu.Unlock()
	if done != nil {
		<-done
		return h.closeErr
	}
	return nil
}

// drainForFork drains admitted events so a fork's shared prefix is durable.
// A parent that is already closing is awaited under the caller's context, so a
// cancelled fork does not wait for a batch it will never share.
func (h *SqliteSessionHandle) drainForFork(ctx context.Context) error {
	h.mu.Lock()
	done := h.closeDone
	h.mu.Unlock()
	if done != nil {
		select {
		case <-done:
			return h.closeErr
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return h.Flush(ctx)
}

// Read implements SessionHandle.
func (h *SqliteSessionHandle) Read(ctx context.Context, offset, length int) (sessionpersistence.SessionHandleReadResult, error) {
	if err := h.check(); err != nil {
		return sessionpersistence.SessionHandleReadResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return sessionpersistence.SessionHandleReadResult{}, err
	}
	if offset < 0 || length < 0 || offset > session.MaxSafeInteger || length > session.MaxSafeInteger {
		return sessionpersistence.SessionHandleReadResult{}, errors.New("read offset and length must be non-negative safe integers")
	}
	h.opMu.Lock()
	h.opMu.Unlock()
	if err := h.check(); err != nil {
		return sessionpersistence.SessionHandleReadResult{}, err
	}
	h.mu.Lock()
	primed := h.primed
	h.primed = nil
	h.mu.Unlock()
	var events []session.SessionEvent
	if primed != nil {
		events = sliceEvents(primed, offset, length)
	} else {
		var err error
		if events, err = h.store.read(ctx, h.header, offset, length); err != nil {
			return sessionpersistence.SessionHandleReadResult{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return sessionpersistence.SessionHandleReadResult{}, err
	}
	return sessionpersistence.SessionHandleReadResult{EventState: session.SeedDetached, Events: events}, nil
}

// prime retains the validated write-open prefix for the immediate restore read.
func (h *SqliteSessionHandle) prime(events []session.SessionEvent) {
	h.mu.Lock()
	h.primed = events
	h.mu.Unlock()
}

// receive admits one live event into the bounded batching window.
func (h *SqliteSessionHandle) receive(event session.SessionEvent) error {
	if err := h.store.assertHealthy(); err != nil {
		return err
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		err := &sessionpersistence.SessionHandleClosedError{SessionID: h.header.ID, Operation: "receive"}
		failure := harness("Session event admission failed", "SESSION_STORAGE_FAILED", err)
		h.setFailure(failure)
		return failure
	}
	h.primed = nil
	h.mu.Unlock()
	batch, err := sessionpersistence.MaterializeAppendBatch([]session.SessionEvent{event})
	if err != nil {
		failure := harness("Session event admission failed", "SESSION_STORAGE_FAILED", err)
		h.setFailure(failure)
		return failure
	}
	h.buffer.append(batch, func(err error) { h.store.reportFailure(h.header.ID, err) })
	return nil
}

// drainLive drains admitted live records without forcing an unused empty
// Session to materialize.
func (h *SqliteSessionHandle) drainLive() error {
	if h.buffer.length() == 0 && !h.buffer.active() {
		h.opMu.Lock()
		h.opMu.Unlock()
		return nil
	}
	return h.buffer.drain()
}

// Append implements SessionHandle.
func (h *SqliteSessionHandle) Append(ctx context.Context, events []session.SessionEvent) error {
	if err := h.check(); err != nil {
		return err
	}
	if h.access != sessionpersistence.AccessWrite {
		return &sessionpersistence.SessionReadOnlyError{SessionID: h.header.ID, Operation: "append"}
	}
	if len(events) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	batch, err := sessionpersistence.MaterializeAppendBatch(events)
	if err != nil {
		return err
	}
	if err := h.drainLive(); err != nil {
		return err
	}
	for h.buffer.length() > 0 {
		if err := h.drainLive(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h.mu.Lock()
	h.primed = nil
	h.mu.Unlock()
	return h.enqueueCtx(ctx, func() error {
		if err := h.store.append(h.header, batch); err != nil {
			if HarnessCode(err) == "SESSION_STORAGE_PUBLICATION" {
				h.setFailure(err)
			}
			return err
		}
		return nil
	})
}

// Flush implements SessionHandle.
func (h *SqliteSessionHandle) Flush(ctx context.Context) error {
	if err := h.check(); err != nil {
		return err
	}
	if h.access != sessionpersistence.AccessWrite {
		return &sessionpersistence.SessionReadOnlyError{SessionID: h.header.ID, Operation: "flush"}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for {
		if err := h.drainLive(); err != nil {
			return err
		}
		if h.buffer.length() == 0 {
			break
		}
	}
	return h.enqueueCtx(ctx, func() error {
		if err := h.store.materialize(h.header); err != nil {
			if HarnessCode(err) == "SESSION_STORAGE_PUBLICATION" {
				h.setFailure(err)
			}
			return err
		}
		return nil
	})
}

func (h *SqliteSessionHandle) enqueue(operation func() error) error {
	return h.enqueueCtx(context.Background(), operation)
}

func (h *SqliteSessionHandle) enqueueCtx(ctx context.Context, operation func() error) error {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	if err := h.store.assertHealthy(); err != nil {
		return err
	}
	h.mu.Lock()
	failure := h.failure
	h.mu.Unlock()
	if failure != nil {
		return failure
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := h.acquireLease(); err != nil {
		return err
	}
	return operation()
}

// Close implements SessionHandle.
func (h *SqliteSessionHandle) Close() error {
	h.mu.Lock()
	if h.closeDone != nil {
		done := h.closeDone
		h.mu.Unlock()
		<-done
		return h.closeErr
	}
	h.closing = true
	h.closeDone = make(chan struct{})
	h.mu.Unlock()
	var failures []error
	for {
		if err := h.drainLive(); err != nil {
			failures = append(failures, err)
			break
		}
		if h.buffer.length() == 0 {
			h.mu.Lock()
			failure := h.failure
			h.mu.Unlock()
			if failure != nil {
				failures = append(failures, failure)
			}
			break
		}
	}
	h.opMu.Lock()
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.opMu.Unlock()
	if err := h.release(); err != nil {
		failures = append(failures, err)
	}
	if len(failures) > 1 {
		h.closeErr = aggregate("session \""+string(h.header.ID)+"\": close failed to drain and release", failures...)
	} else if len(failures) == 1 {
		h.closeErr = failures[0]
	}
	close(h.closeDone)
	return h.closeErr
}

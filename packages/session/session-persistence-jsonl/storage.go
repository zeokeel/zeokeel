// Port of DSH packages/session/session-persistence-jsonl/src/storage.ts.
//
// The JSONL per-session handle and the backend tracker: write ownership
// claims, pending (unmaterialized) sessions, live-write batching of
// `session/event` records, and the `session/flush` / `session/disposed`
// routing. DSH's promise chain becomes a per-handle operation mutex.

package sessionpersistencejsonl

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// LiveWriteBatchMaxDelay is the longest a routed live event waits before its
// batch is written (DSH LIVE_WRITE_BATCH_MAX_DELAY_MS = 200).
const LiveWriteBatchMaxDelay = 200 * time.Millisecond

// jsonlHandleStorage is the backend surface a handle uses.
type jsonlHandleStorage interface {
	persistBatch(header session.SessionHeader, events []session.SessionEvent, isMaterialized bool, inherited session.SessionLogOffset) error
	persistHeader(header session.SessionHeader, inherited session.SessionLogOffset) error
	truncateTornTail(header session.SessionHeader, truncateTo int) error
	resolveCurrentLog(ctx context.Context, id session.SessionID) (string, bool, error)
	readStoredLog(ctx context.Context, path string, expectedID session.SessionID) (sessionpersistence.SessionHandleReadResult, error)
	hasPendingSession(id session.SessionID) bool
	acquireWriteLease(header session.SessionHeader) (*SessionWriteLease, error)
	releaseHandle(handle *JsonlSessionHandle, materialized bool)
}

// storageHandleState is the mutable storage position of one handle.
type storageHandleState struct {
	cursor              int
	materialized        bool
	tornTruncateTo      int // -1 = none
	recoveredTail       []session.SessionEvent
	hasRecoveredTail    bool
	inheritedEventCount session.SessionLogOffset
	primed              *sessionpersistence.SessionHandleReadResult
}

// JsonlSessionHandle is one open channel onto a stored JSONL session.
type JsonlSessionHandle struct {
	storage jsonlHandleStorage
	id      session.SessionID
	header  session.SessionHeader
	access  sessionpersistence.SessionAccess

	opMu           sync.Mutex // DSH `chain`: serializes storage operations
	state          storageHandleState
	lease          *SessionWriteLease
	observedLength int

	liveMu          sync.Mutex
	closing         bool
	closeDone       chan struct{}
	closeErr        error
	buffered        []session.SessionEvent
	batchTimer      *time.Timer
	batchGeneration uint64
	drainPaused     bool
	drainMu         sync.Mutex
}

var _ sessionpersistence.SessionHandle = (*JsonlSessionHandle)(nil)

func newHandle(storage jsonlHandleStorage, id session.SessionID, header session.SessionHeader, access sessionpersistence.SessionAccess, state storageHandleState, lease *SessionWriteLease) *JsonlSessionHandle {
	return &JsonlSessionHandle{storage: storage, id: id, header: header, access: access, state: state, lease: lease}
}

// ID implements SessionHandle.
func (h *JsonlSessionHandle) ID() session.SessionID { return h.id }

// Header implements SessionHandle.
func (h *JsonlSessionHandle) Header() session.SessionHeader { return h.header }

// Access implements SessionHandle.
func (h *JsonlSessionHandle) Access() sessionpersistence.SessionAccess { return h.access }

// InheritedEventCount implements SessionHandle.
func (h *JsonlSessionHandle) InheritedEventCount() session.SessionLogOffset {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	return h.state.inheritedEventCount
}

// closeCompletion returns a channel closed when an in-progress close ends.
func (h *JsonlSessionHandle) closeCompletion() <-chan struct{} {
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	return h.closeDone
}

func (h *JsonlSessionHandle) assertOpen(operation string) error {
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	if h.closing {
		return &sessionpersistence.SessionHandleClosedError{SessionID: h.id, Operation: operation}
	}
	return nil
}

// Read implements SessionHandle.
func (h *JsonlSessionHandle) Read(ctx context.Context, offset, length int) (sessionpersistence.SessionHandleReadResult, error) {
	var none sessionpersistence.SessionHandleReadResult
	if err := h.assertOpen("read"); err != nil {
		return none, err
	}
	if offset < 0 || offset > session.MaxSafeInteger {
		return none, fmt.Errorf("read offset must be a non-negative safe integer, got %d", offset)
	}
	if length < 0 || length > session.MaxSafeInteger {
		return none, fmt.Errorf("read length must be a non-negative safe integer, got %d", length)
	}
	if err := ctxErr(ctx); err != nil {
		return none, err
	}
	h.opMu.Lock()
	defer h.opMu.Unlock()
	if primed := h.state.primed; primed != nil {
		if h.access == sessionpersistence.AccessWrite {
			return h.readPrimed(*primed, offset, length), nil
		}
		path, ok, err := h.storage.resolveCurrentLog(ctx, h.id)
		if err != nil {
			return none, err
		}
		if !ok {
			return h.readPrimed(*primed, offset, length), nil
		}
		h.state.primed = nil
		return h.readCurrent(ctx, path, offset, length)
	}
	if h.access == sessionpersistence.AccessWrite && !h.state.materialized {
		return sessionpersistence.SessionHandleReadResult{EventState: session.SeedDetached, Events: []session.SessionEvent{}}, nil
	}
	path, ok, err := h.storage.resolveCurrentLog(ctx, h.id)
	if err != nil {
		return none, err
	}
	if ok {
		return h.readCurrent(ctx, path, offset, length)
	}
	if h.storage.hasPendingSession(h.id) {
		return sessionpersistence.SessionHandleReadResult{EventState: session.SeedDetached, Events: []session.SessionEvent{}}, nil
	}
	return none, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: h.id}
}

func sliceEvents(events []session.SessionEvent, offset, length int) []session.SessionEvent {
	if offset >= len(events) {
		return []session.SessionEvent{}
	}
	end := len(events)
	if length < end-offset {
		end = offset + length
	}
	return append([]session.SessionEvent(nil), events[offset:end]...)
}

func (h *JsonlSessionHandle) readPrimed(source sessionpersistence.SessionHandleReadResult, offset, length int) sessionpersistence.SessionHandleReadResult {
	h.observedLength = max(h.observedLength, len(source.Events))
	return sessionpersistence.SessionHandleReadResult{EventState: source.EventState, Events: sliceEvents(source.Events, offset, length)}
}

func (h *JsonlSessionHandle) readCurrent(ctx context.Context, path string, offset, length int) (sessionpersistence.SessionHandleReadResult, error) {
	source, err := h.storage.readStoredLog(ctx, path, h.id)
	if err != nil {
		return sessionpersistence.SessionHandleReadResult{}, err
	}
	if len(source.Events) < h.observedLength {
		return sessionpersistence.SessionHandleReadResult{}, fmt.Errorf(`session "%s": stored log shrank below a previously observed prefix (%d < %d)`, string(h.id), len(source.Events), h.observedLength)
	}
	h.observedLength = len(source.Events)
	return sessionpersistence.SessionHandleReadResult{EventState: source.EventState, Events: sliceEvents(source.Events, offset, length)}, nil
}

// Append implements SessionHandle.
func (h *JsonlSessionHandle) Append(ctx context.Context, events []session.SessionEvent) error {
	if err := h.assertOpen("append"); err != nil {
		return err
	}
	batch, err := sessionpersistence.MaterializeAppendBatch(events)
	if err != nil {
		return err
	}
	return h.run("append", func() error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		return h.persistContiguous(batch)
	})
}

// Flush implements SessionHandle.
func (h *JsonlSessionHandle) Flush(ctx context.Context) error {
	return h.run("flush", func() error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if h.access != sessionpersistence.AccessWrite {
			return &sessionpersistence.SessionReadOnlyError{SessionID: h.id, Operation: "flush"}
		}
		if h.state.materialized {
			return nil // appends are durable on return
		}
		if err := h.ensureLease(); err != nil {
			return err
		}
		if err := h.storage.persistHeader(h.header, h.state.inheritedEventCount); err != nil {
			return err
		}
		h.state.materialized = true
		return nil
	})
}

// Close implements SessionHandle: drain routed live events, release the
// lease, and leave the tracker. Idempotent; concurrent calls wait for the
// first.
func (h *JsonlSessionHandle) Close() error {
	h.liveMu.Lock()
	if h.closeDone != nil {
		done := h.closeDone
		h.liveMu.Unlock()
		<-done
		return h.closeErr
	}
	h.closing = true
	h.closeDone = make(chan struct{})
	h.liveMu.Unlock()

	var drainFailure error
	for {
		if err := h.drainLive(); err != nil {
			drainFailure = err
			break
		}
		h.liveMu.Lock()
		empty := len(h.buffered) == 0
		h.liveMu.Unlock()
		if empty {
			break
		}
	}
	h.opMu.Lock()
	var failures []error
	if drainFailure != nil {
		failures = append(failures, drainFailure)
	}
	if h.lease != nil {
		if err := h.lease.Release(); err != nil {
			failures = append(failures, err)
		}
	}
	materialized := h.state.materialized
	h.opMu.Unlock()
	h.storage.releaseHandle(h, materialized)
	switch len(failures) {
	case 0:
	case 1:
		h.closeErr = failures[0]
	default:
		h.closeErr = &aggregateError{msg: fmt.Sprintf(`session "%s": close failed to drain and to release its write lock`, string(h.id)), errs: failures}
	}
	close(h.closeDone)
	return h.closeErr
}

// aggregateError is DSH's AggregateError: a message plus member errors.
type aggregateError struct {
	msg  string
	errs []error
}

func (e *aggregateError) Error() string   { return e.msg }
func (e *aggregateError) Unwrap() []error { return e.errs }

// enqueueLive buffers one routed live event and arms the batch timer.
func (h *JsonlSessionHandle) enqueueLive(event session.SessionEvent, reportBackgroundFailure func(error)) {
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	h.buffered = append(h.buffered, event)
	if h.batchTimer != nil || h.drainPaused {
		return
	}
	// The timer is identified by its arming generation rather than by its own
	// pointer: the callback must not read the `batchTimer` field it is meant to
	// replace, and a generation is a plain value the callback can capture.
	h.batchGeneration++
	generation := h.batchGeneration
	h.batchTimer = time.AfterFunc(LiveWriteBatchMaxDelay, func() {
		h.onBatchTimerFire(generation, reportBackgroundFailure)
	})
}

// onBatchTimerFire runs one expired batch timer's drain.
//
// DSH is single-threaded, so its `setTimeout` callback clears the field
// unconditionally. Here `drainLive` may have stopped this timer and armed a
// new one before the callback gets the lock, so only clear the field while it
// still holds this exact timer — otherwise the new timer would be forgotten
// and every later enqueue would arm another one.
func (h *JsonlSessionHandle) onBatchTimerFire(generation uint64, reportBackgroundFailure func(error)) {
	h.clearBatchTimerFor(generation)
	if err := h.drainLive(); err != nil {
		reportBackgroundFailure(err)
	}
}

// clearBatchTimerFor drops the armed batch timer only while it is still the
// one armed by `generation`.
func (h *JsonlSessionHandle) clearBatchTimerFor(generation uint64) {
	h.liveMu.Lock()
	if h.batchGeneration == generation {
		h.batchTimer = nil
	}
	h.liveMu.Unlock()
}

// drainLive writes every buffered live event; one drain runs at a time.
func (h *JsonlSessionHandle) drainLive() error {
	h.drainMu.Lock()
	defer h.drainMu.Unlock()
	h.liveMu.Lock()
	if h.batchTimer != nil {
		h.batchTimer.Stop()
		h.batchTimer = nil
	}
	h.drainPaused = false
	h.liveMu.Unlock()
	for {
		h.liveMu.Lock()
		if len(h.buffered) == 0 {
			h.liveMu.Unlock()
			return nil
		}
		batch := h.buffered
		h.buffered = nil
		h.liveMu.Unlock()
		h.opMu.Lock()
		err := func() error {
			materialized, err := sessionpersistence.MaterializeAppendBatch(batch)
			if err != nil {
				return err
			}
			return h.persistContiguous(materialized)
		}()
		h.opMu.Unlock()
		if err != nil {
			h.liveMu.Lock()
			h.buffered = append(batch, h.buffered...)
			h.drainPaused = true
			h.liveMu.Unlock()
			return err
		}
	}
}

// persistContiguous writes one validated batch; opMu held.
func (h *JsonlSessionHandle) persistContiguous(batch []session.SessionEvent) error {
	if h.access != sessionpersistence.AccessWrite {
		return &sessionpersistence.SessionReadOnlyError{SessionID: h.id, Operation: "append"}
	}
	if len(batch) == 0 {
		return nil
	}
	if err := h.ensureLease(); err != nil {
		return err
	}
	if err := sessionpersistence.AssertContiguous(h.id, batch, h.state.cursor); err != nil {
		return err
	}
	if h.state.tornTruncateTo >= 0 {
		if err := h.storage.truncateTornTail(h.header, h.state.tornTruncateTo); err != nil {
			return err
		}
		h.state.tornTruncateTo = -1
	}
	if h.state.hasRecoveredTail {
		if len(h.state.recoveredTail) > 0 {
			if err := h.storage.persistBatch(h.header, h.state.recoveredTail, h.state.materialized, h.state.inheritedEventCount); err != nil {
				return err
			}
		}
		h.state.recoveredTail = nil
		h.state.hasRecoveredTail = false
	}
	if err := h.storage.persistBatch(h.header, batch, h.state.materialized, h.state.inheritedEventCount); err != nil {
		return err
	}
	h.state.materialized = true
	h.state.cursor += len(batch)
	h.state.primed = nil
	h.observedLength = h.state.cursor
	return nil
}

func (h *JsonlSessionHandle) ensureLease() error {
	if h.lease != nil {
		return nil
	}
	lease, err := h.storage.acquireWriteLease(h.header)
	if err != nil {
		return err
	}
	h.lease = lease
	return nil
}

// run serializes one public mutation behind earlier ones.
func (h *JsonlSessionHandle) run(operation string, op func() error) error {
	if err := h.assertOpen(operation); err != nil {
		return err
	}
	h.opMu.Lock()
	defer h.opMu.Unlock()
	if err := h.assertOpen(operation); err != nil {
		return err
	}
	return op()
}

// pendingSession is a created session not yet materialized on disk.
type pendingSession struct {
	header              session.SessionHeader
	revision            sessionpersistence.SessionPersistenceRevision
	inheritedEventCount session.SessionLogOffset
}

// JsonlBackendTracker owns write claims, pending sessions, open handles and
// live routing for one backend.
type JsonlBackendTracker struct {
	name        string
	mu          sync.Mutex
	openHandles map[*JsonlSessionHandle]struct{}
	writers     map[session.SessionID]*JsonlSessionHandle // nil value = claim mid-construction
	pending     map[session.SessionID]pendingSession
	pendingIDs  []session.SessionID
	counter     int
}

// NewJsonlBackendTracker creates an empty tracker labelled name.
func NewJsonlBackendTracker(name string) *JsonlBackendTracker {
	return &JsonlBackendTracker{
		name:        name,
		openHandles: map[*JsonlSessionHandle]struct{}{},
		writers:     map[session.SessionID]*JsonlSessionHandle{},
		pending:     map[session.SessionID]pendingSession{},
	}
}

func (t *JsonlBackendTracker) registerCreated(header session.SessionHeader, inherited session.SessionLogOffset) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.writers[header.ID]; ok {
		return &sessionpersistence.SessionAlreadyExistsError{SessionID: header.ID}
	}
	t.writers[header.ID] = nil
	t.counter++
	t.pending[header.ID] = pendingSession{
		header:              header,
		revision:            sessionpersistence.SessionPersistenceRevision(fmt.Sprintf("memory:%s:%d", t.name, t.counter)),
		inheritedEventCount: inherited,
	}
	t.pendingIDs = append(t.pendingIDs, header.ID)
	return nil
}

func (t *JsonlBackendTracker) claimWrite(id session.SessionID) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.writers[id]; ok {
		return &sessionpersistence.SessionAlreadyOwnedError{SessionID: id}
	}
	t.writers[id] = nil
	return nil
}

func (t *JsonlBackendTracker) releaseClaim(id session.SessionID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.writers, id)
}

func (t *JsonlBackendTracker) pendingOf(id session.SessionID) (pendingSession, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.pending[id]
	return entry, ok
}

func (t *JsonlBackendTracker) hasPending(id session.SessionID) bool {
	_, ok := t.pendingOf(id)
	return ok
}

// waitClose waits for an in-progress close of id's writer, if any.
func (t *JsonlBackendTracker) waitClose(id session.SessionID) {
	t.mu.Lock()
	writer := t.writers[id]
	t.mu.Unlock()
	if writer == nil {
		return
	}
	if done := writer.closeCompletion(); done != nil {
		<-done
	}
}

// pendingEntries lists pending sessions in creation order.
func (t *JsonlBackendTracker) pendingEntries() []pendingSession {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]pendingSession, 0, len(t.pending))
	for _, id := range t.pendingIDs {
		if entry, ok := t.pending[id]; ok {
			out = append(out, entry)
		}
	}
	return out
}

func (t *JsonlBackendTracker) materialized(id session.SessionID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.deletePending(id)
}

func (t *JsonlBackendTracker) deletePending(id session.SessionID) {
	if _, ok := t.pending[id]; !ok {
		return
	}
	delete(t.pending, id)
	for i, pendingID := range t.pendingIDs {
		if pendingID == id {
			t.pendingIDs = append(t.pendingIDs[:i:i], t.pendingIDs[i+1:]...)
			break
		}
	}
}

func (t *JsonlBackendTracker) adopt(handle *JsonlSessionHandle) *JsonlSessionHandle {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.openHandles[handle] = struct{}{}
	if handle.access == sessionpersistence.AccessWrite {
		t.writers[handle.id] = handle
	}
	return handle
}

func (t *JsonlBackendTracker) release(handle *JsonlSessionHandle, materialized bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.openHandles, handle)
	if handle.access != sessionpersistence.AccessWrite {
		return
	}
	if t.writers[handle.id] == handle {
		delete(t.writers, handle.id)
	}
	if !materialized {
		t.deletePending(handle.id)
	}
}

func (t *JsonlBackendTracker) writer(id session.SessionID) *JsonlSessionHandle {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writers[id]
}

// flushAll drains and flushes every active writer; closed handles count as
// flushed.
func (t *JsonlBackendTracker) flushAll(ctx context.Context) error {
	t.mu.Lock()
	writers := make([]*JsonlSessionHandle, 0, len(t.writers))
	for _, writer := range t.writers {
		if writer != nil {
			writers = append(writers, writer)
		}
	}
	t.mu.Unlock()
	var errs []error
	for _, writer := range writers {
		err := writer.drainLive()
		if err == nil {
			err = writer.Flush(ctx)
		}
		var closed *sessionpersistence.SessionHandleClosedError
		if err != nil && !errors.As(err, &closed) {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return &aggregateError{msg: t.name + " flush failed", errs: errs}
	}
	return nil
}

// closeAll closes every open handle (the tracker's disposal).
func (t *JsonlBackendTracker) closeAll() error {
	t.mu.Lock()
	handles := make([]*JsonlSessionHandle, 0, len(t.openHandles))
	for handle := range t.openHandles {
		handles = append(handles, handle)
	}
	t.mu.Unlock()
	var errs []error
	for _, handle := range handles {
		if err := handle.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return &aggregateError{msg: t.name + " dispose failed", errs: errs}
	}
	return nil
}

// Install routes `session/event`, `session/flush` and `session/disposed`
// into this tracker's writers and closes every open handle on disposal.
func (t *JsonlBackendTracker) Install(ctx cordis.Context) error {
	logger := ctx.Logger()
	if _, err := ctx.EffectLabeled(t.name+" live routing and open handles", func() cordis.Effect {
		return cordis.Effect{func() {
			if err := t.closeAll(); err != nil {
				logger.Warn(err.Error(), nil)
			}
		}}
	}); err != nil {
		return err
	}
	if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		if writer := t.writer(s.ID()); writer != nil {
			writer.enqueueLive(event, func(err error) {
				logger.Warn(fmt.Sprintf(`session-persistence: background write for session "%s" failed (buffered events retained): %s`, string(s.ID()), jsErrorString(err)), nil)
			})
		}
	}); err != nil {
		return err
	}
	if _, err := session.OnFlush(ctx, func(c context.Context, s *session.Session) error {
		writer := t.writer(s.ID())
		if writer == nil {
			return nil
		}
		if err := writer.drainLive(); err != nil {
			return err
		}
		return writer.Flush(c)
	}); err != nil {
		return err
	}
	_, err := session.OnDisposed(ctx, func(s *session.Session) {
		writer := t.writer(s.ID())
		if writer == nil {
			return
		}
		go func() {
			if err := writer.Close(); err != nil {
				logger.Warn(fmt.Sprintf(`session-persistence: final drain for session "%s" failed: %s`, string(s.ID()), jsErrorString(err)), nil)
			}
		}()
	})
	return err
}

// jsErrorString mirrors JS String(error): "<Name>: <message>".
func jsErrorString(err error) string {
	if named, ok := err.(interface{ Name() string }); ok {
		return named.Name() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}

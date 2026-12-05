// Test-side controllable persistence backend for the resume/contract/scope
// transaction specs (DSH agent-loop tests spy on the real jsonl backend's
// `create`/`open`/handle methods; Go cannot monkey-patch, so the specs mount
// this in-memory backend instead).
//
// It keeps the contract-relevant behavior of the real backends:
//   - a create takes write ownership; a second write open fails as "already
//     owned";
//   - a session with no stored events leaves no artifact behind, so opening it
//     after its writer closed reports "not found";
//   - handles are single-owner, idempotent on close.

package agentloop

import (
	"context"
	"errors"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// fakePersistHooks injects failures into the backend (each is optional).
type fakePersistHooks struct {
	createErr error
	// openErr is returned by Open before any ownership check.
	openErr error
	// openBlocks makes Open wait until openRelease closes or ctx is done.
	openBlocks  bool
	openRelease chan struct{}
	// openBlocked is closed when a blocked Open begins.
	openBlocked chan struct{}
	// openStubborn makes a blocked Open wait for openRelease only: the caller's
	// cancellation cannot settle it (DSH `sessionPersistence.open = () =>
	// gate.promise`).
	openStubborn bool
	// openResultErr is returned by a blocked Open once it is released.
	openResultErr error
	// createBlocks makes Create wait like openBlocks (createStubborn ignores
	// the caller's cancellation, createBlocked is closed when it begins).
	createBlocks    bool
	createStubborn  bool
	createBlocked   chan struct{}
	createRelease   chan struct{}
	createResultErr error
	appendErr       error
	// closeErr is returned by the write handle's Close after it did its work.
	closeErr error
	readErr  error
	flushErr error
}

type fakeStored struct {
	header    session.SessionHeader
	inherited session.SessionLogOffset
	events    []session.SessionEvent
}

type fakePersistence struct {
	mu     sync.Mutex
	order  []session.SessionID
	stored map[session.SessionID]*fakeStored
	owned  map[session.SessionID]bool
	hooks  fakePersistHooks
	// writes records every successful append for assertions.
	writes []session.SessionEvent
	// closeAttempts counts every handle Close, including the ones that fail.
	closeAttempts int
}

func newFakePersistence() *fakePersistence {
	return &fakePersistence{
		stored: map[session.SessionID]*fakeStored{},
		owned:  map[session.SessionID]bool{},
	}
}

func (f *fakePersistence) setHooks(update func(*fakePersistHooks)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	update(&f.hooks)
}

func (f *fakePersistence) Create(ctx context.Context, header session.SessionHeader, options *sessionpersistence.SessionPersistenceCreateOptions) (sessionpersistence.SessionHandle, error) {
	f.mu.Lock()
	hooks := f.hooks
	f.mu.Unlock()
	if hooks.createBlocks {
		if hooks.createBlocked != nil {
			close(hooks.createBlocked)
		}
		if hooks.createStubborn {
			<-hooks.createRelease
		} else {
			select {
			case <-hooks.createRelease:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if hooks.createResultErr != nil {
			return nil, hooks.createResultErr
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hooks.createErr != nil {
		return nil, f.hooks.createErr
	}
	id := header.ID
	if _, ok := f.stored[id]; ok {
		return nil, &sessionpersistence.SessionAlreadyExistsError{SessionID: id}
	}
	entry := &fakeStored{header: header}
	if options != nil {
		if options.InheritedEventCount != nil {
			entry.inherited = *options.InheritedEventCount
		}
		if options.ParentSource != nil {
			entry.events = append(entry.events, options.ParentSource.Events...)
		}
	}
	f.stored[id] = entry
	f.order = append(f.order, id)
	f.owned[id] = true
	return &fakeHandle{store: f, id: id, access: sessionpersistence.AccessWrite, header: header, inherited: entry.inherited}, nil
}

func (f *fakePersistence) Open(ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	f.mu.Lock()
	hooks := f.hooks
	f.mu.Unlock()
	if hooks.openErr != nil {
		return nil, hooks.openErr
	}
	if hooks.openBlocks {
		if hooks.openBlocked != nil {
			close(hooks.openBlocked)
		}
		if hooks.openStubborn {
			<-hooks.openRelease
		} else {
			select {
			case <-hooks.openRelease:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if hooks.openResultErr != nil {
			return nil, hooks.openResultErr
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.stored[id]
	if !ok {
		return nil, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	if access == sessionpersistence.AccessWrite {
		if f.owned[id] {
			return nil, &sessionpersistence.SessionAlreadyOwnedError{SessionID: id}
		}
		f.owned[id] = true
	}
	return &fakeHandle{store: f, id: id, access: access, header: entry.header, inherited: entry.inherited}, nil
}

func (f *fakePersistence) Flush(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hooks.flushErr
}

func (f *fakePersistence) Stat(_ context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.stored[id]
	if !ok {
		return nil, nil
	}
	return &sessionpersistence.SessionPersistenceSnapshot{Header: entry.header}, nil
}

func (f *fakePersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []sessionpersistence.SessionPersistenceSnapshot{}
	for _, id := range f.order {
		if entry, ok := f.stored[id]; ok {
			out = append(out, sessionpersistence.SessionPersistenceSnapshot{Header: entry.header})
		}
	}
	return out, nil
}

// storedEvents returns the events currently stored for id.
func (f *fakePersistence) storedEvents(id session.SessionID) []session.SessionEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.stored[id]
	if !ok {
		return nil
	}
	return append([]session.SessionEvent{}, entry.events...)
}

// allWrites returns every event any handle appended, in order.
func (f *fakePersistence) allWrites() []session.SessionEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]session.SessionEvent{}, f.writes...)
}

// hasSession reports whether the backend still holds the identity.
func (f *fakePersistence) hasSession(id session.SessionID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.stored[id]
	return ok
}

// closeCount reports how many handle Close calls the backend has seen.
func (f *fakePersistence) closeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closeAttempts
}

type fakeHandle struct {
	store     *fakePersistence
	id        session.SessionID
	access    sessionpersistence.SessionAccess
	header    session.SessionHeader
	inherited session.SessionLogOffset
	closed    bool
	// closeErr overrides the backend's close failure for this handle.
	closeErr error
}

func (h *fakeHandle) ID() session.SessionID                         { return h.id }
func (h *fakeHandle) Header() session.SessionHeader                 { return h.header }
func (h *fakeHandle) InheritedEventCount() session.SessionLogOffset { return h.inherited }
func (h *fakeHandle) Access() sessionpersistence.SessionAccess      { return h.access }

func (h *fakeHandle) Read(_ context.Context, offset, length int) (sessionpersistence.SessionHandleReadResult, error) {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	if h.closed {
		return sessionpersistence.SessionHandleReadResult{}, &sessionpersistence.SessionHandleClosedError{SessionID: h.id, Operation: "read"}
	}
	if h.store.hooks.readErr != nil {
		return sessionpersistence.SessionHandleReadResult{}, h.store.hooks.readErr
	}
	entry := h.store.stored[h.id]
	events := entry.events
	if offset < 0 || length < 0 {
		return sessionpersistence.SessionHandleReadResult{}, errors.New("negative read arguments")
	}
	if offset >= len(events) {
		return sessionpersistence.SessionHandleReadResult{EventState: session.SeedDetached, Events: []session.SessionEvent{}}, nil
	}
	end := offset + length
	if length > len(events) || end > len(events) {
		end = len(events)
	}
	return sessionpersistence.SessionHandleReadResult{
		EventState: session.SeedDetached,
		Events:     append([]session.SessionEvent{}, events[offset:end]...),
	}, nil
}

func (h *fakeHandle) Append(_ context.Context, events []session.SessionEvent) error {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	if h.closed {
		return &sessionpersistence.SessionHandleClosedError{SessionID: h.id, Operation: "append"}
	}
	if h.access != sessionpersistence.AccessWrite {
		return &sessionpersistence.SessionReadOnlyError{SessionID: h.id, Operation: "append"}
	}
	if h.store.hooks.appendErr != nil {
		return h.store.hooks.appendErr
	}
	entry := h.store.stored[h.id]
	entry.events = append(entry.events, events...)
	h.store.writes = append(h.store.writes, events...)
	return nil
}

func (h *fakeHandle) Flush(context.Context) error {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	if h.access != sessionpersistence.AccessWrite {
		return &sessionpersistence.SessionReadOnlyError{SessionID: h.id, Operation: "flush"}
	}
	return h.store.hooks.flushErr
}

func (h *fakeHandle) Close() error {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	h.store.closeAttempts++
	if h.closed {
		return nil
	}
	h.closed = true
	if h.access == sessionpersistence.AccessWrite {
		delete(h.store.owned, h.id)
		// A session that never stored an event leaves no artifact: later opens
		// report absence, as the jsonl backend does for an empty session.
		if entry, ok := h.store.stored[h.id]; ok && len(entry.events) == 0 {
			delete(h.store.stored, h.id)
		}
	}
	if h.closeErr != nil {
		return h.closeErr
	}
	return h.store.hooks.closeErr
}

// --- plugin face ---

// fakePersistencePlugin provides the fake backend as the
// `sessionPersistence` service.
type fakePersistencePlugin struct{ backend *fakePersistence }

func (fakePersistencePlugin) Name() string { return "@test/fake-session-persistence" }

func (p fakePersistencePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(p.backend)); err != nil {
		return err
	}
	// The backend routes announced live events into the open write handle, as
	// the jsonl tracker does.
	_, err := session.OnEvent(ctx, func(subject *session.Session, event session.SessionEvent) {
		p.backend.route(subject.ID(), event)
	})
	return err
}

// route appends one announced live event to its session's write handle.
func (f *fakePersistence) route(id session.SessionID, event session.SessionEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.owned[id] {
		return
	}
	entry, ok := f.stored[id]
	if !ok {
		return
	}
	if len(entry.events) > 0 && int(event.Seq) < len(entry.events) {
		// Announcing a restored session republishes its stored prefix.
		return
	}
	entry.events = append(entry.events, event)
}

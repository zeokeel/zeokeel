// Go-only test fixtures: an in-memory persistence backend and a mounted
// engine (DSH tests use a test service and a mock persistence).

package sessionquery

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type storedSession struct {
	header    session.SessionHeader
	events    []session.SessionEvent
	revision  string
	inherited session.SessionLogOffset
}

type memoryPersistence struct {
	mu       sync.Mutex
	sessions map[session.SessionID]*storedSession
	order    []session.SessionID
	reads    int
	listErr  error
	readErr  error
	onRead   func(id session.SessionID)
	onList   func()

	readSignals []context.Context
	listSignals []context.Context
	readsByID   map[session.SessionID]int
	statCalls   int
	// readHook runs before a read result is returned (DSH readEffect /
	// readOverride); a non-nil error fails the read.
	readHook func(context.Context) error
	// listHook runs after the snapshots are built (DSH afterList).
	listHook func(context.Context) error
	// statHook runs before a stat result is returned.
	statHook func(context.Context, session.SessionID) error
	// readGate, when set, blocks one handle read until the returned channel is
	// closed or the read's context is cancelled (DSH `readOverride`).
	readGate func(session.SessionID) <-chan struct{}
	// listOverride, when set, replaces the listed snapshots.
	listOverride func(context.Context) ([]persistence.SessionPersistenceSnapshot, error)
}

func newMemoryPersistence() *memoryPersistence {
	return &memoryPersistence{sessions: map[session.SessionID]*storedSession{}, readsByID: map[session.SessionID]int{}}
}

// readCount reports how often one session log was read.
func (m *memoryPersistence) readCount(id session.SessionID) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.readsByID[id]
}

func (m *memoryPersistence) put(header session.SessionHeader, events []session.SessionEvent, revision string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[header.ID]; !ok {
		m.order = append(m.order, header.ID)
	}
	m.sessions[header.ID] = &storedSession{header: header, events: events, revision: revision}
}

func (m *memoryPersistence) Create(context.Context, session.SessionHeader, *persistence.SessionPersistenceCreateOptions) (persistence.SessionHandle, error) {
	return nil, errors.New("not supported")
}

func (m *memoryPersistence) Open(c context.Context, id session.SessionID, _ persistence.SessionAccess) (persistence.SessionHandle, error) {
	m.mu.Lock()
	stored, ok := m.sessions[id]
	m.mu.Unlock()
	if !ok {
		return nil, &persistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	return &memoryHandle{m: m, stored: stored}, nil
}

func (m *memoryPersistence) Flush(context.Context) error { return nil }

func (m *memoryPersistence) snapshot(stored *storedSession) persistence.SessionPersistenceSnapshot {
	return persistence.SessionPersistenceSnapshot{Header: stored.header, Revision: persistence.SessionPersistenceRevision(stored.revision), FormatStatus: persistence.FormatCurrent}
}

func (m *memoryPersistence) Stat(c context.Context, id session.SessionID) (*persistence.SessionPersistenceSnapshot, error) {
	m.mu.Lock()
	m.statCalls++
	hook := m.statHook
	m.mu.Unlock()
	if hook != nil {
		if err := hook(c, id); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, ok := m.sessions[id]
	if !ok {
		return nil, nil
	}
	snapshot := m.snapshot(stored)
	return &snapshot, nil
}

func (m *memoryPersistence) List(c context.Context) ([]persistence.SessionPersistenceSnapshot, error) {
	if m.onList != nil {
		m.onList()
	}
	m.mu.Lock()
	m.listSignals = append(m.listSignals, c)
	hook, override, failure := m.listHook, m.listOverride, m.listErr
	out := []persistence.SessionPersistenceSnapshot{}
	for _, id := range m.order {
		if stored, ok := m.sessions[id]; ok {
			out = append(out, m.snapshot(stored))
		}
	}
	m.mu.Unlock()
	if override != nil {
		var err error
		if out, err = override(c); err != nil {
			return nil, err
		}
	}
	if hook != nil {
		if err := hook(c); err != nil {
			return nil, err
		}
	}
	if err := c.Err(); err != nil {
		return nil, context.Cause(c)
	}
	if failure != nil {
		return nil, failure
	}
	return out, nil
}

type memoryHandle struct {
	m      *memoryPersistence
	stored *storedSession
}

func (h *memoryHandle) ID() session.SessionID                         { return h.stored.header.ID }
func (h *memoryHandle) Header() session.SessionHeader                 { return h.stored.header }
func (h *memoryHandle) InheritedEventCount() session.SessionLogOffset { return h.stored.inherited }
func (h *memoryHandle) Access() persistence.SessionAccess             { return persistence.AccessRead }
func (h *memoryHandle) Read(c context.Context, offset, length int) (persistence.SessionHandleReadResult, error) {
	if h.m.onRead != nil {
		h.m.onRead(h.stored.header.ID)
	}
	h.m.mu.Lock()
	h.m.reads++
	h.m.readsByID[h.stored.header.ID]++
	h.m.readSignals = append(h.m.readSignals, c)
	hook := h.m.readHook
	err := h.m.readErr
	h.m.mu.Unlock()
	if hook != nil {
		if hookErr := hook(c); hookErr != nil {
			return persistence.SessionHandleReadResult{}, hookErr
		}
	}
	if err != nil {
		return persistence.SessionHandleReadResult{}, err
	}
	h.m.mu.Lock()
	gate := h.m.readGate
	h.m.mu.Unlock()
	if gate != nil {
		if wait := gate(h.stored.header.ID); wait != nil {
			select {
			case <-wait:
			case <-c.Done():
				return persistence.SessionHandleReadResult{}, context.Cause(c)
			}
		}
	}
	return persistence.SessionHandleReadResult{EventState: session.SeedDetached, Events: append([]session.SessionEvent{}, h.stored.events...)}, nil
}
func (h *memoryHandle) Append(context.Context, []session.SessionEvent) error {
	return errors.New("read-only")
}
func (h *memoryHandle) Flush(context.Context) error { return nil }
func (h *memoryHandle) Close() error                { return nil }

type nullBackend struct{}

func (nullBackend) SearchSessions(context.Context, SessionSearchRequest) (SessionSearchPage[SessionSearchHit], error) {
	return SessionSearchPage[SessionSearchHit]{}, errors.New("unused")
}
func (nullBackend) SearchEvents(context.Context, SessionEventSearchRequest) (SessionEventSearchPage, error) {
	return SessionEventSearchPage{}, errors.New("unused")
}

type pluginFunc func(ctx cordis.Context) error

func (pluginFunc) Name() string                                        { return "test-plugin" }
func (f pluginFunc) Activate(ctx cordis.Context, _ cordis.Value) error { return f(ctx) }

type harness struct {
	root   cordis.Context
	engine *SessionQueryEngine
	store  *session.SessionStore
	disk   *memoryPersistence
}

func newHarness(t *testing.T, withPersistence bool, config Config) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(sp.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	h := &harness{root: root}
	if withPersistence {
		h.disk = newMemoryPersistence()
		if _, err := root.Provide(persistence.Key, persistence.SessionPersistence(h.disk)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := root.Plugin(pluginFunc(func(ctx cordis.Context) error {
		engine, err := NewSessionQueryEngine(ctx, config, nullBackend{})
		if err != nil {
			return err
		}
		h.engine = engine
		return engine.Provide()
	}), nil); err != nil {
		t.Fatal(err)
	}
	if h.engine == nil {
		t.Fatal("engine not mounted")
	}
	h.store, _ = root.Get(session.Key)
	return h
}

func header(id string, createdAt int64) session.SessionHeader {
	h := persistencetest.Meta(id, "/work")
	h.CreatedAt = createdAt
	return h
}

func (h *harness) live(t *testing.T, id string, createdAt int64, events []session.SessionEvent) *session.Session {
	t.Helper()
	meta := &session.SessionHeaderMeta{Cwd: "/work", CreatedAt: &createdAt}
	s, err := h.store.Create(h.root, session.SessionID(id), &session.CreateSessionOptions{Seed: events, Meta: meta})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func ev(t testing.TB, lines ...string) []session.SessionEvent {
	t.Helper()
	return persistencetest.Events(t, lines...)
}

func userMessage(seq int, time int64, text string) string {
	return fmt.Sprintf(`{"type":"user/message","seq":%d,"time":%d,"data":{"id":"u%d","role":"user","content":[{"type":"text","text":%q}],"source":{"kind":"user"}},"surfaceOp":"append"}`, seq, time, seq, text)
}

func titleEvent(seq int, time int64, title string) string {
	return fmt.Sprintf(`{"type":"session/title","seq":%d,"time":%d,"data":{"title":%q,"messageSeqs":[],"source":{"kind":"user"}}}`, seq, time, title)
}

func mustCode(t *testing.T, err error, code string) {
	t.Helper()
	if QueryErrorCode(err) != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

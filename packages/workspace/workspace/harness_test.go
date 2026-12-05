// Port of the harness of DSH packages/workspace/workspace/tests/workspace.spec.ts:
// the real storage / domain / registry composition over controllable
// header-only session peers, on the JSON backend.

package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
)

func header(id, cwd string, createdAt int64) session.SessionHeader {
	return session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: createdAt, Cwd: cwd}
}

// fakePersistence lists header-only snapshots; event bodies are never opened.
type fakePersistence struct {
	sessionpersistence.SessionPersistence
	mu      sync.Mutex
	headers []session.SessionHeader
	fail    error
	calls   int
}

func (p *fakePersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.fail != nil {
		return nil, p.fail
	}
	out := make([]sessionpersistence.SessionPersistenceSnapshot, len(p.headers))
	for i, h := range p.headers {
		out[i] = sessionpersistence.SessionPersistenceSnapshot{Header: h}
	}
	return out, nil
}

func (p *fakePersistence) set(headers ...session.SessionHeader) {
	p.mu.Lock()
	p.headers = headers
	p.mu.Unlock()
}

type harness struct {
	ctx         cordis.Context
	root        string
	persistence *fakePersistence
	registry    *WorkspaceRegistry
	fiber       *cordis.Fiber
	mu          sync.Mutex
	changes     []storagedomain.DomainChanged
}

func (h *harness) takeChanges() []storagedomain.DomainChanged {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.changes
	h.changes = nil
	return out
}

// boot composes storage + domain facility + persistence (+ optional session
// store) and mounts the registry, over the JSON unit under root.
func boot(t *testing.T, root string, persistence *fakePersistence, sessionStore bool) *harness {
	t.Helper()
	h, err := tryBoot(t, root, persistence, sessionStore)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func tryBoot(t *testing.T, root string, persistence *fakePersistence, sessionStore bool) (*harness, error) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(storage.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	hub, _ := ctx.Get(storage.Key)
	if _, err := hub.Backend.Register("memory", storagejson.NewJSONStorageBackend(root)); err != nil {
		t.Fatal(err)
	}
	facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "memory"})
	if _, err := hub.Mount(storagedomain.FormName, facility); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Provide(storagedomain.Key, facility); err != nil {
		t.Fatal(err)
	}
	if persistence == nil {
		persistence = &fakePersistence{}
	}
	if _, err := ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(persistence)); err != nil {
		t.Fatal(err)
	}
	if sessionStore {
		if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	h := &harness{ctx: ctx, root: root, persistence: persistence}
	ctx.On(storagedomain.EventChanged, func(args []cordis.Value) cordis.EventResult {
		h.mu.Lock()
		h.changes = append(h.changes, args[0].(storagedomain.DomainChanged))
		h.mu.Unlock()
		return cordis.Continue()
	})
	fiber, err := ctx.Plugin(Plugin{}, nil)
	if err != nil {
		return nil, err
	}
	if fiber.State() != cordis.Active {
		if fiber.Error() != nil {
			return nil, fiber.Error()
		}
		return nil, errors.New("registry is not active")
	}
	h.fiber = fiber
	h.registry, _ = ctx.Get(Key)
	h.takeChanges()
	return h, nil
}

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	dir := filepath.Join(parts...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ids(t *testing.T, r *WorkspaceRegistry) []WorkspaceID {
	t.Helper()
	list, err := r.List()
	must(t, err)
	out := make([]WorkspaceID, len(list))
	for i, w := range list {
		out[i] = w.ID()
	}
	return out
}

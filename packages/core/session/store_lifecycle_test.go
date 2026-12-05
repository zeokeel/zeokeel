// Port of the SessionStore rollback and lifetime cases of DSH
// packages/core/session/tests/session.spec.ts: a created Session is owned by
// its creating fiber, and a failing `session/created` announcement rolls the
// store entry back instead of leaking it.

package session

import (
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// detachablePlugin creates one Session from a disposable fiber (DSH's
// `ctx.plugin(inner => inner.sessions.create(...))` with `inject: ['sessions']`).
type detachablePlugin struct {
	create func(ctx cordis.Context) error
}

func (detachablePlugin) Name() string { return "@test/detachable" }

func (detachablePlugin) Inject() []string { return []string{ServiceName} }

func (p detachablePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return p.create(ctx)
}

func TestStoreDetachesSessionsWhenTheCreatingFiberIsDisposed(t *testing.T) {
	root, store := newStore(t)
	var created *Session
	fiber, err := root.Plugin(detachablePlugin{create: func(ctx cordis.Context) error {
		session, err := store.Create(ctx, SessionID("scoped"), nil)
		if err != nil {
			return err
		}
		created = session
		return nil
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if current, ok := store.Get("scoped"); !ok || current != created {
		t.Fatal("created session not registered")
	}
	var mu sync.Mutex
	observed := 0
	if _, err := OnEvent(root, func(*Session, SessionEvent) {
		mu.Lock()
		observed++
		mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Get("scoped"); ok {
		t.Fatal("session still registered after its creating fiber was disposed")
	}
	if _, err := created.Append(EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")}, llm.MessageSource{Kind: "user"}), &SurfaceIntent{SurfaceOp: AppendOp}); err == nil {
		t.Fatal("append outside a SessionStore succeeded")
	} else {
		mustErr(t, err, "cannot append outside a SessionStore")
	}
	mu.Lock()
	defer mu.Unlock()
	if observed != 0 {
		t.Fatalf("late events observed = %d", observed)
	}
}

func TestStoreRollsBackAFailingCreatedAnnouncement(t *testing.T) {
	root, store := newStore(t)
	var mu sync.Mutex
	var disposed []SessionID
	if _, err := OnDisposed(root, func(session *Session) {
		mu.Lock()
		disposed = append(disposed, session.ID())
		mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	threw := false
	if _, err := OnCreated(root, func(*Session) error {
		if !threw {
			threw = true
			return errCreatedBoom
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(root, "fixed", nil); err == nil {
		t.Fatal("creation succeeded")
	} else {
		mustErr(t, err, "boom created listener")
	}
	// The throwing announcement rolled the entry back instead of leaking it.
	if _, ok := store.Get("fixed"); ok {
		t.Fatal("rolled-back session still registered")
	}
	mu.Lock()
	if len(disposed) != 1 || disposed[0] != "fixed" {
		t.Fatalf("disposed = %v", disposed)
	}
	mu.Unlock()

	// A later create of the SAME id succeeds: the already-exists check is not
	// wedged, and its publication hooks are wired.
	var events []SessionEvent
	if _, err := OnEvent(root, func(_ *Session, event SessionEvent) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	session, err := store.Create(root, "fixed", nil)
	if err != nil {
		t.Fatal(err)
	}
	if current, ok := store.Get("fixed"); !ok || current != session {
		t.Fatal("recreated session not registered")
	}
	if _, err := session.Append(EventTurnStart, TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Append(EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")}, llm.MessageSource{Kind: "user"}), &SurfaceIntent{SurfaceOp: AppendOp}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 || events[len(events)-1].Type != EventUserMessage {
		t.Fatalf("events = %d", len(events))
	}
}

type createdBoomError struct{}

func (createdBoomError) Error() string { return "boom created listener" }

var errCreatedBoom = createdBoomError{}

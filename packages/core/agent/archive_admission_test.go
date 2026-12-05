// Port of DSH packages/core/agent/tests/archive-admission.spec.ts, over the
// real Workspace registry (storage-json backed) so `workspace/session-stop`
// is dispatched exactly as an archive does.

package agent_test

import (
	"context"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// noPersistence lists no stored sessions; the live SessionStore makes the
// test sessions known.
type noPersistence struct {
	sessionpersistence.SessionPersistence
}

func (noPersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}

func (noPersistence) Stat(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}

type archiveWorld struct {
	ctx      cordis.Context
	agents   *agent.AgentRegistry
	fiber    *cordis.Fiber
	sessions *session.SessionStore
	reader   func(id session.SessionID) []workspace.SessionActivity
}

func archiveHarness(t *testing.T) *archiveWorld {
	t.Helper()
	ctx := root(t)
	must(ctx.Plugin(storage.Plugin{}, nil))
	hub, _ := ctx.Get(storage.Key)
	must(hub.Backend.Register("memory", storagejson.NewJSONStorageBackend(t.TempDir())))
	facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "memory"})
	must(hub.Mount(storagedomain.FormName, facility))
	must(ctx.Provide(storagedomain.Key, facility))
	must(ctx.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(noPersistence{})))
	must(ctx.Plugin(session.Plugin{}, nil))
	if fiber := must(ctx.Plugin(workspace.Plugin{}, nil)); fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	w := &archiveWorld{ctx: ctx}
	// The outermost activity provider records what the chain reports.
	var last []workspace.SessionActivity
	must(workspace.OnSessionActivity(ctx, func(_ context.Context, _ workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
		rest, err := next()
		last = rest
		return rest, err
	}))
	must(ctx.Plugin(sessionprojection.Plugin{}, nil))
	w.fiber = must(ctx.Plugin(&agent.Plugin{}, nil))
	w.agents, _ = cordis.Get(ctx, agent.Key)
	w.sessions, _ = cordis.Get(ctx, session.Key)
	w.reader = func(id session.SessionID) []workspace.SessionActivity {
		last = nil
		value := ctx.WaterfallAsync(context.Background(), workspace.EventSessionActivity, []cordis.Value{workspace.SessionActivityRequest{SessionID: id}}, nil)
		_ = value
		return last
	}
	return w
}

func (w *archiveWorld) live(t *testing.T, id string, status agent.AgentStatus) *agenttest.Stub {
	t.Helper()
	s := must(w.sessions.Create(w.ctx, session.SessionID(id), nil))
	a := agenttest.WithSession(w.ctx, s)
	a.SetStatus(status)
	must(w.agents.Register(w.ctx, a))
	return a
}

func kinds(activity []workspace.SessionActivity) []string {
	out := []string{}
	for _, entry := range activity {
		out = append(out, entry.Kind)
	}
	return out
}

func TestReportsTheTurnFamilyOnlyWhileTheSessionsAgentIsRunningAheadOfLaterProviders(t *testing.T) {
	w := archiveHarness(t)
	busy := w.live(t, "busy", agent.StatusRunning)
	w.live(t, "quiet", agent.StatusIdle)
	must(workspace.OnSessionActivity(w.ctx, func(_ context.Context, _ workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
		return []workspace.SessionActivity{{Kind: "probe"}}, nil
	}))
	if got := kinds(w.reader("busy")); !reflect.DeepEqual(got, []string{"turn", "probe"}) {
		t.Fatalf("%v", got)
	}
	if got := kinds(w.reader("quiet")); !reflect.DeepEqual(got, []string{"probe"}) {
		t.Fatalf("%v", got)
	}
	// A Session without a live Agent has no turn that could run.
	if got := kinds(w.reader("cold-or-unknown")); !reflect.DeepEqual(got, []string{"probe"}) {
		t.Fatalf("%v", got)
	}
	busy.SetStatus(agent.StatusIdle)
	if got := kinds(w.reader("busy")); !reflect.DeepEqual(got, []string{"probe"}) {
		t.Fatalf("%v", got)
	}
}

func TestCancelsARunningTurnWithTheUserCauseWithoutKeepingTheInbox(t *testing.T) {
	w := archiveHarness(t)
	running := w.live(t, "stop-me", agent.StatusRunning)
	idle := w.live(t, "already-idle", agent.StatusIdle)
	registry, _ := cordis.Get(w.ctx, workspace.Key)
	for _, id := range []session.SessionID{"stop-me", "already-idle"} {
		if err := registry.ArchiveSession(id, workspace.ArchiveSessionOptions{StopActivity: true}); err != nil {
			t.Fatal(err)
		}
	}
	if got := running.Cancels(); len(got) != 1 || got[0].Cause != (session.AgentCancelCause{Kind: "user"}) || got[0].Options != nil {
		t.Fatalf("%+v", got)
	}
	if len(idle.Cancels()) != 0 {
		t.Fatal("idle agent cancelled")
	}
}

func TestStopsAnsweringOnceTheRegistryFiberIsDisposed(t *testing.T) {
	w := archiveHarness(t)
	watched := w.live(t, "watched", agent.StatusRunning)
	if got := kinds(w.reader("watched")); !reflect.DeepEqual(got, []string{"turn"}) {
		t.Fatalf("%v", got)
	}
	if err := w.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := kinds(w.reader("watched")); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	registry, _ := cordis.Get(w.ctx, workspace.Key)
	if err := registry.ArchiveSession("watched", workspace.ArchiveSessionOptions{StopActivity: true}); err != nil {
		t.Fatal(err)
	}
	if len(watched.Cancels()) != 0 {
		t.Fatal("cancelled after unload")
	}
}

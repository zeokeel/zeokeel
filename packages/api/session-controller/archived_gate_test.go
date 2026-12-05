// Port of DSH packages/api/session-controller/tests/archived-session-gate.host.spec.ts.
//
// The admission gate over the real Workspace registry: an archived Session, or
// a subagent descendant of one, runs no model step until it is restored.

package sessioncontroller

import (
	"context"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// gateHost is the fixture with a real Workspace registry mounted.
type gateHost struct {
	*testHost
	workspace *workspace.WorkspaceRegistry
}

// newGateHost composes storage, the workspace domain and the registry, then the
// controller (which installs the gate).
func newGateHost(t *testing.T) *gateHost {
	t.Helper()
	h := &gateHost{testHost: newTestHost(t, Options{ListWorkSliceMs: DefaultListWorkSliceMs})}
	mount(t, h.root, storage.Plugin{}, nil)
	hub, _ := cordis.Get(h.root, storage.Key)
	if _, err := hub.Backend.Register("memory", storagejson.NewJSONStorageBackend(t.TempDir())); err != nil {
		t.Fatal(err)
	}
	facility := storagedomain.NewDomainFacility(h.root, storagedomain.Config{Backend: "memory"})
	if _, err := hub.Mount(storagedomain.FormName, facility); err != nil {
		t.Fatal(err)
	}
	if _, err := h.root.Provide(storagedomain.Key, facility); err != nil {
		t.Fatal(err)
	}
	if _, err := h.root.Provide(sessionpersistence.Key,
		sessionpersistence.SessionPersistence(headerOnlyPersistence{})); err != nil {
		t.Fatal(err)
	}
	mount(t, h.root, workspace.Plugin{}, nil)
	registry, ok := cordis.Get(h.root, workspace.Key)
	if !ok || registry == nil {
		t.Fatal("workspace registry was not provided")
	}
	h.workspace = registry
	if err := h.controller.registerArchivedSessionGate(); err != nil {
		t.Fatal(err)
	}
	return h
}

// headerOnlyPersistence lists no stored headers; the fixture's Sessions are
// visible through the live store.
type headerOnlyPersistence struct {
	sessionpersistence.SessionPersistence
}

func (headerOnlyPersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}

// underSession attaches one Agent and reports the gate's answer.
func underSession(t *testing.T, h *gateHost, s *session.Session) bool {
	t.Helper()
	stub := &stubAgent{id: s.ID(), session: s, status: agent.StatusIdle, ctx: h.root}
	return underArchivedSession(h.root, stub)
}

func TestArchivedSessionGateRejectsAnArchivedSession(t *testing.T) {
	h := newGateHost(t)
	s := h.createSession(t, "archived-self", nil)
	if underSession(t, h, s) {
		t.Fatal("a Session nobody archived must pass the gate")
	}
	if err := h.workspace.ArchiveSession(s.ID(), workspace.ArchiveSessionOptions{}); err != nil {
		t.Fatal(err)
	}
	if !underSession(t, h, s) {
		t.Fatal("an archived Session must be rejected")
	}
}

func TestArchivedSessionGateFollowsTheSubagentLineage(t *testing.T) {
	h := newGateHost(t)
	parent := h.createSession(t, "archived-parent", nil)
	if err := h.workspace.ArchiveSession(parent.ID(), workspace.ArchiveSessionOptions{}); err != nil {
		t.Fatal(err)
	}
	child, err := h.sessions.Create(h.root, "subagent-child", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Origin: session.OriginSubagent, ParentSession: parent.ID()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !underSession(t, h, child) {
		t.Fatal("a subagent child of an archived Session must be rejected")
	}
	grandchild, err := h.sessions.Create(h.root, "subagent-grandchild", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Origin: session.OriginSubagent, ParentSession: child.ID()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !underSession(t, h, grandchild) {
		t.Fatal("an archived ancestor must be found through the subagent lineage")
	}
	// Restoring the ancestor lifts the gate for the whole lineage.
	if err := h.workspace.UnarchiveSession(parent.ID()); err != nil {
		t.Fatal(err)
	}
	if underSession(t, h, child) || underSession(t, h, grandchild) {
		t.Fatal("a restored Session must lift the gate for its lineage")
	}
}

func TestArchivedSessionGateDoesNotFollowForksOrUnrelatedSessions(t *testing.T) {
	h := newGateHost(t)
	parent := h.createSession(t, "forked-parent", nil)
	if err := h.workspace.ArchiveSession(parent.ID(), workspace.ArchiveSessionOptions{}); err != nil {
		t.Fatal(err)
	}
	// A fork of an archived Session is an independent conversation.
	fork, err := h.sessions.Create(h.root, "forked-child", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Origin: session.OriginSide, ParentSession: parent.ID()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if underSession(t, h, fork) {
		t.Fatal("a non-subagent child must not inherit the archived gate")
	}
	// A subagent whose parent is not stored is judged by the archive set.
	orphan, err := h.sessions.Create(h.root, "orphan-child", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Origin: session.OriginSubagent, ParentSession: "unretained-parent"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if underSession(t, h, orphan) {
		t.Fatal("an unretained unarchived parent must not gate its child")
	}
	// The subagent origin without a parent session stops the walk.
	rooted, err := h.sessions.Create(h.root, "rooted-subagent", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Origin: session.OriginSubagent},
	})
	if err != nil {
		t.Fatal(err)
	}
	if underSession(t, h, rooted) {
		t.Fatal("a subagent origin without a parent must stop the walk")
	}
}

// TestArchivedSessionGateRejectsAProposedStep asserts the installed
// `agent/pre-step` middleware answers `reject` for an archived Session.
func TestArchivedSessionGateRejectsAProposedStep(t *testing.T) {
	h := newGateHost(t)
	s := h.createSession(t, "gate-step", nil)
	stub := h.registerAgent(t, s, agent.StatusIdle)
	if err := h.workspace.ArchiveSession(s.ID(), workspace.ArchiveSessionOptions{}); err != nil {
		t.Fatal(err)
	}
	events := agent.AgentEvents(h.root, stub, nil)
	decision, err := agent.Waterfall(events, context.Background(), agent.EventPreStep,
		agent.PreStepPayload{Agent: stub}, func(context.Context) (agent.PreStepDecision, error) {
			return agent.PreStepDecision{Kind: agent.DecisionEnter}, nil
		})
	if err != nil {
		t.Fatalf("pre-step: %v", err)
	}
	if decision.Kind != agent.DecisionReject {
		t.Fatalf("decision = %+v, want reject", decision)
	}
}

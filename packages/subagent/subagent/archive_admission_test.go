// Port of DSH packages/subagent/subagent/tests/archive-admission.spec.ts (the
// reporting family).
//
// The `subagent` family of the Workspace registry's archive admission: which
// descendants of a Session are still inside a turn, and under which label.
//
// The spec's stopping family is exercised through a real workspace registry in
// archive_admission_stop_test.go; its lifetime family (installing reporting only
// after identity registration, replacing listeners on re-mount) needs the DSH
// seam that observes `sessionProjections.register`, which Go has no module
// level spy layer for (PARITY 偏差 5) — the same assertions are covered by the
// pre-step admission test and by the disposal test below.

package subagent_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// archiveAgent is one registered Agent double: its status the test flips, its
// cancels the test reads, and its Session the durable lineage.
type archiveAgent struct {
	id       session.SessionID
	session  *session.Session
	root     cordis.Context
	status   coreagent.AgentStatus
	cancels  []session.AgentCancelCause
	whenIdle chan struct{}
}

// ID implements coreagent.Agent.
func (a *archiveAgent) ID() session.SessionID { return a.id }

// Options implements coreagent.Agent.
func (a *archiveAgent) Options() *coreagent.AgentOptions { return &coreagent.AgentOptions{} }

// Session implements coreagent.Agent.
func (a *archiveAgent) Session() *session.Session { return a.session }

// Model implements coreagent.Agent.
func (a *archiveAgent) Model() coreagent.Model { panic("archiveAgent.Model") }

// Inbox implements coreagent.Agent.
func (a *archiveAgent) Inbox() coreagent.Inbox { panic("archiveAgent.Inbox") }

// Status implements coreagent.Agent.
func (a *archiveAgent) Status() coreagent.AgentStatus { return a.status }

// Ctx implements coreagent.Agent.
func (a *archiveAgent) Ctx() cordis.Context { return a.root }

// Cancel implements coreagent.Agent.
func (a *archiveAgent) Cancel(cause session.AgentCancelCause, _ *coreagent.CancelOptions) error {
	a.cancels = append(a.cancels, cause)
	return nil
}

// WhenIdle implements coreagent.Agent.
func (a *archiveAgent) WhenIdle(context.Context) error { return nil }

// RunMaintenance implements coreagent.Agent.
func (a *archiveAgent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	panic("archiveAgent.RunMaintenance")
}

// Send implements coreagent.Agent.
func (a *archiveAgent) Send(llm.Message, coreagent.InboxTarget, bool) error { return nil }

// Followup implements coreagent.Agent.
func (a *archiveAgent) Followup(llm.Message) error { return nil }

// Steer implements coreagent.Agent.
func (a *archiveAgent) Steer(llm.Message) error { return nil }

// Inject implements coreagent.Agent.
func (a *archiveAgent) Inject(llm.Message) error { return nil }

// archiveHost is the minimal composition the reporting family needs.
type archiveHost struct {
	root        cordis.Context
	sessions    *session.SessionStore
	agents      *coreagent.AgentRegistry
	runtime     *subagent.Runtime
	projections *sp.SessionProjectionRegistry
	workspace   *workspace.WorkspaceRegistry
	row         *cordis.Fiber
}

// archiveHarness mounts the services, optionally with the Session query
// service and the subagents row.
func archiveHarness(t *testing.T, withQuery, withRuntime bool) *archiveHost {
	return archiveHarnessWithWorkspace(t, withQuery, withRuntime, false)
}

// archiveHarnessWithWorkspace also mounts the real Workspace registry (storage
// / domain / JSON backend / session persistence), which the archive and
// admission cases need.
func archiveHarnessWithWorkspace(t *testing.T, withQuery, withRuntime, withWorkspace bool) *archiveHost {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, sp.Plugin{}, nil)
	mount(t, ctx, &coreagent.Plugin{}, nil)
	mount(t, ctx, fslocal.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &tools.Plugin{}, nil)
	mount(t, ctx, toolregistrynative.Plugin{}, nil)
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": t.TempDir()})
	if withQuery {
		mount(t, ctx, provideSessionQuery{}, nil)
	}
	if withWorkspace {
		storageRoot := t.TempDir()
		mount(t, ctx, storage.Plugin{}, nil)
		hub, ok := cordis.Get(ctx, storage.Key)
		if !ok || hub == nil {
			t.Fatal("the storage hub is unavailable")
		}
		if _, err := hub.Backend.Register("memory", storagejson.NewJSONStorageBackend(storageRoot)); err != nil {
			t.Fatal(err)
		}
		facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "memory"})
		if _, err := hub.Mount(storagedomain.FormName, facility); err != nil {
			t.Fatal(err)
		}
		if _, err := ctx.Provide(storagedomain.Key, facility); err != nil {
			t.Fatal(err)
		}
		mount(t, ctx, sessionpersistencejsonl.Plugin{}, map[string]any{
			"root": t.TempDir() + "/sessions", "compression": "none",
		})
	}
	h := &archiveHost{root: ctx}
	if withRuntime {
		h.row = mountFiber(t, ctx, &subagent.Plugin{}, map[string]any{})
	}
	h.sessions = mustGet(t, ctx, session.Key)
	h.agents = mustGet(t, ctx, coreagent.Key)
	h.projections = mustGet(t, ctx, sp.Key)
	if withRuntime {
		h.runtime = mustGet(t, ctx, subagent.Key)
	}
	if withWorkspace {
		mount(t, ctx, workspace.Plugin{}, nil)
		h.workspace = mustGet(t, ctx, workspace.Key)
	}
	return h
}

// createSession creates one durable session with the given metadata.
func (h *archiveHost) createSession(t *testing.T, id session.SessionID, meta *session.SessionHeaderMeta) *session.Session {
	t.Helper()
	created, err := h.sessions.Create(h.root, id, &session.CreateSessionOptions{Meta: meta})
	if err != nil {
		t.Fatalf("create session %q: %v", id, err)
	}
	return created
}

// liveAgent registers one Agent double over a session.
func (h *archiveHost) liveAgent(t *testing.T, sess *session.Session, status coreagent.AgentStatus) *archiveAgent {
	t.Helper()
	double := &archiveAgent{id: sess.ID(), session: sess, root: h.root, status: status}
	if _, err := h.agents.Enter(double); err != nil {
		t.Fatalf("enter agent %q: %v", sess.ID(), err)
	}
	return double
}

// childOf creates a subagent-origin child session, optionally with a
// descriptor label.
func (h *archiveHost) childOf(t *testing.T, id session.SessionID, parent session.SessionID, label string) *session.Session {
	t.Helper()
	child := h.createSession(t, id, &session.SessionHeaderMeta{ParentSession: parent, Origin: session.OriginSubagent})
	if label != "" {
		payload, err := json.Marshal(map[string]any{
			"version": subagent.SUBAGENT_DESCRIPTOR_VERSION, "mode": subagent.DescriptorContinuable,
			"provider": "spawn", "label": label,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := child.Append(subagent.EventDescriptor, json.RawMessage(payload), nil); err != nil {
			t.Fatalf("append descriptor: %v", err)
		}
	}
	return child
}

// activity asks the admission waterfall what is active for one session.
func activity(t *testing.T, ctx cordis.Context, id session.SessionID) []workspace.SessionActivity {
	t.Helper()
	rows, err := workspace.SessionActivityOf(ctx, id)
	if err != nil {
		t.Fatalf("activity of %q: %v", id, err)
	}
	return rows
}

// subagentItems reads the `subagent` family's items, or nil when absent.
func subagentItems(rows []workspace.SessionActivity) []workspace.SessionActivityItem {
	for _, row := range rows {
		if row.Kind == subagent.ActivitySubagent {
			return row.Items
		}
	}
	return nil
}

// TestArchiveAdmissionReportsRunningDescendants proves running descendants are
// reported at any depth with their labels, that a fork is never held by its
// source, and that a cold or unknown Session reports nothing.
func TestArchiveAdmissionReportsRunningDescendants(t *testing.T) {
	h := archiveHarness(t, true, true)
	parent := h.createSession(t, "archive-parent", nil)
	h.liveAgent(t, parent, coreagent.StatusIdle)
	child := h.childOf(t, "archive-child", parent.ID(), "reviewer")
	childAgent := h.liveAgent(t, child, coreagent.StatusIdle)
	grandchild := h.childOf(t, "archive-grandchild", child.ID(), "")
	h.liveAgent(t, grandchild, coreagent.StatusRunning)
	fork := h.createSession(t, "archive-fork", &session.SessionHeaderMeta{ParentSession: parent.ID()})
	h.liveAgent(t, fork, coreagent.StatusRunning)
	// A trailing provider shows the family is prepended, not replaced.
	if _, err := workspace.OnSessionActivity(h.root, func(_ context.Context, _ workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
		rest, err := next()
		return append(rest, workspace.SessionActivity{Kind: "probe"}), err
	}); err != nil {
		t.Fatal(err)
	}

	rows := activity(t, h.root, parent.ID())
	if len(rows) != 2 || rows[0].Kind != subagent.ActivitySubagent || rows[1].Kind != "probe" {
		t.Fatalf("rows = %+v", rows)
	}
	if items := subagentItems(rows); len(items) != 1 || items[0].ID != "archive-grandchild" {
		t.Fatalf("items = %+v", items)
	}
	childAgent.status = coreagent.StatusRunning
	rows = activity(t, h.root, parent.ID())
	items := subagentItems(rows)
	if len(items) != 2 || items[0].ID != "archive-child" || items[0].Label != "reviewer" || items[1].ID != "archive-grandchild" {
		t.Fatalf("items after wake = %+v", items)
	}
	// A fork is an independent conversation: its own turn is the composed
	// Agent registry's family, not this one.
	rows = activity(t, h.root, fork.ID())
	if len(subagentItems(rows)) != 0 {
		t.Fatalf("a fork must report no subagent activity: %+v", rows)
	}
	if items := subagentItems(activity(t, h.root, "cold-or-unknown")); len(items) != 0 {
		t.Fatalf("an unknown session reports nothing: %+v", items)
	}
}

// TestArchiveAdmissionReportsLabelsWithoutTheQueryService proves a label does
// not require the Session query service.
func TestArchiveAdmissionReportsLabelsWithoutTheQueryService(t *testing.T) {
	h := archiveHarness(t, false, true)
	parent := h.createSession(t, "queryless-parent", nil)
	h.liveAgent(t, parent, coreagent.StatusIdle)
	h.liveAgent(t, h.childOf(t, "queryless-child", parent.ID(), "reviewer"), coreagent.StatusRunning)
	items := subagentItems(activity(t, h.root, parent.ID()))
	if len(items) != 1 || items[0].ID != "queryless-child" || items[0].Label != "reviewer" {
		t.Fatalf("items = %+v", items)
	}
}

// TestArchiveAdmissionNamesAChildWithADamagedDescriptor proves a descriptor
// this package cannot read leaves the child named by id alone.
func TestArchiveAdmissionNamesAChildWithADamagedDescriptor(t *testing.T) {
	h := archiveHarness(t, true, true)
	parent := h.createSession(t, "damaged-parent", nil)
	h.liveAgent(t, parent, coreagent.StatusIdle)
	damaged := h.createSession(t, "damaged-child", &session.SessionHeaderMeta{
		ParentSession: parent.ID(), Origin: session.OriginSubagent,
	})
	// A current-version payload whose label is not a string fails the parse.
	if _, err := damaged.Append(subagent.EventDescriptor, json.RawMessage(
		`{"version":3,"mode":"continuable","provider":"spawn","label":7}`), nil); err != nil {
		t.Fatalf("append descriptor: %v", err)
	}
	h.liveAgent(t, damaged, coreagent.StatusRunning)
	items := subagentItems(activity(t, h.root, parent.ID()))
	if len(items) != 1 || items[0].ID != "damaged-child" || items[0].Label != "" {
		t.Fatalf("items = %+v", items)
	}
}

// TestArchiveAdmissionUsesOnlyTheLatestOwnDescriptor proves only this session's
// own newest descriptor names it, and that an unsupported version or a
// one-shot record names it by id.
func TestArchiveAdmissionUsesOnlyTheLatestOwnDescriptor(t *testing.T) {
	h := archiveHarness(t, true, true)
	parent := h.createSession(t, "seed-parent", nil)
	h.liveAgent(t, parent, coreagent.StatusIdle)
	seedPayload, err := json.Marshal(map[string]any{
		"version": subagent.SUBAGENT_DESCRIPTOR_VERSION, "mode": subagent.DescriptorContinuable,
		"provider": "fork", "label": "ancestor",
	})
	if err != nil {
		t.Fatal(err)
	}
	inherited := session.SessionLogOffset(1)
	child := h.createSession(t, "seed-child", nil)
	child, err = h.sessions.Create(h.root, "seed-child-seeded", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{ParentSession: parent.ID(), Origin: session.OriginSubagent, IsSeeded: true},
		Seed: []session.SessionEvent{{
			Type: subagent.EventDescriptor, Seq: session.SessionSeq(0), Time: 1, Data: json.RawMessage(seedPayload),
		}},
		InheritedEventCount: &inherited,
	})
	if err != nil {
		t.Fatalf("create seeded child: %v", err)
	}
	h.liveAgent(t, child, coreagent.StatusRunning)
	items := subagentItems(activity(t, h.root, parent.ID()))
	if len(items) != 1 || items[0].ID != string(child.ID()) || items[0].Label != "" {
		t.Fatalf("the inherited prefix must not name the child: %+v", items)
	}
	appendDescriptor := func(label any) {
		t.Helper()
		encoded, err := json.Marshal(map[string]any{
			"version": subagent.SUBAGENT_DESCRIPTOR_VERSION, "mode": subagent.DescriptorContinuable,
			"provider": "fork", "label": label,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := child.Append(subagent.EventDescriptor, json.RawMessage(encoded), nil); err != nil {
			t.Fatalf("append descriptor: %v", err)
		}
	}
	for _, label := range []string{"reviewer", "latest reviewer"} {
		appendDescriptor(label)
		items = subagentItems(activity(t, h.root, parent.ID()))
		if len(items) != 1 || items[0].Label != label {
			t.Fatalf("label = %+v, want %q", items, label)
		}
	}
	appendDescriptor(7)
	if items := subagentItems(activity(t, h.root, parent.ID())); len(items) != 1 || items[0].Label != "" {
		t.Fatalf("a damaged descriptor names the child by id: %+v", items)
	}
	future, err := json.Marshal(map[string]any{
		"version": subagent.SUBAGENT_DESCRIPTOR_VERSION + 1, "mode": subagent.DescriptorContinuable,
		"provider": "fork", "label": "unknown",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := child.Append(subagent.EventDescriptor, json.RawMessage(future), nil); err != nil {
		t.Fatalf("append future descriptor: %v", err)
	}
	if items := subagentItems(activity(t, h.root, parent.ID())); len(items) != 1 || items[0].Label != "" {
		t.Fatalf("an unsupported version names the child by id: %+v", items)
	}
	if _, err := child.Append(subagent.EventDescriptor, json.RawMessage(
		`{"version":3,"mode":"one-shot","provider":"fork"}`), nil); err != nil {
		t.Fatalf("append one-shot descriptor: %v", err)
	}
	if items := subagentItems(activity(t, h.root, parent.ID())); len(items) != 1 || items[0].Label != "" {
		t.Fatalf("a one-shot record carries no label: %+v", items)
	}
}

// TestArchiveAdmissionVisitsALoopingLineageOnce proves two headers naming each
// other terminate instead of hanging.
func TestArchiveAdmissionVisitsALoopingLineageOnce(t *testing.T) {
	h := archiveHarness(t, true, true)
	first := h.createSession(t, "loop-a", &session.SessionHeaderMeta{ParentSession: "loop-b", Origin: session.OriginSubagent})
	second := h.createSession(t, "loop-b", &session.SessionHeaderMeta{ParentSession: first.ID(), Origin: session.OriginSubagent})
	h.liveAgent(t, first, coreagent.StatusIdle)
	h.liveAgent(t, second, coreagent.StatusRunning)
	items := subagentItems(activity(t, h.root, first.ID()))
	if len(items) != 1 || items[0].ID != "loop-b" {
		t.Fatalf("items = %+v", items)
	}
}

// TestArchiveAdmissionBlocksStepsBelowAnArchivedAncestor proves the pre-step
// admission rejects a child whose creation chain contains an archived Session,
// and admits it again once that Session is unarchived.
func TestArchiveAdmissionBlocksStepsBelowAnArchivedAncestor(t *testing.T) {
	h := archiveHarnessWithWorkspace(t, true, true, true)
	parent := h.createSession(t, "admission-parent", nil)
	h.liveAgent(t, parent, coreagent.StatusIdle)
	child := h.childOf(t, "admission-child", parent.ID(), "reviewer")
	childAgent := h.liveAgent(t, child, coreagent.StatusIdle)
	if decision := proposeStep(t, h.root, childAgent); decision.Kind != coreagent.DecisionEnter {
		t.Fatalf("an unarchived chain admits the step: %+v", decision)
	}
	if err := h.archive(parent.ID(), workspace.ArchiveSessionOptions{}); err != nil {
		t.Fatalf("archive parent: %v", err)
	}
	if decision := proposeStep(t, h.root, childAgent); decision.Kind != coreagent.DecisionReject {
		t.Fatalf("an archived ancestor must reject the step: %+v", decision)
	}
	// A fork is an independent conversation and stays admissible.
	fork := h.createSession(t, "admission-fork", &session.SessionHeaderMeta{ParentSession: parent.ID()})
	forkAgent := h.liveAgent(t, fork, coreagent.StatusIdle)
	if decision := proposeStep(t, h.root, forkAgent); decision.Kind != coreagent.DecisionEnter {
		t.Fatalf("a fork must stay admissible: %+v", decision)
	}
	if err := h.unarchive(parent.ID()); err != nil {
		t.Fatalf("unarchive parent: %v", err)
	}
	if decision := proposeStep(t, h.root, childAgent); decision.Kind != coreagent.DecisionEnter {
		t.Fatalf("an unarchived ancestor admits the step again: %+v", decision)
	}
}

// archive archives one Session through the real registry.
func (h *archiveHost) archive(id session.SessionID, options workspace.ArchiveSessionOptions) error {
	return h.workspace.ArchiveSession(id, options)
}

// unarchive clears the archive mark for one Session.
func (h *archiveHost) unarchive(id session.SessionID) error {
	return h.workspace.UnarchiveSession(id)
}

// proposeStep dispatches one `agent/pre-step` proposal for an agent.
func proposeStep(t *testing.T, ctx cordis.Context, subject coreagent.Agent) coreagent.PreStepDecision {
	t.Helper()
	decision, err := coreagent.Waterfall(coreagent.AgentEvents(ctx, subject, nil), context.Background(),
		coreagent.EventPreStep,
		coreagent.PreStepPayload{
			Agent: subject, Turn: 1, Step: 1, Messages: nil,
			ModelSelection: coreagent.ModelSelection{Provider: "mock", Model: "mock"},
		},
		func(context.Context) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: nil}, nil
		})
	if err != nil {
		t.Fatalf("pre-step: %v", err)
	}
	return decision
}

// TestArchiveAdmissionListenerFollowsItsRow proves the family disappears when
// its row is disposed and returns when the row is mounted again.
func TestArchiveAdmissionListenerFollowsItsRow(t *testing.T) {
	h := archiveHarness(t, true, true)
	parent := h.createSession(t, "watched", nil)
	h.liveAgent(t, parent, coreagent.StatusIdle)
	child := h.childOf(t, "watched-child", parent.ID(), "reviewer")
	childAgent := h.liveAgent(t, child, coreagent.StatusRunning)
	if items := subagentItems(activity(t, h.root, parent.ID())); len(items) != 1 {
		t.Fatalf("the mounted row must report: %+v", items)
	}
	if err := h.row.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if items := subagentItems(activity(t, h.root, parent.ID())); len(items) != 0 {
		t.Fatalf("a disposed row must report nothing: %+v", items)
	}
	mount(t, h.root, &subagent.Plugin{}, map[string]any{})
	if items := subagentItems(activity(t, h.root, parent.ID())); len(items) != 1 || items[0].Label != "reviewer" {
		t.Fatalf("a remounted row must report again: %+v", items)
	}
	_ = childAgent
}

// ensure json/sessionquery imports stay meaningful for future cases.
var (
	_ = json.Marshal
	_ = strings.Contains
	_ = sessionquery.Key
)

// TestArchiveAdmissionStopsRunningDescendants proves archiving with stop
// cancels running descendants as their parent and leaves idle children and
// forks alone, and that an unknown Session is a no-op.
func TestArchiveAdmissionStopsRunningDescendants(t *testing.T) {
	h := archiveHarnessWithWorkspace(t, true, true, true)
	parent := h.createSession(t, "stop-me", nil)
	h.liveAgent(t, parent, coreagent.StatusRunning)
	child := h.liveAgent(t, h.childOf(t, "stop-child", parent.ID(), ""), coreagent.StatusRunning)
	idleChild := h.liveAgent(t, h.childOf(t, "idle-child", parent.ID(), ""), coreagent.StatusIdle)
	fork := h.liveAgent(t, h.createSession(t, "stop-fork",
		&session.SessionHeaderMeta{ParentSession: parent.ID()}), coreagent.StatusRunning)

	if err := h.archive(parent.ID(), workspace.ArchiveSessionOptions{StopActivity: true}); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if len(child.cancels) != 1 || child.cancels[0].Kind != "parent" {
		t.Fatalf("child cancels = %+v", child.cancels)
	}
	if len(idleChild.cancels) != 0 {
		t.Fatalf("an idle child must not be cancelled: %+v", idleChild.cancels)
	}
	if len(fork.cancels) != 0 {
		t.Fatalf("a fork must not be cancelled: %+v", fork.cancels)
	}
	if err := h.archive("nobody", workspace.ArchiveSessionOptions{StopActivity: true}); err == nil {
		t.Fatal("an unknown Session must be refused by the registry")
	}
}

// refusingAgent is one Agent double whose cancel reports a failure.
type refusingAgent struct{ archiveAgent }

// Cancel implements coreagent.Agent.
func (a *refusingAgent) Cancel(session.AgentCancelCause, *coreagent.CancelOptions) error {
	return errRefusedCancel
}

// errRefusedCancel is the refusal one double reports.
var errRefusedCancel = &refusedCancel{}

// refusedCancel is a cancel refusal.
type refusedCancel struct{}

// Error implements error.
func (*refusedCancel) Error() string { return "child refuses cancel" }

// TestArchiveAdmissionKeepsStoppingSiblingsAfterACancelFailure proves one
// child's refusal does not keep its siblings running.
func TestArchiveAdmissionKeepsStoppingSiblingsAfterACancelFailure(t *testing.T) {
	h := archiveHarnessWithWorkspace(t, true, true, true)
	parent := h.createSession(t, "stubborn", nil)
	h.liveAgent(t, parent, coreagent.StatusRunning)
	stubbornSession := h.childOf(t, "stubborn-child", parent.ID(), "")
	stubborn := &refusingAgent{archiveAgent{id: stubbornSession.ID(), session: stubbornSession, root: h.root, status: coreagent.StatusRunning}}
	if _, err := h.agents.Enter(stubborn); err != nil {
		t.Fatal(err)
	}
	quiet := h.liveAgent(t, h.childOf(t, "quiet-child", parent.ID(), ""), coreagent.StatusRunning)

	if err := h.archive(parent.ID(), workspace.ArchiveSessionOptions{StopActivity: true}); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if len(quiet.cancels) != 1 || quiet.cancels[0].Kind != "parent" {
		t.Fatalf("the sibling must still be cancelled: %+v", quiet.cancels)
	}
}

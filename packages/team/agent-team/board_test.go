// Port of the behavioural parts of DSH
// packages/team/agent-team/tests/team.spec.ts: the shared task board over a
// real Host (real session store, JSONL persistence, session projections,
// session query, agent loop, subagent runtime, working directory).

package agentteam_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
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
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
	"github.com/zeokeel/zeokeel/packages/team/agent-team"
)

// scriptedAdapter is a fake LlmAdapter answering every call with one text;
// an optional gate holds every call so a child stays observably live.
type scriptedAdapter struct {
	mu   sync.Mutex
	text string
	gate chan struct{}
}

// setGate installs (or clears) the call gate.
func (a *scriptedAdapter) setGate(gate chan struct{}) {
	a.mu.Lock()
	a.gate = gate
	a.mu.Unlock()
}

func (a *scriptedAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	text := a.text
	gate := a.gate
	a.mu.Unlock()
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText)}
	for _, r := range text {
		chunks = append(chunks, llm.TextDeltaChunk(0, string(r)))
	}
	chunks = append(chunks, llm.BlockEndChunk(0, llm.TextBlock(text)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 4, OutputTokens: 2}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil))
	if gate != nil {
		<-gate
	}
	return llm.ChunksOf(chunks...)
}

// host is one composed Team host plus the services the tests inspect.
type host struct {
	root     cordis.Context
	sessions *session.SessionStore
	agents   *agent.AgentRegistry
	runtime  *subagent.Runtime
	team     *agentteam.TeamService
	adapter  *scriptedAdapter
}

// noSearch is the unused session-query full-text backend.
type noSearch struct{}

func (noSearch) SearchSessions(context.Context, sessionquery.SessionSearchRequest) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
	return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, nil
}

func (noSearch) SearchEvents(context.Context, sessionquery.SessionEventSearchRequest) (sessionquery.SessionEventSearchPage, error) {
	return sessionquery.SessionEventSearchPage{}, nil
}

// provideSessionQuery provides the session-query service.
type provideSessionQuery struct{}

func (provideSessionQuery) Name() string { return "agent-team-test-session-query" }

func (provideSessionQuery) Activate(ctx cordis.Context, _ cordis.Value) error {
	engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, noSearch{})
	if err != nil {
		return err
	}
	return engine.Provide()
}

// fullTeamSteps is the plugin composition shared by these tests: the real
// transport-independent Host plus the real spawn provider.
func fullTeamSteps(t *testing.T, config cordis.Value, workdir, home string) []struct {
	plugin cordis.Plugin
	config cordis.Value
} {
	return []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{sessionpersistencejsonl.Plugin{}, map[string]any{"root": home + "/sessions", "compression": "none"}},
		{&agent.Plugin{}, nil},
		{llm.Plugin{}, nil},
		{provideSessionQuery{}, nil},
		{&systemprompt.Plugin{}, nil},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workdir}},
		{&agentloop.Plugin{}, map[string]any{"agents": []any{}}},
		{&subagent.Plugin{}, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4}},
		{&subagentspawninprocess.Plugin{}, nil},
		{&agentteam.Plugin{}, config},
	}
}

// compose mounts the whole composition.
func compose(t *testing.T, config cordis.Value) *host {
	t.Helper()
	// The temporary directories must outlive the fiber cascade that flushes
	// sessions on disposal.
	workdir, home := t.TempDir(), t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	for _, step := range fullTeamSteps(t, config, workdir, home) {
		fiber, err := ctx.Plugin(step.plugin, step.config)
		if err != nil || fiber.State() != cordis.Active {
			if err == nil {
				err = fiber.Error()
			}
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	h := &host{root: ctx, adapter: &scriptedAdapter{text: "done"}}
	h.sessions = mustGet(t, ctx, session.Key)
	h.agents = mustGet(t, ctx, agent.Key)
	h.runtime = mustGet(t, ctx, subagent.Key)
	h.team = mustGet(t, ctx, agentteam.Key)
	llmService := mustGet(t, ctx, llm.Key)
	if _, err := llmService.RegisterAdapter(ctx, []string{"test"}, h.adapter); err != nil {
		t.Fatal(err)
	}
	return h
}

// mustGet reads one service.
func mustGet[T any](t *testing.T, ctx cordis.Context, key cordis.ServiceKey[T]) T {
	t.Helper()
	value, ok := cordis.Get(ctx, key)
	if !ok {
		t.Fatalf("service %q is unavailable", key.Name())
	}
	return value
}

// createRoot creates one live top-level agent on the scripted route.
func (h *host) createRoot(t *testing.T, id session.SessionID) agent.Agent {
	t.Helper()
	handle, err := h.agents.Create(h.root, agent.CreateAgentOptions{
		SessionID:    id,
		Meta:         &agent.CreateAgentMeta{Cwd: t.TempDir()},
		AgentOptions: &agent.AgentOptions{Provider: "test", Model: "m1"},
	})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	return handle.Agent
}

// textOf joins one session's event types.
func eventTypes(s *session.Session) []string {
	types := []string{}
	for _, event := range s.Events() {
		types = append(types, event.Type)
	}
	return types
}

// countMode counts the session's own team/mode events.
func countMode(s *session.Session) int {
	count := 0
	for _, event := range s.Events() {
		if event.Type == agentteam.EventMode {
			count++
		}
	}
	return count
}

// mustFail asserts one error carries a Team code.
func mustFail(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s", code)
	}
	if !strings.Contains(err.Error(), "") {
		t.Fatal(err)
	}
	type coded interface{ ErrorCode() string }
	found := false
	for current := err; current != nil; {
		if value, ok := current.(coded); ok && value.ErrorCode() == code {
			found = true
			break
		}
		unwrapper, ok := current.(interface{ Unwrap() error })
		if !ok {
			break
		}
		current = unwrapper.Unwrap()
	}
	if !found {
		t.Fatalf("error %v does not carry %s", err, code)
	}
}

func TestSetEnabledAndIsEnabled(t *testing.T) {
	h := compose(t, nil)
	lead := h.createRoot(t, "team-root")
	if enabled, err := h.team.IsEnabled(lead); err != nil || enabled {
		t.Fatalf("new root = %v (%v)", enabled, err)
	}
	if _, err := h.team.ListTasks(lead); err == nil {
		t.Fatal("a disabled board must refuse reads")
	} else {
		mustFail(t, err, agentteam.CodeDisabled)
	}
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if enabled, _ := h.team.IsEnabled(lead); !enabled {
		t.Fatal("the root must be enabled")
	}
	// Saving the same selection appends no duplicate event.
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatal(err)
	}
	if countMode(lead.Session()) != 1 {
		t.Fatalf("team/mode events = %d", countMode(lead.Session()))
	}
	// An aborted selection appends nothing.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := h.team.SetEnabled(lead, false, cancelled); err == nil {
		t.Fatal("an aborted selection must fail")
	}
	if countMode(lead.Session()) != 1 {
		t.Fatal("an aborted selection must not append")
	}
	// A child shares the tree's mode but cannot change it.
	gate := make(chan struct{})
	var releaseSync sync.Once
	release := func() { releaseSync.Do(func() { h.adapter.setGate(nil); close(gate) }) }
	t.Cleanup(release)
	h.adapter.setGate(gate)
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "worker", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: lead, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("start child: %v", err)
	}
	child := waitLive(t, h, started.ChildID)
	if enabled, err := h.team.IsEnabled(child); err != nil || !enabled {
		t.Fatalf("the child must share the mode: %v (%v)", enabled, err)
	}
	if _, err := h.team.ListTasks(child); err != nil {
		t.Fatalf("the child must share the board: %v", err)
	}
	if err := h.team.SetEnabled(child, false, context.Background()); err != nil {
		mustFail(t, err, agentteam.CodeLeadRequired)
	} else {
		t.Fatal("a child must not change the tree's mode")
	}
	if err := h.team.SetEnabled(lead, false, context.Background()); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if enabled, _ := h.team.IsEnabled(child); enabled {
		t.Fatal("a root mode change must reach every descendant")
	}
	release()
	if _, err := started.Result.Wait(waitContext(t, 20*time.Second)); err != nil {
		t.Fatalf("child result: %v", err)
	}
}

// waitLive waits for one child agent to enter the registry.
func waitLive(t *testing.T, h *host, id session.SessionID) agent.Agent {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if live, ok := h.agents.Get(id); ok {
			return live
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("child %s never became live", id)
	return nil
}

func TestTaskBoardLifecycle(t *testing.T) {
	h := compose(t, nil)
	lead := h.createRoot(t, "board-root")
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatal(err)
	}
	first, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{
		Subject: "first", Description: "first task", WriteScopes: []string{"src", "./src", "src"},
	}, context.Background())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if first.ID != "task-1" || first.Revision != 1 || first.Status != agentteam.TaskPending || !first.Ready {
		t.Fatalf("first = %+v", first)
	}
	if len(first.WriteScopes) != 1 || first.WriteScopes[0] != "src" {
		t.Fatalf("write scopes = %v", first.WriteScopes)
	}
	second, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{
		Subject: "second", Description: "second task", BlockedBy: []agentteam.TeamTaskID{first.ID},
		WriteScopes: []string{"src/feature"},
	}, context.Background())
	if err != nil {
		t.Fatalf("create second: %v", err)
	}
	// A blocked claim is refused.
	if _, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
		TaskID: second.ID, ExpectedRevision: second.Revision, Action: agentteam.ActionClaim,
	}, context.Background()); err != nil {
		mustFail(t, err, agentteam.CodeTaskBlocked)
	} else {
		t.Fatal("a blocked task must not be claimed")
	}
	claimed, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
		TaskID: first.ID, ExpectedRevision: first.Revision, Action: agentteam.ActionClaim,
	}, context.Background())
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if claimed.Status != agentteam.TaskInProgress || claimed.OwnerID != string(lead.ID()) || claimed.OwnerName != "lead" {
		t.Fatalf("claimed = %+v", claimed)
	}
	// Overlapping write scopes are advisory warnings.
	blocked, err := h.team.GetTask(lead, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if blocked.Ready {
		t.Fatal("a task with an unfinished blocker is not ready")
	}
	if len(blocked.WriteScopeWarnings) != 1 || blocked.WriteScopeWarnings[0] != "write scopes overlap with task-1" {
		t.Fatalf("warnings = %v", blocked.WriteScopeWarnings)
	}
	// A stale revision is refused.
	if _, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
		TaskID: first.ID, ExpectedRevision: first.Revision, Action: agentteam.ActionComplete,
	}, context.Background()); err != nil {
		mustFail(t, err, agentteam.CodeTaskStaleRevision)
	} else {
		t.Fatal("a stale revision must be refused")
	}
	completed, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
		TaskID: first.ID, ExpectedRevision: claimed.Revision, Action: agentteam.ActionComplete,
	}, context.Background())
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if completed.Status != agentteam.TaskCompleted || completed.Revision != 3 {
		t.Fatalf("completed = %+v", completed)
	}
	ready, err := h.team.GetTask(lead, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !ready.Ready {
		t.Fatal("the dependent task must become ready")
	}
	// Claim, release, and reopen clear the owner fields.
	secondClaim, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
		TaskID: second.ID, ExpectedRevision: second.Revision, Action: agentteam.ActionClaim,
	}, context.Background())
	if err != nil {
		t.Fatalf("claim second: %v", err)
	}
	released, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
		TaskID: second.ID, ExpectedRevision: secondClaim.Revision, Action: agentteam.ActionRelease,
	}, context.Background())
	if err != nil {
		t.Fatalf("release: %v", err)
	}
	if released.Status != agentteam.TaskPending || released.OwnerID != "" || released.OwnerName != "" {
		t.Fatalf("released = %+v", released)
	}
	// Deletion is refused while a dependent task remains.
	if _, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
		TaskID: first.ID, ExpectedRevision: completed.Revision, Action: agentteam.ActionDelete,
	}, context.Background()); err != nil {
		mustFail(t, err, agentteam.CodeTaskHasDependents)
	} else {
		t.Fatal("deleting a live blocker must be refused")
	}
	// Unsupported and incomplete mutations.
	if _, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
		TaskID: first.ID, ExpectedRevision: completed.Revision, Action: agentteam.ActionEdit,
	}, context.Background()); err != nil {
		mustFail(t, err, agentteam.CodeInvalidArgument)
	} else {
		t.Fatal("an empty edit must be refused")
	}
	if _, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
		TaskID: first.ID, ExpectedRevision: completed.Revision, Action: "nope",
	}, context.Background()); err != nil {
		mustFail(t, err, agentteam.CodeInvalidArgument)
	} else {
		t.Fatal("an unsupported action must be refused")
	}
	rows, err := h.team.ListTasks(lead)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 2 || rows[0].ID != "task-1" || rows[1].ID != "task-2" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestTaskBoardLimitsAndTombstones(t *testing.T) {
	h := compose(t, map[string]any{"maxTasks": 1})
	lead := h.createRoot(t, "limits-root")
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatal(err)
	}
	first, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{Subject: "first", Description: "first"}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{Subject: "overflow", Description: "overflow"}, context.Background()); err != nil {
		mustFail(t, err, agentteam.CodeTaskLimit)
	} else {
		t.Fatal("the task limit must bind")
	}
	deleted, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
		TaskID: first.ID, ExpectedRevision: first.Revision, Action: agentteam.ActionDelete,
	}, context.Background())
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if deleted.Status != agentteam.TaskDeleted {
		t.Fatalf("deleted = %+v", deleted)
	}
	second, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{Subject: "second", Description: "second"}, context.Background())
	if err != nil {
		t.Fatalf("create after delete: %v", err)
	}
	if second.ID != "task-2" {
		t.Fatalf("second id = %q", second.ID)
	}
	tombstone, err := h.team.GetTask(lead, first.ID)
	if err != nil || tombstone.Status != agentteam.TaskDeleted {
		t.Fatalf("tombstone = %+v (%v)", tombstone, err)
	}
	rows, _ := h.team.ListTasks(lead)
	if len(rows) != 1 || rows[0].ID != "task-2" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestTaskBoardValidationErrors(t *testing.T) {
	h := compose(t, nil)
	lead := h.createRoot(t, "validation-root")
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, request := range []agentteam.CreateTeamTaskRequest{
		{Subject: " ", Description: "invalid"},
		{Subject: "invalid", Description: ""},
		{Subject: strings.Repeat("x", 201), Description: "too long"},
	} {
		if _, err := h.team.CreateTask(lead, request, context.Background()); err != nil {
			mustFail(t, err, agentteam.CodeInvalidArgument)
		} else {
			t.Fatalf("%+v must be rejected", request)
		}
	}
	first, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{Subject: "one", Description: "one"}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{
		Subject: "two", Description: "two", BlockedBy: []agentteam.TeamTaskID{first.ID},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{
		Subject: "bad", Description: "bad", BlockedBy: []agentteam.TeamTaskID{"missing"},
	}, context.Background()); err != nil {
		mustFail(t, err, agentteam.CodeTaskNotFound)
	} else {
		t.Fatal("a missing blocker must be refused")
	}
	for _, blockedBy := range [][]agentteam.TeamTaskID{{second.ID}, {first.ID}, {second.ID, second.ID}} {
		_, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
			TaskID: first.ID, ExpectedRevision: first.Revision, Action: agentteam.ActionSetDependencies, BlockedBy: blockedBy,
		}, context.Background())
		if err == nil {
			t.Fatalf("dependencies %v must be refused", blockedBy)
		}
	}
	for _, scope := range []string{"", ".", "..", "/root", `C:\root`, "C:root", "a//b", "a/../b"} {
		if _, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{
			Subject: "scope", Description: "scope", WriteScopes: []string{scope},
		}, context.Background()); err != nil {
			mustFail(t, err, agentteam.CodeInvalidWriteScope)
		} else {
			t.Fatalf("scope %q must be refused", scope)
		}
	}
	if _, err := h.team.GetTask(lead, "missing"); err != nil {
		mustFail(t, err, agentteam.CodeTaskNotFound)
	} else {
		t.Fatal("an unknown task must be refused")
	}
	// Invalid transitions.
	for _, action := range []agentteam.TeamTaskAction{agentteam.ActionRelease, agentteam.ActionComplete, agentteam.ActionReopen} {
		if _, err := h.team.UpdateTask(lead, agentteam.UpdateTeamTaskRequest{
			TaskID: first.ID, ExpectedRevision: first.Revision, Action: action,
		}, context.Background()); err != nil {
			mustFail(t, err, agentteam.CodeTaskInvalidTransition)
		} else {
			t.Fatalf("action %q must be refused", action)
		}
	}
}

func TestConcurrentCreatesAreSerialized(t *testing.T) {
	h := compose(t, nil)
	lead := h.createRoot(t, "concurrent-root")
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatal(err)
	}
	type result struct {
		id  agentteam.TeamTaskID
		err error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, subject := range []string{"one", "two"} {
		wg.Add(1)
		go func(subject string) {
			defer wg.Done()
			task, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{Subject: subject, Description: subject}, context.Background())
			results <- result{id: task.ID, err: err}
		}(subject)
	}
	wg.Wait()
	close(results)
	ids := map[agentteam.TeamTaskID]bool{}
	for outcome := range results {
		if outcome.err != nil {
			t.Fatalf("create: %v", outcome.err)
		}
		ids[outcome.id] = true
	}
	if !ids["task-1"] || !ids["task-2"] || len(ids) != 2 {
		t.Fatalf("ids = %v", ids)
	}
}

func TestCorruptProjectionRefusesTheBoard(t *testing.T) {
	h := compose(t, nil)
	lead := h.createRoot(t, "corrupt-root")
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := lead.Session().Append(agentteam.EventTask, map[string]any{
		"version": 2, "teamId": string(lead.ID()),
		"task": map[string]any{
			"id": "task-1", "revision": 2, "subject": "invalid", "description": "missing initial revision",
			"status": "pending", "blockedBy": []any{}, "writeScopes": []any{},
		},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.team.ListTasks(lead); err != nil {
		mustFail(t, err, agentteam.CodeStateCorrupt)
	} else {
		t.Fatal("a corrupt Team projection must refuse reads")
	}
	before := len(lead.Session().Events())
	if _, err := h.team.CreateTask(lead, agentteam.CreateTeamTaskRequest{Subject: "blocked", Description: "blocked"}, context.Background()); err == nil {
		t.Fatal("a corrupt Team projection must refuse mutations")
	}
	if len(lead.Session().Events()) != before {
		t.Fatal("a refused mutation must not append")
	}
}

func TestRemovedConfigKeysAreRejected(t *testing.T) {
	for _, key := range []string{"maxMembers", "maxMessageBytes", "disposalTimeoutMs"} {
		workdir, home := t.TempDir(), t.TempDir()
		ctx := cordis.Root()
		var failure error
		for _, step := range fullTeamSteps(t, map[string]any{key: 1}, workdir, home) {
			fiber, err := ctx.Plugin(step.plugin, step.config)
			if err != nil || fiber.State() != cordis.Active {
				if err == nil {
					err = fiber.Error()
				}
				failure = err
				break
			}
		}
		ctx.DisposeAll()
		if failure == nil || !strings.Contains(failure.Error(), key+" is no longer supported") {
			t.Fatalf("%s: %v", key, failure)
		}
	}
}

func TestInvalidTaskLimits(t *testing.T) {
	for _, value := range []any{float64(0), 1.5, float64(1) * 9007199254740992.0} {
		workdir, home := t.TempDir(), t.TempDir()
		ctx := cordis.Root()
		var failure error
		for _, step := range fullTeamSteps(t, map[string]any{"maxTasks": value}, workdir, home) {
			fiber, err := ctx.Plugin(step.plugin, step.config)
			if err != nil || fiber.State() != cordis.Active {
				if err == nil {
					err = fiber.Error()
				}
				failure = err
				break
			}
		}
		ctx.DisposeAll()
		if failure == nil {
			t.Fatalf("maxTasks %v must be rejected", value)
		}
	}
}

// waitContext bounds one wait.
func waitContext(t *testing.T, budget time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	t.Cleanup(cancel)
	return ctx
}

// Port of DSH packages/team/tool-agent-team/tests/tool-team.spec.ts (the Go
// forms): scoped visibility, the four tool results over the real tools
// pipeline, argument validation, and the `team:policy` prompt section.

package toolagentteam_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/scope"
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
	"github.com/zeokeel/zeokeel/packages/team/tool-agent-team"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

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

func (provideSessionQuery) Name() string { return "tool-agent-team-test-session-query" }

func (provideSessionQuery) Activate(ctx cordis.Context, _ cordis.Value) error {
	engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, noSearch{})
	if err != nil {
		return err
	}
	return engine.Provide()
}

// scriptedAdapter answers every model call with one text; an optional gate
// holds each call so a child stays observably live. Stream runs on the child's
// goroutine, so the gate is read and replaced through the mutex.
type scriptedAdapter struct {
	mu   sync.Mutex
	gate chan struct{}
}

func (a *scriptedAdapter) setGate(gate chan struct{}) {
	a.mu.Lock()
	a.gate = gate
	a.mu.Unlock()
}

func (a *scriptedAdapter) gateChan() chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.gate
}

func (a *scriptedAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText)}
	chunks = append(chunks, llm.TextDeltaChunk(0, "done"), llm.BlockEndChunk(0, llm.TextBlock("done")),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 3, OutputTokens: 1}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil))
	if gate := a.gateChan(); gate != nil {
		<-gate
	}
	return llm.ChunksOf(chunks...)
}

// host is one composed Team-tools host.
type host struct {
	root     cordis.Context
	sessions *session.SessionStore
	agents   *agent.AgentRegistry
	tools    *tools.ToolsService
	prompt   *systemprompt.SystemPrompt
	runtime  *subagent.Runtime
	team     *agentteam.TeamService
	adapter  *scriptedAdapter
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

// compose mounts the whole composition.
func compose(t *testing.T) *host {
	t.Helper()
	workdir, home := t.TempDir(), t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	steps := []struct {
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
		{&agentteam.Plugin{}, nil},
		{&toolagentteam.Plugin{}, nil},
	}
	for _, step := range steps {
		fiber, err := ctx.Plugin(step.plugin, step.config)
		if err != nil || fiber.State() != cordis.Active {
			if err == nil {
				err = fiber.Error()
			}
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	h := &host{
		root:     ctx,
		sessions: mustGet(t, ctx, session.Key),
		agents:   mustGet(t, ctx, agent.Key),
		tools:    mustGet(t, ctx, tools.Key),
		prompt:   mustGet(t, ctx, systemprompt.Key),
		runtime:  mustGet(t, ctx, subagent.Key),
		team:     mustGet(t, ctx, agentteam.Key),
		adapter:  &scriptedAdapter{},
	}
	llmService := mustGet(t, ctx, llm.Key)
	if _, err := llmService.RegisterAdapter(ctx, []string{"test"}, h.adapter); err != nil {
		t.Fatal(err)
	}
	return h
}

// createRoot creates one live top-level agent.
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

// visibleTeamTools lists the Team tools one Agent can see now.
func (h *host) visibleTeamTools(t *testing.T, a agent.Agent) []string {
	t.Helper()
	names := []string{}
	for _, name := range toolagentteam.TeamToolNames {
		definition, err := h.tools.Get(name, scope.ScopeOf(a.Ctx()))
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		if definition != nil {
			names = append(names, name)
		}
	}
	return names
}

// execute runs one Team tool through the real tools pipeline.
func (h *host) execute(t *testing.T, a agent.Agent, name, arguments string) tools.ToolExecutionResult {
	t.Helper()
	step, err := tools.CaptureToolStep(h.tools, a)
	if err != nil {
		t.Fatalf("capture step: %v", err)
	}
	result, err := tooltestkit.ExecuteToolFixture(h.root, tools.ToolExecutionInput{
		CallID:    "team-call",
		Name:      name,
		Arguments: json.RawMessage(arguments),
		Agent:     a,
		ToolStep:  step,
		Signal:    context.Background(),
	})
	if err != nil {
		t.Fatalf("execute %s: %v", name, err)
	}
	return result
}

// text joins one result's text blocks.
func text(result tools.ToolExecutionResult) string {
	var builder strings.Builder
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// decode decodes one success value body.
func decode(t *testing.T, result tools.ToolExecutionResult) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal([]byte(text(result)), &value); err != nil {
		t.Fatalf("decode %q: %v", text(result), err)
	}
	return value
}

func TestTeamToolsFollowTheMode(t *testing.T) {
	h := compose(t)
	lead := h.createRoot(t, "tools-root")
	if names := h.visibleTeamTools(t, lead); len(names) != 0 {
		t.Fatalf("a root without Team mode sees no Team tools: %v", names)
	}
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatal(err)
	}
	names := h.visibleTeamTools(t, lead)
	if len(names) != 4 || names[0] != "team_task_create" {
		t.Fatalf("visible = %v", names)
	}
	// The read-only tools declare concurrency safety.
	get, err := h.tools.Get("team_task_get", scope.ScopeOf(lead.Ctx()))
	if err != nil || get == nil || get.IsConcurrencySafe == nil {
		t.Fatalf("team_task_get = %+v (%v)", get, err)
	}
	// Turning the mode off withdraws them again.
	if err := h.team.SetEnabled(lead, false, context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := h.visibleTeamTools(t, lead); len(names) != 0 {
		t.Fatalf("a disabled tree still sees %v", names)
	}
}

func TestTaskToolsOverThePipeline(t *testing.T) {
	h := compose(t)
	lead := h.createRoot(t, "pipeline-root")
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatal(err)
	}
	created := h.execute(t, lead, "team_task_create",
		`{"subject":"  first  ","description":"first task","write_scopes":["src","./src"]}`)
	if created.IsError {
		t.Fatalf("create failed: %s", text(created))
	}
	body := decode(t, created)
	if body["id"] != "task-1" || body["subject"] != "first" || body["status"] != "pending" || body["ready"] != true {
		t.Fatalf("created = %v", body)
	}
	if _, ok := body["owner"]; ok {
		t.Fatalf("an unowned task carries no owner: %v", body)
	}
	scopes, _ := body["writeScopes"].([]any)
	if len(scopes) != 1 || scopes[0] != "src" {
		t.Fatalf("write scopes = %v", body["writeScopes"])
	}
	// Model-supplied ids are strings; a missing id is DSH's task error.
	missing := h.execute(t, lead, "team_task_get", `{"task_id":"missing"}`)
	if !missing.IsError || missing.Error == nil || missing.Error.Info == nil || missing.Error.Info.Code != agentteam.CodeTaskNotFound {
		t.Fatalf("missing = %+v", missing)
	}
	got := h.execute(t, lead, "team_task_get", `{"task_id":"task-1"}`)
	if got.IsError || decode(t, got)["id"] != "task-1" {
		t.Fatalf("get = %s", text(got))
	}
	// Claim by name (`lead`), then complete.
	claimed := h.execute(t, lead, "team_task_update",
		`{"task_id":"task-1","expected_revision":1,"action":"claim"}`)
	if claimed.IsError {
		t.Fatalf("claim = %s", text(claimed))
	}
	if decode(t, claimed)["owner"] != "lead" {
		t.Fatalf("claimed = %v", decode(t, claimed))
	}
	completed := h.execute(t, lead, "team_task_update",
		`{"task_id":"task-1","expected_revision":2,"action":"complete"}`)
	if completed.IsError || decode(t, completed)["status"] != "completed" {
		t.Fatalf("complete = %s", text(completed))
	}
	// The list reports tasks plus a cursor when the page is cut.
	second := h.execute(t, lead, "team_task_create", `{"subject":"second","description":"second"}`)
	if second.IsError {
		t.Fatalf("create second = %s", text(second))
	}
	page := decode(t, h.execute(t, lead, "team_task_list", `{"limit":1}`))
	tasks, _ := page["tasks"].([]any)
	if len(tasks) != 1 || page["nextCursor"] != float64(1) {
		t.Fatalf("page = %v", page)
	}
	// Filters: status, unowned, ready.
	unowned := decode(t, h.execute(t, lead, "team_task_list", `{"unowned":true}`))
	if rows, _ := unowned["tasks"].([]any); len(rows) != 1 {
		t.Fatalf("unowned = %v", unowned)
	}
	completedRows := decode(t, h.execute(t, lead, "team_task_list", `{"status":"completed"}`))
	if rows, _ := completedRows["tasks"].([]any); len(rows) != 1 {
		t.Fatalf("completed = %v", completedRows)
	}
	// Argument validation keeps DSH's TOOL_ARGS_INVALID path.
	for _, arguments := range []string{
		`{"cursor":-1}`, `{"limit":0}`, `{"limit":101}`, `{"owner":"lead","unowned":true}`,
	} {
		result := h.execute(t, lead, "team_task_list", arguments)
		if !result.IsError {
			t.Fatalf("%s must be refused", arguments)
		}
	}
	// A model-visible id for an unknown callback is refused, not silently null.
	if result := h.execute(t, lead, "team_task_get", `{"task_id":"task-2"}`); result.IsError {
		t.Fatalf("task-2 must exist: %s", text(result))
	}
}

func TestTaskOwnersByAgentName(t *testing.T) {
	h := compose(t)
	lead := h.createRoot(t, "owner-root")
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	released := false
	release := func() {
		if !released {
			released = true
			h.adapter.setGate(nil)
			close(gate)
		}
	}
	h.adapter.setGate(gate)
	t.Cleanup(release)
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "worker", Prompt: []llm.ContentBlock{llm.TextBlock("stay available")},
		Parent: lead, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("start child: %v", err)
	}
	// The durable catalog plus the live registry name the child `agent-1`.
	created := h.execute(t, lead, "team_task_create", `{"subject":"work","description":"assign by name"}`)
	if created.IsError {
		t.Fatalf("create = %s", text(created))
	}
	reassigned := h.execute(t, lead, "team_task_update",
		`{"task_id":"task-1","expected_revision":1,"action":"reassign","owner":"agent-1"}`)
	if reassigned.IsError {
		t.Fatalf("reassign = %s", text(reassigned))
	}
	body := decode(t, reassigned)
	if body["owner"] != "agent-1" {
		t.Fatalf("reassigned = %v", body)
	}
	if _, present := body["ownerId"]; present {
		t.Fatalf("the model-facing view hides ownerId: %v", body)
	}
	if _, present := body["ownerName"]; present {
		t.Fatalf("the model-facing view hides ownerName: %v", body)
	}
	listed := decode(t, h.execute(t, lead, "team_task_list", `{"owner":"agent-1"}`))
	rows, _ := listed["tasks"].([]any)
	if len(rows) != 1 {
		t.Fatalf("owner filter = %v", listed)
	}
	other := decode(t, h.execute(t, lead, "team_task_list", `{"owner":"lead"}`))
	if rows, _ := other["tasks"].([]any); len(rows) != 0 {
		t.Fatalf("lead filter = %v", other)
	}
	// The service records the child's path as the owner name.
	task, err := h.team.GetTask(lead, "task-1")
	if err != nil || task.OwnerID != string(started.ChildID) || task.OwnerName != "agent-1" {
		t.Fatalf("task = %+v (%v)", task, err)
	}
	release()
}

func TestTeamPolicySection(t *testing.T) {
	h := compose(t)
	lead := h.createRoot(t, "policy-root")
	step, err := tools.CaptureToolStep(h.tools, lead)
	if err != nil {
		t.Fatal(err)
	}
	assembly, err := h.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{
		Scope: scope.ScopeOf(lead.Ctx()),
		Extra: map[string]any{tools.ExtraToolStep: step},
	})
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	rendered, err := systemprompt.RenderPrompt(assembly)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rendered, "Agent Teams is available in this session") {
		t.Fatal("the policy must not appear without Team mode")
	}
	if err := h.team.SetEnabled(lead, true, context.Background()); err != nil {
		t.Fatal(err)
	}
	step, err = tools.CaptureToolStep(h.tools, lead)
	if err != nil {
		t.Fatal(err)
	}
	assembly, err = h.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{
		Scope: scope.ScopeOf(lead.Ctx()),
		Extra: map[string]any{tools.ExtraToolStep: step},
	})
	if err != nil {
		t.Fatal(err)
	}
	rendered, err = systemprompt.RenderPrompt(assembly)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"Agent Teams is available in this session",
		"Task readiness never starts an owner",
		"Task changes do not end wait_agent calls",
		"Write-scope overlap is advisory, not a lock",
	} {
		if !strings.Contains(rendered, expected) {
			t.Fatalf("the policy is missing %q: %s", expected, rendered)
		}
	}
	// The section sits at DSH's TEAM_POLICY order (600).
	if order := h.prompt.GetSectionOrder("TEAM_POLICY"); order != 600 {
		t.Fatalf("TEAM_POLICY order = %d", order)
	}
}

func TestRemovedConfigKeys(t *testing.T) {
	for _, key := range []string{"interrupt", "freshProvider", "forkProvider"} {
		ctx := cordis.Root()
		home, workdir := t.TempDir(), t.TempDir()
		var failure error
		for _, step := range []struct {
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
			{&subagent.Plugin{}, nil},
			{&subagentspawninprocess.Plugin{}, nil},
			{&agentteam.Plugin{}, nil},
			{&toolagentteam.Plugin{}, map[string]any{key: true}},
		} {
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

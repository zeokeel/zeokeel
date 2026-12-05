// Port of DSH packages/experimental/timeline/tests/delegation.spec.ts:
// manager-owned delegated planning through the real tools pipeline, prompt
// assembly, and AgentLoop.

package timeline

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// delExec dispatches one call through the selected root registry and the
// full tool pipeline (DSH tests/execute-tool.ts).
func delExec(f *timelineFixture, agent coreagent.Agent, name string, args any) tools.ToolExecutionResult {
	f.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		f.t.Fatal(err)
	}
	sequence := f.sequence.Add(1)
	id := llm.ToolCallID("pipeline-" + itoa(int(sequence)))
	batch, err := f.tools.Execute(tools.ToolBatchInput{
		Calls: []llm.ContentBlock{llm.ToolCallBlock(id, name, string(raw))}, Signal: context.Background(), Agent: agent,
	})
	if err != nil {
		f.t.Fatalf("execute %s: %v", name, err)
	}
	if len(batch.Results) == 0 {
		f.t.Fatal("Missing fixture tool result")
	}
	return batch.Results[0].Result
}

// delResultText joins the text content of one result.
func delResultText(result tools.ToolExecutionResult) string {
	text := ""
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			text += block.Text
		}
	}
	return text
}

// delCreate creates another Agent with durable session metadata.
func delCreate(f *timelineFixture, id string, meta *coreagent.CreateAgentMeta, route bool) coreagent.Agent {
	f.t.Helper()
	registry, _ := cordis.Get(f.ctx, coreagent.Key)
	options := coreagent.CreateAgentOptions{SessionID: session.SessionID(id), Meta: meta}
	if route {
		options.AgentOptions = &coreagent.AgentOptions{Provider: "fixture", Model: "timeline"}
	}
	handle, err := registry.Create(f.ctx, options)
	if err != nil {
		f.t.Fatalf("create %s: %v", id, err)
	}
	return handle.Agent
}

// delAssemble assembles the prompt of one Agent.
func delAssemble(f *timelineFixture, agent coreagent.Agent, signal context.Context) *systemprompt.PromptAssembly {
	f.t.Helper()
	prompt, _ := cordis.Get(f.ctx, systemprompt.Key)
	var actx *systemprompt.AssembleContext
	if signal == nil {
		actx = coreagent.AssembleContextFor(agent)
	} else {
		actx = coreagent.AssembleContextFor(agent, signal)
	}
	assembly, err := prompt.Assemble(context.Background(), actx)
	if err != nil {
		f.t.Fatalf("assemble: %v", err)
	}
	return assembly
}

func delSection(assembly *systemprompt.PromptAssembly, name string) (string, bool) {
	for _, section := range assembly.Sections {
		if section.Name == name {
			return section.Text, true
		}
	}
	return "", false
}

func delContext(assembly *systemprompt.PromptAssembly, name string) (string, bool) {
	for _, item := range assembly.Contexts {
		if item.Name == name {
			return item.Text, true
		}
	}
	return "", false
}

// delTool defines a fixed-text tool.
func delTool(t *testing.T, name, description string, execute func() string) *tools.ToolDefinition {
	t.Helper()
	definition, err := tools.DefineTool(tools.DefineToolOptions[json.RawMessage, TextValue]{
		Name: name, Description: description, Output: textOutput,
		Execute: func(json.RawMessage, *tools.ToolExecution) (TextValue, error) {
			return TextValue{Content: execute()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return definition
}

// delSetVolatile replaces one live setting.
func delSetVolatile(t *testing.T, target *cosmokit.Volatile, value any) {
	t.Helper()
	next, err := cosmokit.CreateVolatile(value)
	if err != nil {
		t.Fatal(err)
	}
	cosmokit.UpdateVolatile(target, next)
}

// delDisposePlugin unloads the Timeline plugin fiber.
func delDisposePlugin(f *timelineFixture) {
	f.t.Helper()
	fiber := f.storage().ctx.Fiber()
	if fiber == nil {
		f.t.Fatal("missing Timeline fiber")
	}
	if err := fiber.DisposeAsync(context.Background()); err != nil {
		f.t.Fatalf("dispose: %v", err)
	}
}

func delHasTimelineTools(f *timelineFixture, agent coreagent.Agent, exact string) bool {
	f.t.Helper()
	all, err := f.tools.GetAll(agent)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, definition := range all {
		if (exact == "" && strings.HasPrefix(definition.Name, "timeline_")) || definition.Name == exact {
			return true
		}
	}
	return false
}

func TestDelegationLimitsGuidanceWhenRestoredWorkerAncestryIsMissingOrCyclic(t *testing.T) {
	f := setupTimeline(t, nil)
	storage := f.storage()
	guidance := func(agent coreagent.Agent) string { return delegationContext(f.ctx, agent, storage) }
	detached := delCreate(f, "worker-detached", &coreagent.CreateAgentMeta{Origin: session.OriginSubagent}, false)
	if got := guidance(detached); got != "Report assigned work to the delegating agent." {
		t.Fatalf("detached = %q", got)
	}
	child := delCreate(f, "worker-detached-child", &coreagent.CreateAgentMeta{Origin: session.OriginSubagent, ParentSession: detached.Session().ID()}, false)
	if got := guidance(child); !strings.Contains(got, "parent worker-detached") || strings.Contains(got, "plan owner") {
		t.Fatalf("child = %q", got)
	}
	worker := delCreate(f, "worker-left", &coreagent.CreateAgentMeta{Origin: session.OriginSubagent, ParentSession: "worker-right"}, false)
	delCreate(f, "worker-right", &coreagent.CreateAgentMeta{Origin: session.OriginSubagent, ParentSession: "worker-left"}, false)
	if got := guidance(worker); got != "Report assigned work to parent worker-right." {
		t.Fatalf("cyclic = %q", got)
	}
}

func TestDelegationHidesWorkerPlanningKeepsForksIndependentAndSharesReferences(t *testing.T) {
	f := setupTimeline(t, map[string]any{"language": "zh-CN"})
	delExec(f, f.agent, ToolTree, map[string]any{"action": "start", "title": "Verify session recovery"})
	delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "restore", "title": "Restore saved work", "status": "active"},
	}})
	firstTree := string(f.view().ActiveTreeID)
	manager := f.agent.Session().ID()
	worker := delCreate(f, "timeline-worker", &coreagent.CreateAgentMeta{Origin: session.OriginSubagent, ParentSession: manager}, true)
	nested := delCreate(f, "timeline-nested-worker", &coreagent.CreateAgentMeta{Origin: session.OriginSubagent, ParentSession: worker.Session().ID()}, true)
	fork := delCreate(f, "timeline-user-fork", &coreagent.CreateAgentMeta{ParentSession: manager}, true)
	for _, agent := range []coreagent.Agent{worker, nested} {
		if delHasTimelineTools(f, agent, "") {
			t.Fatalf("%s sees planning tools", agent.ID())
		}
		assembly := delAssemble(f, agent, nil)
		guidance, _ := delSection(assembly, "timeline:planning")
		if !strings.Contains(guidance, "The manager owns the shared Timeline tree") || strings.Contains(guidance, "timeline_pull") ||
			strings.Contains(guidance, "简体中文") || strings.Contains(guidance, "task-tree content only") {
			t.Fatalf("worker guidance = %q", guidance)
		}
		state, _ := delContext(assembly, "timeline:state")
		if !containsAll(state, firstTree, "plan owner "+string(manager), "latest assignment message") || strings.Contains(state, "Restore saved work") {
			t.Fatalf("worker context = %q", state)
		}
		if trees := f.storage().StateOf(agent.Session()).View.Trees; len(trees) != 0 {
			t.Fatalf("worker trees = %v", trees)
		}
	}
	if !delHasTimelineTools(f, fork, ToolTree) {
		t.Fatal("a user fork lost timeline_tree")
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	before, _ := delContext(delAssemble(f, worker, signal), "timeline:state")
	delExec(f, f.agent, ToolTree, map[string]any{"action": "start", "title": "Review the next release"})
	secondTree := string(f.view().ActiveTreeID)
	if same, _ := delContext(delAssemble(f, worker, signal), "timeline:state"); same != before {
		t.Fatalf("same-turn context changed: %q", same)
	}
	next, cancelNext := context.WithCancel(context.Background())
	defer cancelNext()
	if text, _ := delContext(delAssemble(f, worker, next), "timeline:state"); !strings.Contains(text, secondTree) {
		t.Fatalf("next-turn context = %q", text)
	}
	delSetVolatile(t, f.storage().config.input.AllowTodo, true)
	if definition, _ := f.tools.Get(ToolTasks, worker); definition != nil {
		t.Fatal("allowTodo exposed worker planning")
	}
	delDisposePlugin(f)
	// An agent-local restriction must not survive the plugin that owns it.
	if _, err := f.tools.Register(f.ctx, delTool(t, ToolTasks, "Replacement planning tool", func() string { return "Available" })); err != nil {
		t.Fatal(err)
	}
	if definition, _ := f.tools.Get(ToolTasks, worker); definition == nil {
		t.Fatal("the unloaded worker mask still hides the replacement")
	}
	if result := delExec(f, worker, ToolTasks, map[string]any{}); result.IsError {
		t.Fatalf("replacement call = %#v", result)
	}
}

func TestDelegationDeniesStaleAndAgentLocalWorkerWrites(t *testing.T) {
	f := setupTimeline(t, nil)
	delExec(f, f.agent, ToolTree, map[string]any{"action": "start", "title": "Recovery checks"})
	delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{
		map[string]any{"id": "restore", "title": "Restore saved work", "status": "active", "done": []any{1, 4}},
	}})
	tree := string(f.view().ActiveTreeID)
	if tree == "" {
		t.Fatal("The manager tree must exist")
	}
	annotation := newID("note", "")
	if _, err := f.edit(UserEdit{
		Action: "annotate", SessionID: string(f.agent.Session().ID()), ID: annotation,
		Target: &AnnotationTarget{Kind: "task", Tree: tree, Task: "restore"}, Text: "Check whether restart preserves notes.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tools.Register(f.ctx, delTool(t, "todo_write", "Inherited Todo", func() string { return "Unexpected write" })); err != nil {
		t.Fatal(err)
	}
	worker := delCreate(f, "timeline-stale-worker", &coreagent.CreateAgentMeta{Origin: session.OriginSubagent, ParentSession: f.agent.Session().ID()}, true)
	if definition, _ := f.tools.Get("todo_write", worker); definition != nil {
		t.Fatal("a worker sees inherited Todo")
	}
	writes := 0
	if _, err := f.tools.Register(worker.Ctx(), delTool(t, ToolTasks, "Agent-local override", func() string { writes++; return "Unexpected write" })); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{ToolTree, "todo_write"} {
		if _, err := f.tools.Register(worker.Ctx(), delTool(t, name, "Agent-local override", func() string { return "Unexpected write" })); err != nil {
			t.Fatal(err)
		}
	}
	todo := delExec(f, worker, "todo_write", map[string]any{})
	if !todo.IsError || todo.Error == nil || todo.Error.Info == nil || todo.Error.Info.Code != CodeToolUnavailable {
		t.Fatalf("todo = %#v", todo)
	}
	if content, _ := json.Marshal(todo.Content); !strings.Contains(string(content), "delegating agent owns the shared task tree") {
		t.Fatalf("todo content = %s", content)
	}
	for _, name := range []string{ToolTasks, ToolRead, ToolReply, ToolPull} {
		if denied := delExec(f, worker, name, map[string]any{"tree": tree, "id": annotation, "tasks": []any{}}); !denied.IsError {
			t.Fatalf("%s was not denied", name)
		}
	}
	if writes != 0 {
		t.Fatalf("writes = %d", writes)
	}
	if trees := f.storage().StateOf(worker.Session()).View.Trees; len(trees) != 0 {
		t.Fatalf("worker trees = %v", trees)
	}
	task := f.view().Trees[0].Tasks[0]
	if task.Status != "active" || task.Done != [2]float64{1, 4} {
		t.Fatalf("manager task = %#v", task)
	}
	id := f.view().Annotations[0].ID
	delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "restore", "status": "blocked", "note": "The restart fixture is missing."}}})
	delExec(f, f.agent, ToolTasks, map[string]any{"tasks": []any{map[string]any{"id": "restore", "status": "done", "note": "Restart preserves saved notes."}}})
	if result := delExec(f, f.agent, ToolReply, map[string]any{"id": id, "text": "Saved notes survive restart."}); result.IsError {
		t.Fatalf("reply = %s", delResultText(result))
	}
	if reply := f.view().Annotations[0].Reply; reply == nil || !strings.Contains(reply.Text, "Saved notes survive restart") {
		t.Fatalf("reply = %#v", reply)
	}
}

// delProgramRoot is the spec's literal root registry: it offers only its
// program entry and ignores registrations and inclusions.
type delProgramRoot struct{ program *tools.ToolDefinition }

func (r *delProgramRoot) Register(*tools.ToolDefinition) (func(), error) { return func() {}, nil }
func (r *delProgramRoot) Include(tools.ToolSource) (func(), error)       { return func() {}, nil }
func (r *delProgramRoot) Get(name string, _ scope.ScopeKey) (*tools.ToolDefinition, error) {
	if name == r.program.Name {
		return r.program, nil
	}
	return nil, nil
}
func (r *delProgramRoot) GetAll(scope.ScopeKey) ([]*tools.ToolDefinition, error) {
	return []*tools.ToolDefinition{r.program}, nil
}

func TestDelegationManagesAnAgentUnderAProgramOnlyRoot(t *testing.T) {
	f := setupTimeline(t, nil)
	program := delTool(t, "program", "Program entry", func() string { return "ran" })
	root := &delProgramRoot{program: program}
	preset := &struct{ name string }{"preset"}
	presetScope, err := scope.CreateScope(f.ctx, preset, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tools.SetRoot(presetScope.Ctx, root); err != nil {
		t.Fatal(err)
	}
	todo := delTool(t, "todo_write", "Inherited Todo", func() string { return "Unexpected write" })
	if _, err := f.tools.Register(f.ctx, todo); err != nil {
		t.Fatal(err)
	}
	registry, _ := cordis.Get(f.ctx, coreagent.Key)
	handle, err := registry.Create(f.ctx, coreagent.CreateAgentOptions{
		SessionID: "timeline-program-root", Meta: &coreagent.CreateAgentMeta{Cwd: f.root},
		AgentOptions: &coreagent.AgentOptions{Provider: "fixture", Model: "timeline"},
		Setup: func(_ cordis.Context, created coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			_, err := scope.BindScopeParent(created, preset)
			return nil, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	agent := handle.Agent
	all, err := f.tools.GetAll(agent)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Name != "program" {
		names := []string{}
		for _, definition := range all {
			names = append(names, definition.Name)
		}
		t.Fatalf("tools = %v", names)
	}
	// A program call to the inherited Todo binding is denied as for a native root.
	raw := json.RawMessage(`{}`)
	denied, err := tooltestkit.ExecuteDefinitionFixture(f.ctx, todo, tools.ToolExecutionInput{
		Agent: agent, Name: "todo_write", Arguments: raw, CallID: "program-todo", Signal: context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !denied.IsError || denied.Error == nil || denied.Error.Info == nil || denied.Error.Info.Code != CodeToolUnavailable {
		t.Fatalf("denied = %#v", denied)
	}
}

func TestDelegationRunsWorkerIterationsWithoutRemindersOrTimedReports(t *testing.T) {
	clock := &manualClock{}
	restore := SetClock(clock)
	defer restore()
	f := setupTimeline(t, map[string]any{"reminderIterations": float64(2), "intervalMs": float64(60000), "rollupFactors": []any{5.0, 12.0, 24.0}})
	worker := delCreate(f, "timeline-long-worker", &coreagent.CreateAgentMeta{Origin: session.OriginSubagent, ParentSession: f.agent.Session().ID()}, true)
	script := remNewScript(f, 5)
	defer script.releaseAll()
	if err := worker.Followup(userTextMessage("Check the assigned restart case and report evidence.")); err != nil {
		t.Fatal(err)
	}
	script.waitReady(t)
	start := clock.Now()
	for minute := 1; minute <= 5; minute++ {
		clock.AdvanceTo(start + float64(minute)*60000)
	}
	stdtime.Sleep(20 * stdtime.Millisecond)
	for _, request := range remMain(f) {
		if strings.Contains(requestText(request), "Task progress checkpoint") {
			t.Fatal("a worker request carried the planning reminder")
		}
	}
	f.adapter.mu.Lock()
	checks := len(f.adapter.checks)
	f.adapter.mu.Unlock()
	if checks != 0 {
		t.Fatalf("checks = %d", checks)
	}
	view := f.storage().StateOf(worker.Session()).View
	if len(view.Reports) != 0 || len(view.Trees) != 0 {
		t.Fatalf("worker view = %#v", view)
	}
}

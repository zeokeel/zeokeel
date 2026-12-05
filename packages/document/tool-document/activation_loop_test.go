// Port of the two AgentLoop-driven cases of DSH
// packages/document/tool-document/tests/activation.spec.ts:
//
//   - `admits all tools on the step after the model loads office`
//   - `observes successful nested PTC results and admits the next step bindings`
//
// The rest of that spec (skill-set validation, header restore, reload) lives in
// index_test.go, driven through the same registries without the loop.

package tooldocument

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	toolskill "github.com/zeokeel/zeokeel/packages/skill/tool-skill"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// officeToolNames are the three tools this package registers.
var officeToolNames = []string{"document_convert", "document_recalculate", "document_render"}

// officeLoop is one real-loop composition with the skill registry, the skill
// tool and this package.
type officeLoop struct {
	t       *testing.T
	root    cordis.Context
	adapter *agentlooptestkit.MockAdapter
	harness *agentlooptestkit.Harness
	agent   coreagent.Agent
}

func newOfficeLoop(t *testing.T, skillNames []string, entries ...agentlooptestkit.ScriptEntry) *officeLoop {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, skill.Plugin{}, nil)
	registry, _ := cordis.Get(root, skill.Key)
	for _, name := range skillNames {
		if _, err := registry.Register(root, skill.SkillRegistration{
			Name: name, Source: skill.SkillSource("runtime"), Description: name, Content: name + " instructions",
		}); err != nil {
			t.Fatal(err)
		}
	}
	mustPlugin(t, root, &toolskill.Plugin{}, nil)
	mustPlugin(t, root, &Plugin{}, nil)
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create(session.SessionID("office-agent"), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, &session.SessionHeaderMeta{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return &officeLoop{t: t, root: root, adapter: adapter, harness: harness, agent: agent}
}

// turn is DSH's `turn(agent, text)`.
func (o *officeLoop) turn(text string) {
	o.t.Helper()
	if err := o.agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		o.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := o.agent.WhenIdle(ctx); err != nil {
		o.t.Fatalf("agent did not become idle: %v", err)
	}
}

// officeTools lists the office tool names one model request declares.
func officeTools(request *llm.GenerateOptions) []string {
	names := []string{}
	if request == nil {
		return names
	}
	for _, tool := range request.Tools {
		for _, name := range officeToolNames {
			if tool.Name == name {
				names = append(names, name)
			}
		}
	}
	return names
}

// TestAdmitsAllToolsOnTheStepAfterTheModelLoadsOffice is DSH's `admits all
// tools on the step after the model loads office`: the first request declares
// no office tool, the second declares all three.
func TestAdmitsAllToolsOnTheStepAfterTheModelLoadsOffice(t *testing.T) {
	loop := newOfficeLoop(t, []string{"office", "other"},
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("load", "skill", map[string]any{"name": "office"}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Done")),
	)
	loop.turn("Continue")
	requests := loop.adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	if got := officeTools(requests[0]); len(got) != 0 {
		t.Fatalf("the first request already declares %v", got)
	}
	if got := strings.Join(officeTools(requests[1]), ","); got != strings.Join(officeToolNames, ",") {
		names := []string{}
		for _, tool := range requests[1].Tools {
			names = append(names, tool.Name)
		}
		t.Fatalf("the second request declares %q (all tools: %v)", got, names)
	}
}

// skillPtcRuntime is DSH's `SkillRuntime`: the program calls the `tools.skill`
// binding and the runtime returns its value.
type skillPtcRuntime struct {
	ptcruntime.BasePtcRuntime
	name string
}

func (*skillPtcRuntime) Language() string  { return "typescript" }
func (*skillPtcRuntime) Isolation() string { return "fixture" }

func (r *skillPtcRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	if request.Cwd == "" {
		request.Cwd = "."
	}
	timeout := 120_000.0
	request.TimeoutMs = &timeout
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}

func (r *skillPtcRuntime) Run(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	for _, namespace := range spec.Bindings {
		if namespace.Global != "tools" {
			continue
		}
		load, ok := namespace.Functions["skill"]
		if !ok {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("missing skill binding")
		}
		value, err := load(context.Background(), map[string]any{"name": r.name})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if inspectable, ok := value.(*ptcruntime.PtcInspectableValue); ok {
			value = inspectable.Value
		}
		return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{}, Value: value, HasValue: true}, nil
	}
	return ptcruntime.PtcRunResult{}, fmt.Errorf("missing tools namespace")
}

// skillPtcRuntimePlugin provides skillPtcRuntime as `ctx.ptcRuntime`.
type skillPtcRuntimePlugin struct{ runtime *skillPtcRuntime }

func (*skillPtcRuntimePlugin) Name() string { return "SkillRuntime" }

func (p *skillPtcRuntimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := cordis.Provide(ctx, ptcruntime.Key, ptcruntime.PtcRuntime(p.runtime))
	return err
}

// TestObservesSuccessfulNestedPtcResultsAndAdmitsTheNextStepBindings is DSH's
// `observes successful nested PTC results and admits the next step bindings`.
func TestObservesSuccessfulNestedPtcResultsAndAdmitsTheNextStepBindings(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	runtime := &skillPtcRuntime{name: "office"}
	mustPlugin(t, root, &skillPtcRuntimePlugin{runtime: runtime}, nil)
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{
		WorkingDirectory: true, Tools: &agentlooptestkit.ToolsOptions{Mode: agentlooptestkit.ModePTC},
	}); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, skill.Plugin{}, nil)
	registry, _ := cordis.Get(root, skill.Key)
	for _, name := range []string{"office", "other"} {
		if _, err := registry.Register(root, skill.SkillRegistration{
			Name: name, Source: skill.SkillSource("runtime"), Description: name, Content: name + " instructions",
		}); err != nil {
			t.Fatal(err)
		}
	}
	mustPlugin(t, root, &toolskill.Plugin{}, nil)
	mustPlugin(t, root, &Plugin{}, nil)
	// Track the nested result's shape: a sub-dispatch has a parent call id.
	nested := []bool{}
	if _, err := tools.OnResult(root, func(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
		if exec.Name == "skill" {
			nested = append(nested, exec.Parent != nil && !result.IsError)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("parent-1", tools.RunCodeName,
			map[string]any{"code": `return tools.skill({name: "office"})`, "description": "Load Office"}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Done")),
	)
	llmRuntime, _ := cordis.Get(root, llm.Key)
	if _, err := llmRuntime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create(session.SessionID("office-ptc"), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, &session.SessionHeaderMeta{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Continue")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	if len(nested) != 1 || !nested[0] {
		t.Fatalf("nested results = %v", nested)
	}
	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	// Before the load the next step's history carries no office section.
	if containsOfficeTools(requests[0]) {
		t.Fatal("the first request already mentions an office tool")
	}
	if !containsOfficeTools(requests[1]) {
		t.Fatal("the admission did not reach the next step")
	}
	// The request header keeps the program entry only.
	header := agent.Session().RequestHeader()
	if header == nil || len(header.Tools) != 1 || header.Tools[0].Name != tools.RunCodeName {
		t.Fatalf("request header = %+v", header)
	}
}

// containsOfficeTools reports whether any message of the request mentions an
// office tool name.
func containsOfficeTools(request *llm.GenerateOptions) bool {
	for _, message := range request.Messages {
		for _, block := range message.Content {
			for _, name := range officeToolNames {
				if strings.Contains(block.Text, name) {
					return true
				}
			}
		}
	}
	return false
}

// TestRestoresAnOfficeDeclarationWhenAResumedAgentIsCreated is the real-loop
// form of request-header restoration: the row is mounted before any Agent
// exists, so only the `agent/created` listener can restore the declaration of
// a resumed Session. The loop, the jsonl persistence and the resume
// transaction are production ones.
func TestRestoresAnOfficeDeclarationWhenAResumedAgentIsCreated(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, sessionpersistencejsonl.Plugin{}, map[string]any{"root": t.TempDir(), "compression": "none"})
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, skill.Plugin{}, nil)
	skillRegistry, _ := cordis.Get(root, skill.Key)
	if _, err := skillRegistry.Register(root, skill.SkillRegistration{
		Name: "office", Source: skill.SkillSource("runtime"), Description: "office", Content: "office instructions",
	}); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, &toolskill.Plugin{}, nil)
	mustPlugin(t, root, &Plugin{}, nil)
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("load", "skill", map[string]any{"name": "office"}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Done")),
	)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	agents, _ := cordis.Get(root, coreagent.Key)
	created, err := agents.Create(root, coreagent.CreateAgentOptions{
		SessionID: session.SessionID("resumed-office"), AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := created.Agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Load office")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := created.Agent.WhenIdle(idle); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	header := created.Agent.Session().RequestHeader()
	if header == nil || len(header.Tools) == 0 {
		t.Fatalf("the turn logged no request header")
	}
	if err := created.Dispose(); err != nil {
		t.Fatal(err)
	}
	resumed, err := agents.Resume(root, coreagent.ResumeAgentOptions{
		ResumeSessionID: session.SessionID("resumed-office"), AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resumed.Dispose() })
	service, _ := cordis.Get(root, tools.Key)
	restoredScope, err := scope.CreateScope(root, resumed.Agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	definitions, err := service.GetAll(scope.ScopeOf(restoredScope.Ctx))
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, definition := range definitions {
		for _, name := range officeToolNames {
			if definition.Name == name {
				got = append(got, name)
			}
		}
	}
	slices.Sort(got)
	want := slices.Clone(officeToolNames)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("restored tools = %v, want %v", got, want)
	}
}

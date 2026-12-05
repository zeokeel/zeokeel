// Go-only PTC dispatch case: a render made by a nested program dispatch belongs
// to the dispatch event of the calling Agent's Session, and reaches the model as
// deferred context rather than as part of the program's result.
//
// DSH's equivalent (tests/tool-document.spec.ts, "records nested render images
// and applies execution policy to the nested call") runs the real PTC registry
// over a fake runtime. This case keeps the real PTC registry, the real
// agent-loop harness and the real Office provider: the program itself is the
// scripted runtime, which calls the registry's `document_render` binding.

package tooldocument

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	toolskill "github.com/zeokeel/zeokeel/packages/skill/tool-skill"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentspawninprocess "github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// renderPtcRuntime is the scripted program: it calls the `document_render`
// binding and returns no program value, so the images cannot be substituted
// into it (DSH's `return { output: [] }` program).
type renderPtcRuntime struct{ ptcruntime.BasePtcRuntime }

// Language implements ptcruntime.PtcRuntime.
func (*renderPtcRuntime) Language() string { return "typescript" }

// Isolation implements ptcruntime.PtcRuntime.
func (*renderPtcRuntime) Isolation() string { return "fixture" }

// Resolve implements ptcruntime.PtcRuntime.
func (*renderPtcRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	if request.Cwd == "" {
		request.Cwd = "."
	}
	timeout := 120_000.0
	request.TimeoutMs = &timeout
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}

// Run implements ptcruntime.PtcRuntime: the scripted programs name the binding
// they call, so the runtime dispatches on the program text — a `tools.skill`
// program loads the Office skill, and a `tools.document_render` program renders
// the deck and returns no value (so the images cannot be substituted into a
// program value).
func (*renderPtcRuntime) Run(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	bindings := map[string]ptcruntime.PtcBindingFunction{}
	for _, namespace := range spec.Bindings {
		if namespace.Global == "tools" {
			for name, function := range namespace.Functions {
				bindings[name] = function
			}
		}
	}
	toolsCall := func(name string, args map[string]any) (any, error) {
		function, ok := bindings[name]
		if !ok {
			return nil, fmt.Errorf("missing %s binding", name)
		}
		value, err := function(context.Background(), args)
		if err != nil {
			return nil, err
		}
		if inspectable, ok := value.(*ptcruntime.PtcInspectableValue); ok {
			return inspectable.Value, nil
		}
		return value, nil
	}
	switch {
	case strings.Contains(spec.Program, "tools."+ToolRender):
		if _, err := toolsCall(ToolRender, map[string]any{"input": "deck.pptx"}); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{}}, nil
	case strings.Contains(spec.Program, "tools.skill"):
		value, err := toolsCall("skill", map[string]any{"name": "office"})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{}, Value: value, HasValue: true}, nil
	}
	return ptcruntime.PtcRunResult{}, fmt.Errorf("unsupported program")
}

// renderPtcRuntimePlugin provides the scripted runtime as `ctx.ptcRuntime`.
type renderPtcRuntimePlugin struct{}

// Name implements cordis.Plugin.
func (*renderPtcRuntimePlugin) Name() string { return "office-render-ptc-runtime" }

// Activate implements cordis.Plugin.
func (*renderPtcRuntimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := cordis.Provide(ctx, ptcruntime.Key, ptcruntime.PtcRuntime(&renderPtcRuntime{}))
	return err
}

// dispatchEvents lists the decoded `tool/ptc-dispatch` payloads of one Session.
func dispatchEvents(t *testing.T, sess *session.Session) []toolregistryptc.PtcDispatchEventData {
	t.Helper()
	events := []toolregistryptc.PtcDispatchEventData{}
	for _, event := range sess.Events() {
		if event.Type != toolregistryptc.EventPtcDispatch {
			continue
		}
		encoded, err := json.Marshal(event.Data)
		if err != nil {
			t.Fatal(err)
		}
		var data toolregistryptc.PtcDispatchEventData
		if err := json.Unmarshal(encoded, &data); err != nil {
			t.Fatal(err)
		}
		events = append(events, data)
	}
	return events
}

// TestRecordsANestedRenderOnTheDispatchEvent covers the ownership of a nested
// render's images: they are logged on the `tool/ptc-dispatch` event of the
// calling Agent's Session and delivered to the model as a deferred context,
// while the program's own result carries no image.
func TestRecordsANestedRenderOnTheDispatchEvent(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mustPlugin(t, root, &renderPtcRuntimePlugin{}, nil)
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
	if _, err := registry.Register(root, skill.SkillRegistration{
		Name: "office", Source: skill.SkillSource("runtime"), Description: "office", Content: "office instructions",
	}); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, &toolskill.Plugin{}, nil)
	directory := workspace(t)
	writeWorkspaceFile(t, directory, "deck.pptx", []byte("PK\x03\x04office"))
	mountOfficeServices(t, root, directory)
	adapter := newScriptedLoopAdapter(
		agentlooptestkit.ToolCallResponse("load-office", tools.RunCodeName,
			map[string]any{"code": `return tools.skill({name: "office"})`, "description": "Load Office"}, ""),
		agentlooptestkit.ToolCallResponse("render-deck", tools.RunCodeName,
			map[string]any{"code": `await tools.document_render({input: "deck.pptx"})`, "description": "Render"}, ""),
		agentlooptestkit.TextResponse("Done"),
	)
	adapter.registerFor(t, root)
	// Capture the program's own result, as the pipeline projects it.
	var (
		results []tools.ToolExecutionResult
	)
	if _, err := tools.OnResult(root, func(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
		if exec.Name == tools.RunCodeName && exec.Parent == nil {
			results = append(results, result)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	created, err := harness.Create(session.SessionID("office-ptc-render"),
		&agent.AgentOptions{Provider: "mock", Model: "mock"}, &session.SessionHeaderMeta{Cwd: directory})
	if err != nil {
		t.Fatal(err)
	}
	if err := created.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Render the deck")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := created.WhenIdle(idle); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}

	// The nested render is logged on this Agent's Session with its images.
	renders := []toolregistryptc.PtcDispatchEventData{}
	for _, event := range dispatchEvents(t, created.Session()) {
		if event.Name == ToolRender {
			renders = append(renders, event)
		}
	}
	if len(renders) != 1 {
		t.Fatalf("render dispatches = %+v", renders)
	}
	recorded := renders[0]
	if recorded.IsError {
		t.Fatalf("dispatch = %+v", recorded)
	}
	recordedImages := attachmentRefs(recorded.Content)
	if len(recordedImages) != 2 {
		t.Fatalf("recorded images = %v (%+v)", recordedImages, recorded.Content)
	}
	for _, ref := range recordedImages {
		if !strings.HasPrefix(ref, "sha256:") {
			t.Fatalf("recorded image = %q", ref)
		}
	}

	// The program's result carries no image; the images arrive as deferred
	// context from the dispatch.
	if len(results) != 2 {
		t.Fatalf("run_code results = %d", len(results))
	}
	program := results[1]
	if program.IsError {
		t.Fatalf("run_code failed: %+v", program.Error)
	}
	if len(imageBlocks(program.Content)) != 0 {
		t.Fatalf("the program result carried an image: %+v", program.Content)
	}
	if len(program.AdditionalContexts) != 1 {
		t.Fatalf("deferred contexts = %+v", program.AdditionalContexts)
	}
	deferred := program.AdditionalContexts[0]
	if deferred.Source.Kind != toolregistryptc.SourcePtcMode {
		t.Fatalf("deferred source = %q, want %q", deferred.Source.Kind, toolregistryptc.SourcePtcMode)
	}
	if got := attachmentRefs(deferred.Content); !slices.Equal(got, recordedImages) {
		t.Fatalf("deferred images = %v, want %v", got, recordedImages)
	}
	// The step after the program sees the deferred image, and the nested call
	// added no root tool definition.
	requests := adapter.requestsSeen()
	if len(requests) != 3 {
		t.Fatalf("model requests = %d", len(requests))
	}
	for _, ref := range recordedImages {
		found := false
		for _, message := range requests[2].Messages {
			if isAttachmentRef(message.Content, ref) {
				found = true
			}
		}
		if !found {
			t.Fatalf("the deferred image %q never reached the next step", ref)
		}
	}
	for _, tool := range requests[2].Tools {
		if slices.Contains(documentToolNames, tool.Name) {
			t.Fatalf("a nested render declared a root tool: %q", tool.Name)
		}
	}
}

// TestKeepsASubagentProgramImagesOnTheSubagentSession covers the Agent an image
// belongs to when a program runs inside a subagent: the nested render is logged
// on the child's Session and deferred into the child's own next step, while the
// delegating Session sees none of it. The composition is the real PTC registry,
// the real subagent runtime and its in-process spawn provider.
func TestKeepsASubagentProgramImagesOnTheSubagentSession(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mustPlugin(t, root, &renderPtcRuntimePlugin{}, nil)
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{
		WorkingDirectory: true, Tools: &agentlooptestkit.ToolsOptions{Mode: agentlooptestkit.ModePTC},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, &subagent.Plugin{}, map[string]any{"maxDepth": 2, "maxActiveSubagents": 2})
	mustPlugin(t, root, &subagentspawninprocess.Plugin{}, nil)
	mustPlugin(t, root, skill.Plugin{}, nil)
	registry, _ := cordis.Get(root, skill.Key)
	if _, err := registry.Register(root, skill.SkillRegistration{
		Name: "office", Source: skill.SkillSource("runtime"), Description: "office", Content: "office instructions",
	}); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, &toolskill.Plugin{}, nil)
	directory := workspace(t)
	writeWorkspaceFile(t, directory, "deck.pptx", []byte("PK\x03\x04office"))
	mountOfficeServices(t, root, directory)
	adapter := newScriptedLoopAdapter(
		agentlooptestkit.ToolCallResponse("load-office", tools.RunCodeName,
			map[string]any{"code": `return tools.skill({name: "office"})`, "description": "Load Office"}, ""),
		agentlooptestkit.ToolCallResponse("render-deck", tools.RunCodeName,
			map[string]any{"code": `await tools.document_render({input: "deck.pptx"})`, "description": "Render"}, ""),
		agentlooptestkit.TextResponse("Rendered the deck"),
	)
	adapter.registerFor(t, root)
	agents, _ := root.Get(agent.Key)
	subagents, _ := root.Get(subagent.Key)
	parent, err := agents.Create(root, agent.CreateAgentOptions{
		SessionID:    "office-ptc-parent",
		Meta:         &agent.CreateAgentMeta{Cwd: directory},
		AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Dispose() })
	started, err := subagents.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "render", Prompt: []llm.ContentBlock{llm.TextBlock("render the deck")},
		Parent: parent.Agent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = started.Dispose() })
	child, live := agents.Get(started.ChildID)
	if !live {
		t.Fatal("the child Agent is not live")
	}
	idle, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := child.WhenIdle(idle); err != nil {
		t.Fatalf("the child did not become idle: %v", err)
	}
	renders := []toolregistryptc.PtcDispatchEventData{}
	for _, event := range dispatchEvents(t, child.Session()) {
		if event.Name == ToolRender {
			renders = append(renders, event)
		}
	}
	if len(renders) != 1 {
		t.Fatalf("child render dispatches = %+v", renders)
	}
	childImages := attachmentRefs(renders[0].Content)
	if len(childImages) != 2 {
		t.Fatalf("child images = %v", childImages)
	}
	// The delegating Session records no dispatch and no image of the child's
	// program.
	if dispatch := dispatchEvents(t, parent.Agent.Session()); len(dispatch) != 0 {
		t.Fatalf("the parent recorded the child's dispatches: %+v", dispatch)
	}
	for _, event := range parent.Agent.Session().Events() {
		encoded, err := json.Marshal(event.Data)
		if err != nil {
			t.Fatal(err)
		}
		for _, ref := range childImages {
			if strings.Contains(string(encoded), ref) {
				t.Fatalf("the parent's %s event references %q", event.Type, ref)
			}
		}
	}
	// The child's own next step carries the deferred images.
	requests := adapter.requestsSeen()
	if len(requests) != 3 {
		t.Fatalf("model requests = %d", len(requests))
	}
	for _, ref := range childImages {
		found := false
		for _, message := range requests[2].Messages {
			if isAttachmentRef(message.Content, ref) {
				found = true
			}
		}
		if !found {
			t.Fatalf("the child's deferred image %q never reached its next step", ref)
		}
	}
}

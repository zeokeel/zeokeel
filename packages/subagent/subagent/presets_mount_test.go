// Port of DSH packages/subagent/subagent/tests/activation-presets.spec.ts and
// tests/continuation-presets.spec.ts.
//
// Both specs are cross-package: they mount the real agent-preset-registry with
// a real Loader and a fixture plugin row, then assert the *model-visible*
// result of composition inheritance — the tool schemas in the child's own
// request — rather than the join that produces it. The Go cross-package fixture
// is the same: the registry row plus a Loader whose `contribute` builtin
// registers one tool and one prompt section per preset, mounted in the same
// composition as the subagent row, the real agent loop, and real JSONL
// persistence.

package subagent_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentforkinprocess "github.com/zeokeel/zeokeel/packages/subagent/subagent-fork-in-process"
	subagentspawninprocess "github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// presetTool is DSH's tests/fixtures/activation-presets/plugins/preset-tool.js:
// one tool plus one prompt section named after the configured tool.
type presetTool struct{}

// Name implements cordis.Plugin.
func (presetTool) Name() string { return "preset-tool" }

// Inject implements cordis.Plugin.
func (presetTool) Inject() []string { return []string{tools.ServiceName, systemprompt.ServiceName} }

// Activate implements cordis.Plugin.
func (presetTool) Activate(ctx cordis.Context, config cordis.Value) error {
	name, _ := config.(map[string]any)["tool"].(string)
	definition, err := tools.DefineTool(tools.DefineToolOptions[struct{}, string]{
		Name:        name,
		Description: "fixture tool " + name,
		Output: tools.DefineToolOutput[struct{}, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(struct{}, string) []llm.ContentBlock { return nil },
		},
		Execute: func(struct{}, *tools.ToolExecution) (string, error) { return name, nil },
	})
	if err != nil {
		return err
	}
	service, ok := ctx.Get(tools.Key)
	if !ok || service == nil {
		return errPresetNoTools
	}
	if _, err := service.Register(ctx, definition); err != nil {
		return err
	}
	prompt, ok := ctx.Get(systemprompt.Key)
	if !ok || prompt == nil {
		return errPresetNoTools
	}
	_, err = prompt.Section(ctx, systemprompt.PromptSection{
		Name: "preset:" + name, Order: 10, Text: "section for " + name,
	})
	return err
}

// errPresetNoTools reports a fixture composition without the tools service.
var errPresetNoTools = &presetFixtureError{}

// presetFixtureError is the fixture's activation failure.
type presetFixtureError struct{}

// Error implements error.
func (*presetFixtureError) Error() string { return "preset-tool: services are missing" }

// presetHost is the cross-package composition plus the registry handle.
type presetHost struct {
	*host
	presets    *agentpresetregistry.AgentPresetRegistry
	presetRow  *cordis.Fiber
	spawnRow   *cordis.Fiber
	forkRow    *cordis.Fiber
	unregister map[string]func() error
}

// composePresets mounts the preset fixture composition.
func composePresets(t *testing.T) *presetHost {
	t.Helper()
	return composePresetsWith(t, nil)
}

// composePresetsWith mounts the preset fixture composition with one
// system-prompt configuration (DSH's `mountAgentLoopTestDependencies(ctx,
// { systemPrompt })`, used by the historical-child restoration case).
func composePresetsWith(t *testing.T, promptConfig cordis.Value) *presetHost {
	t.Helper()
	workdir := t.TempDir()
	home := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, _, err := loader.Start(ctx, loader.Options{
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"contribute": func() cordis.Plugin { return presetTool{} },
		},
	}); err != nil {
		t.Fatalf("loader: %v", err)
	}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{sessionpersistencejsonl.Plugin{}, map[string]any{"root": home + "/sessions", "compression": "none"}},
		{&agent.Plugin{}, nil},
		{llm.Plugin{}, nil},
		{&systemprompt.Plugin{}, promptConfig},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workdir}},
		{provideSessionQuery{}, nil},
		{&agentloop.Plugin{}, map[string]any{"agents": []any{}}},
	} {
		mount(t, ctx, step.plugin, step.config)
	}
	presetRow := mountFiber(t, ctx, &agentpresetregistry.Plugin{}, map[string]any{"default": "coding"})
	presets, ok := cordis.Get(ctx, agentpresetregistry.Key)
	if !ok || presets == nil {
		t.Fatal("the preset registry must be live")
	}
	subagentRow := mountFiber(t, ctx, &subagent.Plugin{}, map[string]any{"maxDepth": 4, "maxActiveSubagents": 4})
	spawnRow := mountFiber(t, ctx, &subagentspawninprocess.Plugin{}, map[string]any{"providerName": "separate"})
	forkRow := mountFiber(t, ctx, &subagentforkinprocess.Plugin{}, map[string]any{"providerName": "fork"})
	h := &presetHost{
		host: &host{root: ctx, home: home, adapter: &scriptedAdapter{},
			subagentRow: subagentRow, loopRow: nil, persistenceRow: nil},
		presets:    presets,
		presetRow:  presetRow,
		spawnRow:   spawnRow,
		forkRow:    forkRow,
		unregister: map[string]func() error{},
	}
	h.sessions = mustGet(t, ctx, session.Key)
	h.agents = mustGet(t, ctx, agent.Key)
	h.llm = mustGet(t, ctx, llm.Key)
	h.tools = mustGet(t, ctx, tools.Key)
	h.projections = mustGet(t, ctx, sp.Key)
	h.runtime = mustGet(t, ctx, subagent.Key)
	if _, err := h.llm.RegisterAdapter(ctx, []string{"test"}, h.adapter); err != nil {
		t.Fatal(err)
	}
	for _, preset := range []struct{ id, tool string }{
		{"coding", "preset_only"},
		{"reviewing", "reviewing_only"},
	} {
		unregister, err := presets.Register(ctx, agentpresetregistry.PresetDefinition{
			ID: preset.id,
			Plugins: []any{map[string]any{
				"name":   "cordis:contribute",
				"config": map[string]any{"tool": preset.tool},
			}},
		})
		if err != nil {
			t.Fatalf("register %s: %v", preset.id, err)
		}
		h.unregister[preset.id] = unregister
	}
	return h
}

// createPresetParent creates one root agent that joined a preset at creation.
func (h *presetHost) createPresetParent(t *testing.T, id session.SessionID, preset string) agent.Agent {
	t.Helper()
	handle, err := h.agents.Create(h.root, agent.CreateAgentOptions{
		SessionID:    id,
		Meta:         &agent.CreateAgentMeta{Cwd: t.TempDir(), AgentPreset: preset},
		AgentOptions: &agent.AgentOptions{Provider: "test", Model: "m1"},
		Setup: func(agentCtx cordis.Context, _ agent.Agent) (agent.AgentSetupCommit, error) {
			_, err := h.presets.Mount(agentCtx, preset)
			return nil, err
		},
	})
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	return handle.Agent
}

// presetRequestTools lists the tool names of one recorded model request.
func (h *presetHost) requestTools(index int) []string {
	requests := h.adapter.snapshot()
	if index >= len(requests) {
		return nil
	}
	names := []string{}
	for _, tool := range requests[index].Tools {
		names = append(names, tool.Name)
	}
	return names
}

// TestPresetChildReachesTheModelWithItsParentsTools proves composition
// inheritance is model-visible: a child that joins no preset explicitly runs
// with the tools of the parent's live preset.
func TestPresetChildReachesTheModelWithItsParentsTools(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-parent", "coding")
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "child task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("result: %v", err)
	}
	if got := h.requestTools(h.adapter.Calls() - 1); len(got) != 1 || got[0] != "preset_only" {
		t.Fatalf("child request tools = %v, want the parent's preset tools", got)
	}
}

// TestPresetChildCarriesItsParentsPromptSections proves the child's system
// prompt carries the sections of the preset it joined.
func TestPresetChildCarriesItsParentsPromptSections(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-sections", "coding")
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "child task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("result: %v", err)
	}
	_, events := h.openStored(t, started.ChildID)
	if system := childSystemText(events); !strings.Contains(system, "section for preset_only") {
		t.Fatalf("child system prompt = %q", system)
	}
}

// TestPresetChildHeaderRecordsItsComposition proves the child's durable header
// names the composition it ran under, so its own history reads back under the
// same tools.
func TestPresetChildHeaderRecordsItsComposition(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-header", "coding")
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "child task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("result: %v", err)
	}
	header, _ := h.openStored(t, started.ChildID)
	if header.AgentPreset != "coding" {
		t.Fatalf("child header preset = %q, want coding", header.AgentPreset)
	}
}

// TestPresetChildFollowsAParentThatSwitchedWhileBlank proves the child joins
// the parent's *live* composition rather than its creation header.
func TestPresetChildFollowsAParentThatSwitchedWhileBlank(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-switched", "coding")
	if _, err := h.presets.Recompose(parent.Ctx(), "reviewing"); err != nil {
		t.Fatalf("recompose: %v", err)
	}
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "child task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("result: %v", err)
	}
	if got := h.requestTools(h.adapter.Calls() - 1); len(got) != 1 || got[0] != "reviewing_only" {
		t.Fatalf("child request tools = %v, want the switched preset's tools", got)
	}
	header, _ := h.openStored(t, started.ChildID)
	if header.AgentPreset != "reviewing" {
		t.Fatalf("child header preset = %q, want reviewing", header.AgentPreset)
	}
}

// TestPresetChildAddsRuntimeResultToolsToAnIndependentPreset proves an
// independent preset selection composes with the runtime's structured-output
// tool instead of replacing it.
func TestPresetChildAddsRuntimeResultToolsToAnIndependentPreset(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-structured", "coding")
	schema := objectSchema(t, `{"type":"object","properties":{"answer":{"type":"number"}},"required":["answer"],"additionalProperties":false}`)
	h.adapter.steps = [][]llm.StreamChunk{
		toolCallChunks("call-1", subagent.STRUCTURED_OUTPUT_TOOL, `{"answer":42}`),
	}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "child task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		AgentPreset: "reviewing", OutputSchema: schema,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	result, err := started.Result.Wait(waitContext(t, 30*time.Second))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if !result.HasStructured {
		t.Fatalf("structured result missing: %+v", result)
	}
	if captured, ok := result.Structured.(map[string]any); !ok || captured["answer"] != float64(42) {
		t.Fatalf("structured = %#v", result.Structured)
	}
	names := h.requestTools(0)
	if len(names) != 2 || names[0] != "reviewing_only" || names[1] != subagent.STRUCTURED_OUTPUT_TOOL {
		t.Fatalf("child request tools = %v", names)
	}
}

// TestPresetExplicitSelectionUsesTheCurrentGeneration proves an explicit
// same-id selection takes the *current* generation while an omission keeps
// sharing the parent's live one.
func TestPresetExplicitSelectionUsesTheCurrentGeneration(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-generation", "coding")
	if err := h.unregister["coding"](); err != nil {
		t.Fatalf("unregister coding: %v", err)
	}
	if _, err := h.presets.Register(h.root, agentpresetregistry.PresetDefinition{
		ID: "coding",
		Plugins: []any{map[string]any{
			"name":   "cordis:contribute",
			"config": map[string]any{"tool": "new_preset_only"},
		}},
	}); err != nil {
		t.Fatalf("re-register coding: %v", err)
	}
	h.adapter.steps = [][]llm.StreamChunk{textChunks("selected"), textChunks("inherited")}
	selected, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "selected", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		AgentPreset: "coding",
	})
	if err != nil {
		t.Fatalf("selected start: %v", err)
	}
	if _, err := selected.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("selected result: %v", err)
	}
	inherited, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "inherited", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("inherited start: %v", err)
	}
	if _, err := inherited.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("inherited result: %v", err)
	}
	first := h.requestTools(0)
	second := h.requestTools(1)
	if len(first) != 1 || first[0] != "new_preset_only" {
		t.Fatalf("explicit selection tools = %v, want the current generation", first)
	}
	if len(second) != 1 || second[0] != "preset_only" {
		t.Fatalf("inherited tools = %v, want the parent's live generation", second)
	}
}

// TestPresetForkRejectsAnIndependentSelectionBeforeStarting proves the fork
// provider refuses a preset selection it cannot support before creating
// anything.
func TestPresetForkRejectsAnIndependentSelectionBeforeStarting(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-fork-reject", "coding")
	beforeSessions := len(h.sessions.List())
	beforeEvents := len(parent.Session().SnapshotEvents(0, parent.Session().Seq()))
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "fork", Label: "fork task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		AgentPreset: "coding",
	})
	if started != nil || !isErrorCode(err, subagent.CodeUnsupportedCapability) {
		t.Fatalf("fork with an independent preset = %v", err)
	}
	if !strings.Contains(err.Error(), "does not support independent agent preset selection") {
		t.Fatalf("error = %v", err)
	}
	if len(h.sessions.List()) != beforeSessions {
		t.Fatal("a refused preset selection created a session")
	}
	if len(parent.Session().SnapshotEvents(0, parent.Session().Seq())) != beforeEvents {
		t.Fatal("a refused preset selection appended to the parent")
	}
	if h.adapter.Calls() != 0 {
		t.Fatal("a refused preset selection called the model")
	}
}

// TestPresetUnknownIndependentSelectionIsTheRegistryError proves an unknown
// preset id surfaces the registry's own RemoteError unchanged.
func TestPresetUnknownIndependentSelectionIsTheRegistryError(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-unknown", "coding")
	_, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		AgentPreset: "absent",
	})
	if err == nil {
		t.Fatal("an unknown preset must be refused")
	}
	remote := protocol.RemoteErrorOf(err)
	if remote == nil || remote.Code != "agent-preset/not-found" || remote.Name() != "RemoteError" {
		t.Fatalf("error = %#v (%v)", remote, err)
	}
	if !strings.Contains(err.Error(), "Unknown agent preset: absent") {
		t.Fatalf("error = %v", err)
	}
	if h.adapter.Calls() != 0 {
		t.Fatal("an unknown preset still called the model")
	}
}

// TestPresetIndependentSelectionRequiresTheService proves an independent
// selection is refused, and rolled back, once the preset service unloads.
func TestPresetIndependentSelectionRequiresTheService(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-unloaded", "coding")
	if err := h.presetRow.Dispose(); err != nil {
		t.Fatalf("dispose the preset row: %v", err)
	}
	if _, ok := cordis.Get(h.root, agentpresetregistry.Key); ok {
		t.Fatal("the preset service survived its row")
	}
	_, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "task", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		AgentPreset: "reviewing",
	})
	if !isErrorCode(err, subagent.CodePresetUnavailable) {
		t.Fatalf("selection without the service = %v", err)
	}
	if !strings.Contains(err.Error(), "requires the agent-presets service") {
		t.Fatalf("error = %v", err)
	}
	if h.adapter.Calls() != 0 {
		t.Fatal("the rolled-back selection still called the model")
	}
}

// TestPresetContinuableSelectionIsRecordedBeforeItsDescriptor proves an
// independent selection is recorded before the descriptor and the child is
// served only the selected preset's tools while its parent keeps its own.
func TestPresetContinuableSelectionIsRecordedBeforeItsDescriptor(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-recorded", "coding")
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "preset work", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		AgentPreset: "reviewing",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("result: %v", err)
	}
	header, events := h.openStored(t, started.ChildID)
	if header.AgentPreset != "reviewing" {
		t.Fatalf("child header preset = %q", header.AgentPreset)
	}
	// The child is not fork-seeded, so its whole log is its own.
	own := events
	selected := indexOfType(own, agentpresetregistry.SelectedEventType)
	descriptor := indexOfType(own, subagent.EventDescriptor)
	turnStart := indexOfType(own, session.EventTurnStart)
	if selected < 0 || descriptor < 0 || !(selected < descriptor && descriptor < turnStart) {
		t.Fatalf("event order selected=%d descriptor=%d turn/start=%d (%v)", selected, descriptor, turnStart, eventTypesOf(own))
	}
	if got := h.requestTools(0); len(got) != 1 || got[0] != "reviewing_only" {
		t.Fatalf("child request tools = %v", got)
	}
}

// TestPresetColdResumeKeepsTheRecordedSelection proves a settled child resumes
// on its own recorded preset even after its parent switches and the provider
// row unloads and remounts.
func TestPresetColdResumeKeepsTheRecordedSelection(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-cold", "coding")
	parkAgent(t, h.host, parent)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done"), textChunks("continued")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "preset work", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		AgentPreset: "coding",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("result: %v", err)
	}
	_, before := h.openStored(t, started.ChildID)
	if _, err := h.presets.Recompose(parent.Ctx(), "reviewing"); err != nil {
		t.Fatalf("recompose: %v", err)
	}
	if err := h.spawnRow.Dispose(); err != nil {
		t.Fatalf("dispose the provider row: %v", err)
	}
	if _, ok := h.runtime.GetProvider("separate"); ok {
		t.Fatal("the provider survived its row")
	}
	// The row is replaced by a fresh mount: a cold resume reads the child's
	// own recorded composition, not the provider's row identity.
	h.spawnRow = mountFiber(t, h.root, &subagentspawninprocess.Plugin{}, map[string]any{"providerName": "separate"})
	if _, err := subagent.DeliverPromptForTest(h.runtime, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("continue")}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background()); err != nil {
		t.Fatalf("cold continue: %v", err)
	}
	if !waitFor(t, 30*time.Second, func() bool {
		_, live := h.agents.Get(started.ChildID)
		return !live
	}) {
		t.Fatal("the resumed child never settled")
	}
	_, after := h.openStored(t, started.ChildID)
	if selected := countType(after, agentpresetregistry.SelectedEventType); selected != 1 {
		t.Fatalf("recorded selections = %d, want exactly one", selected)
	}
	if descriptors := countType(after, subagent.EventDescriptor); descriptors != 1 {
		t.Fatalf("descriptors = %d, want the creation descriptor only", descriptors)
	}
	_ = before
	requests := h.adapter.snapshot()
	if len(requests) != 2 {
		t.Fatalf("model calls = %d", len(requests))
	}
	for index, request := range requests {
		names := []string{}
		for _, tool := range request.Tools {
			names = append(names, tool.Name)
		}
		if len(names) != 1 || names[0] != "preset_only" {
			t.Fatalf("request %d tools = %v, want the recorded preset", index, names)
		}
	}
}

// TestPresetRestoresANestedTargetWithItsOwnPreset proves a cold nested target
// resumes with the composition it recorded while its creator stays offline.
func TestPresetRestoresANestedTargetWithItsOwnPreset(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-nested", "coding")
	parkAgent(t, h.host, parent)
	h.adapter.steps = [][]llm.StreamChunk{
		textChunks("creator"), textChunks("leaf"), textChunks("continued"),
	}
	creatorGate := make(chan struct{})
	var creatorOnce sync.Once
	releaseCreator := func() { creatorOnce.Do(func() { close(creatorGate) }) }
	t.Cleanup(releaseCreator)
	h.adapter.setCallGates(creatorGate)
	creator, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "creator", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
		AgentPreset: "reviewing",
	})
	if err != nil {
		t.Fatalf("creator start: %v", err)
	}
	if !waitFor(t, 20*time.Second, func() bool { return h.adapter.Calls() == 1 }) {
		t.Fatal("the creator never called the model")
	}
	creatorAgent := childAgentOf(t, h.host, creator.ChildID)
	leaf, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "leaf", Prompt: []llm.ContentBlock{llm.TextBlock("more")},
		Parent: creatorAgent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatalf("leaf start: %v", err)
	}
	if _, err := leaf.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("leaf result: %v", err)
	}
	// The creator leaves the registry; the leaf stays owned by the tree root.
	disposed := make(chan error, 1)
	go func() { disposed <- creator.Dispose() }()
	releaseCreator()
	if err := <-disposed; err != nil {
		t.Fatalf("dispose the creator: %v", err)
	}
	if _, live := h.agents.Get(creator.ChildID); live {
		t.Fatal("the creator stayed resident")
	}
	var restored []session.SessionID
	var restoredMu sync.Mutex
	if _, err := scope.On(h.root, agent.EventCreated, func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if payload, ok := args[0].(agent.CreatedPayload); ok && payload.Agent != nil {
				restoredMu.Lock()
				restored = append(restored, payload.Agent.ID())
				restoredMu.Unlock()
			}
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.SendMessage(parent, leaf.ChildID,
		[]llm.ContentBlock{llm.TextBlock("continue")},
		subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
		t.Fatalf("resume the nested leaf: %v", err)
	}
	if !waitFor(t, 30*time.Second, func() bool {
		_, live := h.agents.Get(leaf.ChildID)
		return !live
	}) {
		t.Fatal("the resumed leaf never settled")
	}
	restoredMu.Lock()
	collected := append([]session.SessionID(nil), restored...)
	restoredMu.Unlock()
	if len(collected) == 0 || collected[0] != leaf.ChildID {
		t.Fatalf("restored agents = %v, want the leaf", collected)
	}
	if _, live := h.agents.Get(creator.ChildID); live {
		t.Fatal("resuming the leaf restored its offline creator")
	}
	for index, request := range h.adapter.snapshot() {
		names := []string{}
		for _, tool := range request.Tools {
			names = append(names, tool.Name)
		}
		if index == 0 {
			continue // the creator's own first request
		}
		if len(names) != 1 || names[0] != "reviewing_only" {
			t.Fatalf("request %d tools = %v, want the leaf's recorded preset", index, names)
		}
	}
}

// TestPresetRetiredSelectionIsNotResumable proves a cold resume refuses a
// preset that has been retired since the child recorded it.
func TestPresetRetiredSelectionIsNotResumable(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-retired", "coding")
	parkAgent(t, h.host, parent)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "preset work", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		AgentPreset: "reviewing",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("result: %v", err)
	}
	if err := h.unregister["reviewing"](); err != nil {
		t.Fatalf("retire reviewing: %v", err)
	}
	_, err = subagent.DeliverPromptForTest(h.runtime, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("continue")}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background())
	if err == nil {
		t.Fatal("a retired preset must refuse the resume")
	}
	if h.adapter.Calls() != 1 {
		t.Fatalf("model calls = %d, want only the original turn", h.adapter.Calls())
	}
}

// TestPresetRestorationWithoutAProjectionIsNotResumable proves a recorded
// selection that can no longer be projected refuses the resume instead of
// falling back to the deployment default.
func TestPresetRestorationWithoutAProjectionIsNotResumable(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-projection", "coding")
	parkAgent(t, h.host, parent)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "preset work", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		AgentPreset: "reviewing",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("result: %v", err)
	}
	if err := h.presetRow.Dispose(); err != nil {
		t.Fatalf("dispose the preset row: %v", err)
	}
	if _, err := subagent.DeliverPromptForTest(h.runtime, started.ChildID,
		[]llm.ContentBlock{llm.TextBlock("continue")}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background()); err == nil {
		t.Fatal("a missing preset projection must refuse the resume")
	}
	if _, live := h.agents.Get(started.ChildID); live {
		t.Fatal("a refused resume left the child resident")
	}
}

// indexOfType reports the index of the first event of one type (-1 when
// absent).
func indexOfType(events []session.SessionEvent, want string) int {
	for index, event := range events {
		if event.Type == want {
			return index
		}
	}
	return -1
}

// countType counts the events of one type.
func countType(events []session.SessionEvent, want string) int {
	count := 0
	for _, event := range events {
		if event.Type == want {
			count++
		}
	}
	return count
}

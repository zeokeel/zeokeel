// Port of DSH packages/subagent/subagent/tests/schedule-tools.spec.ts:
//
//	"sees the four tools and is refused with subagent_session without storing a
//	task"
//
// A preset-mounted Schedule tool surface reaches a delegated child, and every
// call the child makes is refused before the Host Schedule service stores a
// task. The composition here is the real one: the preset registry's loader row
// mounts the real `tool-schedule` package, the real Schedule service backs it,
// and the child runs a real turn whose tool call the pipeline executes.

package subagent_test

import (
	"context"
	"strings"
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
	"github.com/zeokeel/zeokeel/packages/schedule/schedule"
	toolschedule "github.com/zeokeel/zeokeel/packages/schedule/tool-schedule"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentspawninprocess "github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// composeScheduleHost mounts the real Schedule service plus a preset that
// mounts the real tool surface, then the subagent seam and its spawn provider.
func composeScheduleHost(t *testing.T) (*presetHost, *schedule.ScheduleService) {
	t.Helper()
	workdir := t.TempDir()
	home := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, _, err := loader.Start(ctx, loader.Options{
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"contribute": func() cordis.Plugin { return presetTool{} },
			// DSH: `ctx.loader.builtins['tool-schedule'] = ToolSchedule`.
			"tool-schedule": func() cordis.Plugin { return &toolschedule.Plugin{} },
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
		{&systemprompt.Plugin{}, nil},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workdir}},
		{provideSessionQuery{}, nil},
		{storage.Plugin{}, nil},
	} {
		mount(t, ctx, step.plugin, step.config)
	}
	hub, ok := cordis.Get(ctx, storage.Key)
	if !ok || hub == nil {
		t.Fatal("the storage hub is unavailable")
	}
	if _, err := hub.Backend.Register("fixture", storagejson.NewJSONStorageBackend(t.TempDir())); err != nil {
		t.Fatal(err)
	}
	facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "fixture"})
	if _, err := hub.Mount(storagedomain.FormName, facility); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Provide(storagedomain.Key, facility); err != nil {
		t.Fatal(err)
	}
	if err := schedule.ActivateWith(ctx, schedule.ActivateOptions{}); err != nil {
		t.Fatalf("schedule: %v", err)
	}
	mount(t, ctx, &agentloop.Plugin{}, map[string]any{"agents": []any{}})
	presetRow := mountFiber(t, ctx, &agentpresetregistry.Plugin{}, map[string]any{"default": "coding"})
	subagentRow := mountFiber(t, ctx, &subagent.Plugin{}, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	spawnRow := mountFiber(t, ctx, &subagentspawninprocess.Plugin{}, map[string]any{"providerName": "spawn"})
	presets, ok := cordis.Get(ctx, agentpresetregistry.Key)
	if !ok || presets == nil {
		t.Fatal("the preset registry must be live")
	}
	if _, err := presets.Register(ctx, agentpresetregistry.PresetDefinition{
		ID:      "coding",
		Plugins: []any{map[string]any{"name": "cordis:tool-schedule"}},
	}); err != nil {
		t.Fatalf("register the schedule preset: %v", err)
	}
	h := &presetHost{
		host: &host{root: ctx, home: home, adapter: &scriptedAdapter{},
			subagentRow: subagentRow, persistenceRow: nil},
		presets:    presets,
		presetRow:  presetRow,
		spawnRow:   spawnRow,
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
	return h, mustGet(t, ctx, schedule.Key)
}

// TestSchedulePresetToolsReachAChildAndRefuseIt ports the spec case: the child
// sees the four Schedule tools, its call is refused with `subagent_session`,
// no task is stored, and no Session was dispatched.
func TestSchedulePresetToolsReachAChildAndRefuseIt(t *testing.T) {
	h, service := composeScheduleHost(t)
	parent := h.createPresetParent(t, "schedule-preset-parent", "coding")
	h.adapter.steps = [][]llm.StreamChunk{
		toolCallChunks("schedule-call", "schedule_create",
			`{"title":"Check","prompt":"Check","rrule":"DTSTART:20260916T010000Z\nRRULE:FREQ=DAILY","target":"this_session"}`),
		textChunks("child done"),
	}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "child task", Prompt: []llm.ContentBlock{llm.TextBlock("child task")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	child, ok := h.agents.Get(started.ChildID)
	if !ok {
		t.Fatal("the child run published no agent")
	}
	if header := child.Session().Header(); header.Origin != session.OriginSubagent {
		t.Fatalf("child header origin = %q", header.Origin)
	}
	definitions, err := h.tools.GetAll(scope.ScopeOf(child.Ctx()))
	if err != nil {
		t.Fatalf("getAll: %v", err)
	}
	names := map[string]bool{}
	for _, definition := range definitions {
		names[definition.Name] = true
	}
	for _, want := range []string{"schedule_create", "schedule_edit", "schedule_list", "schedule_view"} {
		if !names[want] {
			t.Fatalf("the child does not see %s: %v", want, names)
		}
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("result: %v", err)
	}
	refusals := toolResultTexts(t, h, started.ChildID)
	found := false
	for _, text := range refusals {
		if strings.Contains(text, `"code":"subagent_session"`) &&
			strings.Contains(text, "A delegated subagent cannot use scheduled tasks.") {
			found = true
		}
	}
	if !found {
		t.Fatalf("tool results = %v", refusals)
	}
	page, err := service.List(schedule.ScheduleListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("a refused child stored %d tasks", page.Total)
	}
}

// toolResultTexts reads the text of every `tool/result` the child logged.
func toolResultTexts(t *testing.T, h *presetHost, id session.SessionID) []string {
	t.Helper()
	_, events := h.openStored(t, id)
	texts := []string{}
	for _, event := range events {
		if event.Type != session.EventToolResult {
			continue
		}
		if data, err := session.DecodeData[session.ToolResultData](event); err == nil {
			for _, block := range data.Message.Content {
				if block.Type == llm.BlockText {
					texts = append(texts, block.Text)
				}
			}
		}
	}
	return texts
}

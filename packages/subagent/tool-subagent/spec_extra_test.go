// Remaining cases of the DSH tool-subagent suite: the `list_subagent_models`
// discovery tool against live provider registrations and the Host allowlist,
// the delegation-depth status context through real prompt assembly, and the
// live `subagentModelSelection` setting.

package toolsubagent_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
	"github.com/zeokeel/zeokeel/packages/subagent/tool-subagent"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// catalogAdapter is the spec's CatalogAdapter: a fixed provider catalog and
// exact model metadata.
type catalogAdapter struct {
	mu        sync.Mutex
	empty     bool
	listed    int
	resolved  int
	failList  error
	failModel error
}

func (a *catalogAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return llm.ChunksOf(textChunks("ok")...)
}

func (a *catalogAdapter) ProviderInfo(provider string) llm.LlmProviderInfo {
	return llm.LlmProviderInfo{ID: provider, Name: strings.ToUpper(provider) + " API"}
}

func (a *catalogAdapter) ListModels(provider string) ([]llm.LlmModelInfo, error) {
	a.mu.Lock()
	a.listed++
	fail := a.failList
	empty := a.empty
	a.mu.Unlock()
	if fail != nil {
		return nil, fail
	}
	if empty {
		return nil, nil
	}
	return []llm.LlmModelInfo{
		{Provider: provider, ID: "fast", Name: "Fast", Description: "Focused work."},
		{Provider: provider, ID: "plain", Name: "Plain"},
	}, nil
}

func (a *catalogAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	a.mu.Lock()
	a.resolved++
	fail := a.failModel
	a.mu.Unlock()
	if fail != nil {
		return llm.LlmResolvedModelInfo{}, fail
	}
	if model == "plain" {
		return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: "Plain"}}, nil
	}
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: "Fast", Description: "Focused work."}}, nil
}

func (a *catalogAdapter) calls() (listed, resolved int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.listed, a.resolved
}

// composeSelection mounts the host with an optional settings row and keeps the
// row fibers a test needs to edit or dispose.
type selectionHost struct {
	*host
	settingsRow *cordis.Fiber
	toolRow     *cordis.Fiber
	prompt      *systemprompt.SystemPrompt
}

// composeWithSettings builds the delegation composition, optionally mounting
// the model-selection settings row and a discovery tool.
func composeWithSettings(t *testing.T, settings map[string]any, toolConfig map[string]any) *selectionHost {
	t.Helper()
	workdir := t.TempDir()
	home := t.TempDir()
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
		{&systemprompt.Plugin{}, nil},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workdir}},
		{provideSessionQuery{}, nil},
		{&agentloop.Plugin{}, map[string]any{"agents": []any{}}},
		{&subagent.Plugin{}, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4}},
		{&subagentspawninprocess.Plugin{}, nil},
	}
	for _, step := range steps {
		mount(t, ctx, step.plugin, step.config)
	}
	h := &selectionHost{host: &host{ctx: ctx, home: home, adapter: &adapter{}}}
	if settings != nil {
		h.settingsRow = mountFiberOf(t, ctx, &toolsubagent.ModelSelectionSettingsPlugin{}, settings)
	}
	h.toolRow = mountFiberOf(t, ctx, &toolsubagent.Plugin{}, toolConfig)
	h.sessions = getService(t, ctx, session.Key)
	h.agents = getService(t, ctx, agent.Key)
	h.tools = getService(t, ctx, tools.Key)
	h.runtime = getService(t, ctx, subagent.Key)
	h.prompt = getService(t, ctx, systemprompt.Key)
	if _, err := getService(t, ctx, llm.Key).RegisterAdapter(ctx, []string{"test"}, h.adapter); err != nil {
		t.Fatal(err)
	}
	return h
}

// mountFiberOf mounts one row and returns its fiber.
func mountFiberOf(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v (%v)", plugin.Name(), fiber.State(), fiber.Error())
	}
	return fiber
}

// createChild creates one live agent whose persisted depth and runtime depth
// are set independently.
func (h *selectionHost) createChild(t *testing.T, id session.SessionID, persistedDepth, runtimeDepth int) agent.Agent {
	t.Helper()
	depth := persistedDepth
	runtime := runtimeDepth
	handle, err := h.agents.Create(h.ctx, agent.CreateAgentOptions{
		SessionID: id, Meta: &agent.CreateAgentMeta{DelegationDepth: &depth},
		AgentOptions: &agent.AgentOptions{Provider: "test", Model: "m1", SubagentDepth: &runtime},
	})
	if err != nil {
		t.Fatal(err)
	}
	return handle.Agent
}

// depthTexts assembles the prompt for one agent and returns its depth
// contexts.
func (h *selectionHost) depthTexts(t *testing.T, a agent.Agent) []string {
	t.Helper()
	assembly, err := h.prompt.Assemble(context.Background(), agent.AssembleContextFor(a))
	if err != nil {
		t.Fatal(err)
	}
	texts := []string{}
	for _, part := range assembly.Contexts {
		if strings.HasSuffix(part.Name, ":depth") && part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return texts
}

// TestListModelsListsRegisteredProvidersAndFollowsRegistration proves the
// provider listing follows live adapter registrations.
func TestListModelsListsRegisteredProvidersAndFollowsRegistration(t *testing.T) {
	h := composeWithSettings(t, map[string]any{
		"enabled":       true,
		"allowedModels": []any{map[string]any{"provider": "alpha", "model": "fast"}, map[string]any{"provider": "beta", "model": "fast"}},
	}, map[string]any{"provider": "spawn", "modelDiscovery": true})
	parent := h.createParent(t, "session-list-providers")
	empty := h.call(t, parent, "list_subagent_models", map[string]any{})
	if empty.IsError || textOf(empty.Content) != "(no LLM providers)" {
		t.Fatalf("empty listing = %+v", empty)
	}
	runtime := getService(t, h.ctx, llm.Key)
	registration, err := runtime.RegisterAdapter(h.ctx, []string{"alpha"}, &catalogAdapter{})
	if err != nil {
		t.Fatal(err)
	}
	providers := h.call(t, parent, "list_subagent_models", map[string]any{})
	if providers.IsError || textOf(providers.Content) != "alpha — ALPHA API" {
		t.Fatalf("provider listing = %+v", providers)
	}
	registration.Replace([]string{"beta"})
	changed := h.call(t, parent, "list_subagent_models", map[string]any{})
	if changed.IsError || textOf(changed.Content) != "beta — BETA API" {
		t.Fatalf("changed listing = %+v", changed)
	}
}

// TestListModelsListsOneProvidersAdvertisedModels proves a provider request
// renders every advertised model without treating the catalog as a whitelist.
func TestListModelsListsOneProvidersAdvertisedModels(t *testing.T) {
	h := composeWithSettings(t, map[string]any{
		"enabled":       true,
		"allowedModels": []any{map[string]any{"provider": "alpha", "model": "fast"}, map[string]any{"provider": "alpha", "model": "plain"}},
	}, map[string]any{"provider": "spawn", "modelDiscovery": true})
	if _, err := getService(t, h.ctx, llm.Key).RegisterAdapter(h.ctx, []string{"alpha"}, &catalogAdapter{}); err != nil {
		t.Fatal(err)
	}
	parent := h.createParent(t, "session-list-models")
	result := h.call(t, parent, "list_subagent_models", map[string]any{"provider": "alpha"})
	if result.IsError {
		t.Fatalf("model listing = %+v", result.Error)
	}
	if got := textOf(result.Content); got != "alpha/fast — Fast: Focused work.\nalpha/plain — Plain" {
		t.Fatalf("model listing = %q", got)
	}
}

// TestListModelsIntersectsDiscoveryWithTheSessionAllowlist proves the Host
// setting narrows providers and models, and refuses a denied exact route.
func TestListModelsIntersectsDiscoveryWithTheSessionAllowlist(t *testing.T) {
	h := composeWithSettings(t, map[string]any{
		"enabled": true,
		"allowedModels": []any{
			map[string]any{"provider": "alpha", "model": "fast"},
			map[string]any{"provider": "alpha", "model": "unlisted"},
			map[string]any{"provider": "missing", "model": "hidden"},
		},
	}, map[string]any{"provider": "spawn", "modelDiscovery": true})
	if _, err := getService(t, h.ctx, llm.Key).RegisterAdapter(h.ctx, []string{"alpha", "beta"}, &catalogAdapter{}); err != nil {
		t.Fatal(err)
	}
	parent := h.createParent(t, "session-list-allowlist")
	if got := textOf(h.call(t, parent, "list_subagent_models", map[string]any{}).Content); got != "alpha — ALPHA API" {
		t.Fatalf("provider listing = %q", got)
	}
	if got := textOf(h.call(t, parent, "list_subagent_models", map[string]any{"provider": "alpha"}).Content); got != "alpha/fast — Fast: Focused work." {
		t.Fatalf("allowed model listing = %q", got)
	}
	// An allowed but unadvertised exact route still resolves its metadata.
	unlisted := h.call(t, parent, "list_subagent_models", map[string]any{"provider": "alpha", "model": "unlisted"})
	if unlisted.IsError || !strings.Contains(textOf(unlisted.Content), "alpha/unlisted — Fast") {
		t.Fatalf("unlisted exact route = %+v", unlisted)
	}
	denied := h.call(t, parent, "list_subagent_models", map[string]any{"provider": "alpha", "model": "plain"})
	if !denied.IsError || !strings.Contains(textOf(denied.Content), "is not allowed by the current subagent model selection setting") {
		t.Fatalf("denied route = %+v", denied)
	}
	if denied.Error == nil || denied.Error.Info == nil || denied.Error.Info.Code != "MODEL_ROUTE_NOT_ALLOWED" {
		t.Fatalf("denied info = %+v", denied.Error)
	}
}

// TestListModelsRejectsAnUnauthorizedProviderBeforeItsCatalog proves the
// provider check precedes any adapter lookup.
func TestListModelsRejectsAnUnauthorizedProviderBeforeItsCatalog(t *testing.T) {
	h := composeWithSettings(t, map[string]any{
		"enabled":       true,
		"allowedModels": []any{map[string]any{"provider": "alpha", "model": "fast"}},
	}, map[string]any{"provider": "spawn", "modelDiscovery": true})
	adapter := &catalogAdapter{}
	if _, err := getService(t, h.ctx, llm.Key).RegisterAdapter(h.ctx, []string{"alpha", "secret"}, adapter); err != nil {
		t.Fatal(err)
	}
	parent := h.createParent(t, "session-list-unauthorized")
	result := h.call(t, parent, "list_subagent_models", map[string]any{"provider": "secret"})
	if !result.IsError || !strings.Contains(textOf(result.Content), `provider "secret" is not allowed`) {
		t.Fatalf("unauthorized provider = %+v", result)
	}
	if listed, _ := adapter.calls(); listed != 0 {
		t.Fatalf("the adapter catalog must not be read: %d", listed)
	}
}

// TestListModelsReportsEmptyAndFailingCatalogs proves the two empty outcomes
// and a failed catalog lookup.
func TestListModelsReportsEmptyAndFailingCatalogs(t *testing.T) {
	h := composeWithSettings(t, map[string]any{
		"enabled":       true,
		"allowedModels": []any{map[string]any{"provider": "alpha", "model": "unlisted"}},
	}, map[string]any{"provider": "spawn", "modelDiscovery": true})
	if _, err := getService(t, h.ctx, llm.Key).RegisterAdapter(h.ctx, []string{"alpha"}, &catalogAdapter{}); err != nil {
		t.Fatal(err)
	}
	parent := h.createParent(t, "session-list-empty-catalog")
	if got := textOf(h.call(t, parent, "list_subagent_models", map[string]any{"provider": "alpha"}).Content); got != "(no advertised models for alpha)" {
		t.Fatalf("empty catalog = %q", got)
	}
	failing := &catalogAdapter{failList: errString("catalog unavailable")}
	second := composeWithSettings(t, map[string]any{
		"enabled":       true,
		"allowedModels": []any{map[string]any{"provider": "alpha", "model": "fast"}},
	}, map[string]any{"provider": "spawn", "modelDiscovery": true})
	if _, err := getService(t, second.ctx, llm.Key).RegisterAdapter(second.ctx, []string{"alpha"}, failing); err != nil {
		t.Fatal(err)
	}
	result := second.call(t, second.createParent(t, "session-list-failing"), "list_subagent_models", map[string]any{"provider": "alpha"})
	if !result.IsError || !strings.Contains(textOf(result.Content), "catalog unavailable") {
		t.Fatalf("failing catalog = %+v", result)
	}
}

// TestDepthContextStatesTheExhaustedBudget proves the depth context appears
// only when no level remains, uses the deeper runtime depth, and is removed
// with optional runtime context.
func TestDepthContextStatesTheExhaustedBudget(t *testing.T) {
	h := composeWithSettings(t, nil, map[string]any{"provider": "spawn", "maxDepth": 1})
	deep := h.createChild(t, "session-depth-deep", 1, 1)
	want := "Delegation depth for `subagent`: current 1, maximum 1, remaining levels 0. " +
		"Do not call `subagent` at this depth; carry out the work directly."
	if got := h.depthTexts(t, deep); len(got) != 1 || got[0] != want {
		t.Fatalf("depth context = %v", got)
	}
	// A shallower runtime depth than the persisted header never hides the
	// exhausted budget: the persisted header is the floor.
	restored := h.createChild(t, "session-depth-restored", 1, 0)
	if got := h.depthTexts(t, restored); len(got) != 1 || got[0] != want {
		t.Fatalf("restored depth context = %v", got)
	}
	// A deeper runtime depth than the saved header wins.
	deeper := h.createChild(t, "session-depth-deeper", 0, 1)
	if got := h.depthTexts(t, deeper); len(got) != 1 || !strings.Contains(got[0], "current 1, maximum 1") {
		t.Fatalf("deeper runtime context = %v", got)
	}
	// Suppressing optional runtime context drops the section entirely.
	restore, err := h.prompt.SuppressRuntimeContext(deep.Ctx())
	if err != nil {
		t.Fatal(err)
	}
	if got := h.depthTexts(t, deep); len(got) != 0 {
		t.Fatalf("suppressed depth context = %v", got)
	}
	restore.Dispose()
	if got := h.depthTexts(t, deep); len(got) != 1 {
		t.Fatalf("restored depth context = %v", got)
	}
}

// TestDepthContextOmittedForRemainingLevelsAndProviderManaged proves the
// context stays silent when room remains and when the provider owns the cap.
func TestDepthContextOmittedForRemainingLevelsAndProviderManaged(t *testing.T) {
	h := composeWithSettings(t, nil, map[string]any{"provider": "spawn", "maxDepth": 2})
	shallow := h.createChild(t, "session-depth-room", 0, 0)
	if got := h.depthTexts(t, shallow); len(got) != 0 {
		t.Fatalf("room remaining = %v", got)
	}
	managed := composeWithSettings(t, nil, map[string]any{"provider": "spawn", "maxDepth": "provider-managed"})
	exhausted := managed.createChild(t, "session-depth-managed", 3, 3)
	if got := managed.depthTexts(t, exhausted); len(got) != 0 {
		t.Fatalf("provider-managed = %v", got)
	}
}

// TestDepthContextFollowsItsToolRow proves each plugin row owns its depth
// context, and the section disappears when the provider unmounts.
func TestDepthContextFollowsItsToolRow(t *testing.T) {
	h := composeWithSettings(t, nil, map[string]any{"provider": "spawn", "maxDepth": 0})
	child := h.createChild(t, "session-depth-row", 0, 0)
	if got := h.depthTexts(t, child); len(got) != 1 {
		t.Fatalf("owner context = %v", got)
	}
	extra := mountFiberOf(t, h.ctx, &toolsubagent.Plugin{}, map[string]any{"provider": "spawn", "toolName": "extra", "maxDepth": 0})
	if got := h.depthTexts(t, child); len(got) != 2 {
		t.Fatalf("two contexts = %v", got)
	}
	if err := extra.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := h.depthTexts(t, child); len(got) != 1 {
		t.Fatalf("after disposal = %v", got)
	}
	if err := h.toolRow.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := h.depthTexts(t, child); len(got) != 0 {
		t.Fatalf("after owner disposal = %v", got)
	}
}

// TestModelSelectionSettingsSampleLiveEdits proves the settings service reads
// its live value on every call.
func TestModelSelectionSettingsSampleLiveEdits(t *testing.T) {
	h := composeWithSettings(t, map[string]any{
		"enabled":       false,
		"allowedModels": []any{map[string]any{"provider": "alpha", "model": "fast"}},
	}, map[string]any{"provider": "spawn"})
	settings := getService(t, h.ctx, toolsubagent.ModelSelectionKey)
	routes, err := settings.AllowedRoutes()
	if err != nil || routes != nil {
		t.Fatalf("disabled setting routes = %v, %v", routes, err)
	}
	updateSettings(t, h.settingsRow, "enabled", true)
	routes, err = settings.AllowedRoutes()
	if err != nil || len(routes) != 1 || routes[0].Provider != "alpha" || routes[0].Model != "fast" {
		t.Fatalf("enabled setting routes = %+v, %v", routes, err)
	}
	// An enabled setting with no route is a configuration failure.
	updateSettings(t, h.settingsRow, "allowedModels", []any{})
	if _, err := settings.AllowedRoutes(); err == nil || !strings.Contains(err.Error(), "requires at least one allowed model") {
		t.Fatalf("empty allowlist = %v", err)
	}
	// The default route is read live too.
	updateSettings(t, h.settingsRow, "defaultModel", map[string]any{"provider": "alpha", "model": "fast"})
	if route := settings.DefaultRoute(); route == nil || route.Model != "fast" {
		t.Fatalf("default route = %+v", route)
	}
}

// updateSettings writes one live settings member.
func updateSettings(t *testing.T, row *cordis.Fiber, path string, value any) {
	t.Helper()
	if row == nil {
		t.Fatal("the settings row fiber is unavailable")
	}
	for _, entry := range cosmokit.VolatileEntries(row.Config()) {
		if strings.Join(entry.Path, ".") != path {
			continue
		}
		next, err := cosmokit.CreateVolatile(value)
		if err != nil {
			t.Fatal(err)
		}
		cosmokit.UpdateVolatile(entry.Ref, next)
		return
	}
	t.Fatalf("no settings member %q", path)
}

// errString is a tiny error value for adapter failures.
type errString string

func (e errString) Error() string { return string(e) }

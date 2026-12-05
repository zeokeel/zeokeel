// Port of DSH packages/experimental/browser-use-stagehand-native/tests/provider.spec.ts:
// native browser ownership through the real Agent, Session, and tool runtime
// services. The browser is the fake CDP stand-in; everything above it is real.

package browserusestagehandnative

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	browseruse "github.com/zeokeel/zeokeel/packages/browser-use/browser-use"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// providerFixture is one mounted provider and its live Agent.
type providerFixture struct {
	t        *testing.T
	ctx      cordis.Context
	provider *cordis.Fiber
	fake     *fakeCDP
	launcher *fakeLauncher
	harness  *agentlooptestkit.Harness
	agent    coreagent.Agent
	calls    atomic.Int32
}

// providerOptions are one fixture's setup choices.
type providerOptions struct {
	// overrides replace members of the resolved configuration.
	overrides map[string]any
	// extraFakes are additional browsers for multi-Session launch assertions.
	extraFakes []*fakeCDP
	// attach attaches to the fixture's fake browser instead of launching.
	attach bool
	// launcherFailures makes the first launches fail before succeeding.
	launcherFailures int
	// adapter replaces the scripted model (nil = a scripted adapter with no
	// replies).
	adapter llm.LlmAdapter
	// skipProvider mounts no provider (schema-only tests).
	skipProvider bool
}

// setupProvider mounts the provider over the real services.
func setupProvider(t *testing.T, options providerOptions) *providerFixture {
	t.Helper()
	fixture := &providerFixture{t: t, fake: newFakeCDP(t)}
	endpoints := []string{fixture.fake.Endpoint()}
	for _, extra := range options.extraFakes {
		endpoints = append(endpoints, extra.Endpoint())
	}
	fixture.launcher = (&fakeLauncher{endpoints: endpoints, failures: options.launcherFailures}).install(t)

	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	fixture.ctx = ctx
	if err := agentlooptestkit.MountDependencies(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(attachmentlocal.Plugin{}, map[string]any{"dshHome": t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(browseruse.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if options.adapter == nil {
		adapter := &scriptedAdapter{}
		options.adapter = adapter
	}
	if llmRuntime, ok := cordis.Get(ctx, llm.Key); ok {
		if _, err := llmRuntime.RegisterAdapter(ctx, []string{"stagehand"}, options.adapter); err != nil {
			t.Fatal(err)
		}
	}
	if !options.skipProvider {
		config := resolvedConfig()
		if options.attach {
			config["mode"] = ModeAttach
			config["cdpEndpoint"] = fixture.fake.Endpoint()
			config["executablePath"] = ""
		}
		for key, value := range options.overrides {
			config[key] = value
		}
		fiber, err := ctx.Plugin(&Plugin{}, config)
		if err != nil {
			t.Fatalf("provider: %v", err)
		}
		fixture.provider = fiber
	}
	harness, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fixture.harness = harness
	agent, err := harness.Create(session.SessionID("stagehand-fixture"), &coreagent.AgentOptions{Provider: "fixture", Model: "vision"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fixture.agent = agent
	return fixture
}

// createAgent creates one more live Agent through the production loop.
func (f *providerFixture) createAgent(id string) coreagent.Agent {
	f.t.Helper()
	agent, err := f.harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "fixture", Model: "vision"}, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return agent
}

// resolvedConfig is one complete launch configuration.
func resolvedConfig() map[string]any {
	return map[string]any{
		"model":              map[string]any{"modelName": "stagehand/fixture", "apiKey": "fixture-model-key"},
		"mode":               ModeLaunch,
		"executablePath":     "/fixture/chromium",
		"headless":           true,
		"operationTimeoutMs": 30000,
		"shutdownGraceMs":    5000,
	}
}

// execute runs one tool call for the fixture's Agent.
func (f *providerFixture) execute(method string, arguments any) tools.ToolExecutionResult {
	return f.executeAs(f.agent, context.Background(), method, arguments)
}

// executeAs runs one tool call for agent.
func (f *providerFixture) executeAs(agent coreagent.Agent, signal context.Context, method string, arguments any) tools.ToolExecutionResult {
	f.t.Helper()
	// A missing argument value crosses the bridge as `null`, exactly as the MCP
	// bridge passes it (DSH reads it as `{}`).
	raw := json.RawMessage("null")
	if arguments != nil {
		raw = mustArguments(f.t, arguments)
	}
	index := f.calls.Add(1)
	result, err := tooltestkit.ExecuteToolFixture(f.ctx, tools.ToolExecutionInput{
		CallID:    llm.ToolCallID(fmt.Sprintf("stagehand-%d", index)),
		Name:      "stagehand_" + method,
		Arguments: raw,
		Agent:     agent,
		Signal:    signal,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return result
}

// errorInfo reads one failure's class and code.
func errorInfo(t *testing.T, result tools.ToolExecutionResult) tools.ToolErrorInfo {
	t.Helper()
	if result.Error == nil || result.Error.Info == nil {
		t.Fatalf("result = %+v (content %v)", result, result.Content)
	}
	return *result.Error.Info
}

// resultTextOf reads one successful result's text.
func resultTextOf(t *testing.T, result tools.ToolExecutionResult) string {
	t.Helper()
	lines := make([]string, 0, len(result.Content))
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			lines = append(lines, block.Text)
		}
	}
	return strings.Join(lines, "\n")
}

// TestTheProviderPublishesSixToolsWithObjectSchemas covers DSH's catalog.
func TestTheProviderPublishesSixToolsWithObjectSchemas(t *testing.T) {
	fixture := setupProvider(t, providerOptions{})
	toolsService, ok := cordis.Get(fixture.ctx, tools.Key)
	if !ok {
		t.Fatal("the tools service is unavailable")
	}
	listed, err := toolsService.GetAll(fixture.agent)
	if err != nil {
		t.Fatal(err)
	}
	offered := map[string]bool{}
	for _, definition := range listed {
		if strings.HasPrefix(definition.Name, "stagehand_") {
			offered[definition.Name] = true
			var schema map[string]any
			if err := json.Unmarshal(definition.Parameters, &schema); err != nil {
				t.Fatalf("%s parameters: %v", definition.Name, err)
			}
			if schema["type"] != "object" {
				t.Fatalf("%s parameters = %s", definition.Name, definition.Parameters)
			}
		}
	}
	if len(offered) != 6 {
		t.Fatalf("tools = %v", offered)
	}
	for _, name := range ToolNames() {
		if !offered[name] {
			t.Fatalf("%s is missing from %v", name, offered)
		}
	}
}

// TestBrowserStartIsLazyAndDistinctPerSession covers DSH's per-Session launch.
func TestBrowserStartIsLazyAndDistinctPerSession(t *testing.T) {
	second := newFakeCDP(t)
	fixture := setupProvider(t, providerOptions{extraFakes: []*fakeCDP{second}})
	if len(fixture.launcher.launchOptions()) != 0 {
		t.Fatal("a browser was launched before any tool call")
	}
	if result := fixture.execute("navigate", map[string]any{"url": "https://first.example"}); result.IsError {
		t.Fatalf("navigate: %v", result.Content)
	}
	other := fixture.createAgent("stagehand-second")
	if result := fixture.executeAs(other, context.Background(), "navigate", map[string]any{"url": "https://second.example"}); result.IsError {
		t.Fatalf("second navigate: %v", result.Content)
	}
	if launches := fixture.launcher.launchOptions(); len(launches) != 2 {
		t.Fatalf("launches = %d", len(launches))
	}
	if urls := fixture.fake.urls(); len(urls) != 1 || urls[0] != "https://first.example" {
		t.Fatalf("first browser urls = %v", urls)
	}
	if urls := second.urls(); len(urls) != 1 || urls[0] != "https://second.example" {
		t.Fatalf("second browser urls = %v", urls)
	}
}

// TestAnAttachedBrowserIsReservedForOneLiveSession covers DSH's exclusivity.
func TestAnAttachedBrowserIsReservedForOneLiveSession(t *testing.T) {
	fixture := setupProvider(t, providerOptions{attach: true})
	if result := fixture.execute("tabs", map[string]any{"action": "list"}); result.IsError {
		t.Fatalf("tabs: %v", result.Content)
	}
	other := fixture.createAgent("stagehand-other")
	result := fixture.executeAs(other, context.Background(), "tabs", map[string]any{"action": "list"})
	info := errorInfo(t, result)
	if info.Code != "BROWSER_LOCKED" || info.Name != "BrowserSessionError" {
		t.Fatalf("info = %+v", info)
	}
	// Tool arguments cannot switch the endpoint or the model.
	override := fixture.execute("navigate", map[string]any{"url": "https://example.com", "cdpEndpoint": "http://other"})
	if info := errorInfo(t, override); info.Code != "INVALID_ARGS" {
		t.Fatalf("info = %+v", info)
	}
	// A malformed URL is reported before any browser work.
	malformed := fixture.execute("navigate", map[string]any{"url": "not a url"})
	if info := errorInfo(t, malformed); info.Code != "INVALID_ARGS" {
		t.Fatalf("info = %+v", info)
	}
	if text := resultTextOf(t, malformed); text != "Error: invalid arguments: arguments.url: Invalid URL" {
		t.Fatalf("text = %q", text)
	}
}

// TestInvalidArgumentsFailBeforeTheBrowserIsAcquired covers DSH's pre-dispatch
// validation.
func TestInvalidArgumentsFailBeforeTheBrowserIsAcquired(t *testing.T) {
	fixture := setupProvider(t, providerOptions{})
	if info := errorInfo(t, fixture.execute("navigate", map[string]any{"url": "not a url"})); info.Code != "INVALID_ARGS" {
		t.Fatalf("info = %+v", info)
	}
	if len(fixture.launcher.launchOptions()) != 0 {
		t.Fatal("an invalid call launched a browser")
	}
}

// TestNonObjectArgumentsAreAnEmptyRequest covers DSH's MCP-bridge argument
// reading.
func TestNonObjectArgumentsAreAnEmptyRequest(t *testing.T) {
	fixture := setupProvider(t, providerOptions{})
	result := fixture.execute("screenshot", nil)
	if result.IsError {
		t.Fatalf("screenshot: %v", result.Content)
	}
	if len(fixture.launcher.launchOptions()) != 1 {
		t.Fatal("the browser was not launched lazily")
	}
}

// TestUnavailableTabsReachTheCaller covers DSH's STAGEHAND_TAB_NOT_FOUND.
func TestUnavailableTabsReachTheCaller(t *testing.T) {
	fixture := setupProvider(t, providerOptions{})
	result := fixture.execute("navigate", map[string]any{"url": "https://example.com", "pageId": "missing"})
	if info := errorInfo(t, result); info.Code != CodeTabNotFound || info.Name != ErrorName {
		t.Fatalf("info = %+v", info)
	}
}

// TestAnUnsuccessfulActionReachesTheCallerAsActFailed covers DSH's act failure.
func TestAnUnsuccessfulActionReachesTheCallerAsActFailed(t *testing.T) {
	adapter := &scriptedAdapter{script: [][]llm.StreamChunk{
		toolTurn("done-1", actionToolDone, `{"success":false,"message":"Fixture button unavailable"}`),
	}}
	fixture := setupProvider(t, providerOptions{adapter: adapter})
	result := fixture.execute("act", map[string]any{"instruction": "Click the missing button"})
	if info := errorInfo(t, result); info.Code != CodeActFailed {
		t.Fatalf("info = %+v", info)
	}
	if !strings.Contains(resultTextOf(t, result), "Fixture button unavailable") {
		t.Fatalf("text = %q", resultTextOf(t, result))
	}
}

// TestTheConfiguredModelServesTheNaturalLanguageOperations covers the separate
// model configuration.
func TestTheConfiguredModelServesTheNaturalLanguageOperations(t *testing.T) {
	adapter := &scriptedAdapter{script: [][]llm.StreamChunk{
		toolTurn("click-1", actionToolClick, `{"uid":"1_3"}`),
		toolTurn("done-1", actionToolDone, `{"success":true,"message":"Clicked"}`),
		textTurn("{\"extraction\":\"Fixture heading\"}"),
	}}
	fixture := setupProvider(t, providerOptions{adapter: adapter})
	if result := fixture.execute("act", map[string]any{"instruction": "Click the fixture button"}); result.IsError {
		t.Fatalf("act: %v", result.Content)
	}
	extraction := fixture.execute("extract", map[string]any{"instruction": "Read the heading",
		"schema": map[string]any{"type": "object", "properties": map[string]any{"extraction": map[string]any{"type": "string"}}}})
	if extraction.IsError {
		t.Fatalf("extract: %v", extraction.Content)
	}
	if !strings.Contains(resultTextOf(t, extraction), "Fixture heading") {
		t.Fatalf("extract text = %q", resultTextOf(t, extraction))
	}
	for _, request := range adapter.Requests() {
		if request.Provider != "stagehand" || request.Model != "fixture" {
			t.Fatalf("route = %s/%s", request.Provider, request.Model)
		}
	}
	if len(adapter.Requests()) != 3 {
		t.Fatalf("model requests = %d", len(adapter.Requests()))
	}
}

// TestDisposingTheProviderStopsToolsAndReleasesTheReservation covers DSH's
// teardown ordering.
func TestDisposingTheProviderStopsToolsAndReleasesTheReservation(t *testing.T) {
	fixture := setupProvider(t, providerOptions{})
	if result := fixture.execute("tabs", map[string]any{"action": "list"}); result.IsError {
		t.Fatalf("tabs: %v", result.Content)
	}
	registry, ok := cordis.Get(fixture.ctx, browseruse.Key)
	if !ok {
		t.Fatal("the browserUse service is unavailable")
	}
	if name, _ := registry.ProviderName(); string(name) != ProviderName {
		t.Fatalf("provider name = %q", name)
	}
	if err := fixture.provider.Dispose(); err != nil {
		t.Fatal(err)
	}
	if name, ok := registry.ProviderName(); ok {
		t.Fatalf("provider name = %q after unload", name)
	}
	toolsService, _ := cordis.Get(fixture.ctx, tools.Key)
	listed, err := toolsService.GetAll(fixture.agent)
	if err != nil {
		t.Fatal(err)
	}
	for _, definition := range listed {
		if strings.HasPrefix(definition.Name, "stagehand_") {
			t.Fatalf("%s survived the unload", definition.Name)
		}
	}
	fixture.launcher.mu.Lock()
	stopped := fixture.launcher.processes[0].stopped
	fixture.launcher.mu.Unlock()
	if stopped != 1 {
		t.Fatalf("process stops = %d", stopped)
	}
}

// TestCancellationClosesTheConnectionAndTheNextCallReconnects covers DSH's
// reconnect-after-cancellation contract.
func TestCancellationClosesTheConnectionAndTheNextCallReconnects(t *testing.T) {
	adapter := &blockingAdapter{entered: make(chan struct{}), release: make(chan struct{})}
	fixture := setupProvider(t, providerOptions{adapter: adapter, overrides: map[string]any{"shutdownGraceMs": 50}})
	if result := fixture.execute("navigate", map[string]any{"url": "https://kept.example/"}); result.IsError {
		t.Fatalf("navigate: %v", result.Content)
	}
	controller, cancel := context.WithCancelCause(context.Background())
	results := make(chan tools.ToolExecutionResult, 1)
	go func() {
		results <- fixture.executeAs(fixture.agent, controller, "extract", map[string]any{"instruction": "Read the heading"})
	}()
	<-adapter.entered
	cancel(errors.New("Stop inference"))
	// DSH releases the active SDK request before the canceled call can finish
	// draining its connection.
	close(adapter.release)
	var canceled tools.ToolExecutionResult
	select {
	case canceled = <-results:
	case <-time.After(5 * time.Second):
		t.Fatal("the canceled call did not return")
	}
	if info := errorInfo(t, canceled); info.Code != "ABORTED" {
		t.Fatalf("info = %+v", info)
	}
	tabs := fixture.execute("tabs", map[string]any{"action": "list"})
	if tabs.IsError {
		t.Fatalf("tabs: %v", tabs.Content)
	}
	if !strings.Contains(resultTextOf(t, tabs), "https://kept.example/") {
		t.Fatalf("tabs = %q", resultTextOf(t, tabs))
	}
	if launches := fixture.launcher.launchOptions(); len(launches) != 1 {
		t.Fatalf("launches = %d", len(launches))
	}
	if connections := fixture.fake.connectionCount(); connections < 2 {
		t.Fatalf("connections = %d", connections)
	}
}

// TestTheConfigurationSchemaMatchesDSH covers DSH's resolved defaults and
// rejections.
func TestTheConfigurationSchemaMatchesDSH(t *testing.T) {
	config, err := ParseConfig(map[string]any{
		"model": map[string]any{"modelName": "stagehand/fixture", "apiKey": "fixture-model-key"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if config.Mode != ModeLaunch || !config.Headless || config.OperationTimeoutMs != 30000 || config.ShutdownGraceMs != 5000 {
		t.Fatalf("defaults = %+v", config)
	}
	for name, value := range map[string]map[string]any{
		"blank api key":              {"model": map[string]any{"modelName": "stagehand/fixture", "apiKey": " "}},
		"unknown model member":       {"model": map[string]any{"modelName": "stagehand/fixture", "apiKey": "k", "baseURL": "https://fixture"}},
		"unprefixed model":           {"model": map[string]any{"modelName": "fixture", "apiKey": "k"}},
		"missing model":              {"mode": ModeLaunch},
		"timer overflow":             {"model": map[string]any{"modelName": "stagehand/fixture", "apiKey": "k"}, "shutdownGraceMs": 1 << 31},
		"operation timeout overflow": {"model": map[string]any{"modelName": "stagehand/fixture", "apiKey": "k"}, "operationTimeoutMs": 1<<31 - 10000},
	} {
		if _, err := ParseConfig(value); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	if _, err := ParseConfig(map[string]any{
		"model":           map[string]any{"modelName": "stagehand/fixture", "apiKey": "k"},
		"shutdownGraceMs": 1 << 31,
	}); err == nil {
		t.Fatal("an overflowing shutdown grace was accepted")
	}
	if _, err := ParseConfig(map[string]any{
		"model":              map[string]any{"modelName": "stagehand/fixture", "apiKey": "k"},
		"operationTimeoutMs": 1<<31 - 10000,
	}); err == nil {
		t.Fatal("an overflowing operation timeout was accepted")
	}
}

// TestInconsistentConnectionChoicesAreRejected covers DSH's apply checks.
func TestInconsistentConnectionChoicesAreRejected(t *testing.T) {
	cases := map[string]struct {
		config map[string]any
		reason string
	}{
		"attach without endpoint": {
			config: map[string]any{"mode": ModeAttach}, reason: "Stagehand attach mode requires cdpEndpoint"},
		"attach with executable": {
			config: map[string]any{"mode": ModeAttach, "cdpEndpoint": "http://localhost:9222", "executablePath": "/chrome"},
			reason: "Stagehand executablePath requires launch mode"},
		"launch with endpoint": {
			config: map[string]any{"mode": ModeLaunch, "cdpEndpoint": "http://localhost:9222"},
			reason: "Stagehand cdpEndpoint requires attach mode"},
		"attach with a file endpoint": {
			config: map[string]any{"mode": ModeAttach, "cdpEndpoint": "file:///tmp/browser", "executablePath": ""},
			reason: ErrInvalidEndpoint.Error()},
	}
	for name, item := range cases {
		t.Run(name, func(t *testing.T) {
			config := resolvedConfig()
			for key, value := range item.config {
				config[key] = value
			}
			parsed, err := ParseConfig(config)
			if err != nil {
				t.Fatal(err)
			}
			err = ValidateConnectionConfig(parsed)
			if err == nil || !strings.Contains(err.Error(), item.reason) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

// TestAQueuedCallIsCanceledWithoutReachingThePage covers DSH's queued-work
// cancellation.
func TestAQueuedCallIsCanceledWithoutReachingThePage(t *testing.T) {
	adapter := &blockingAdapter{entered: make(chan struct{}), release: make(chan struct{})}
	fixture := setupProvider(t, providerOptions{adapter: adapter, overrides: map[string]any{"shutdownGraceMs": 50}})
	first := make(chan tools.ToolExecutionResult, 1)
	go func() {
		first <- fixture.executeAs(fixture.agent, context.Background(), "extract", map[string]any{"instruction": "Read the heading"})
	}()
	<-adapter.entered
	controller, cancel := context.WithCancelCause(context.Background())
	queued := make(chan tools.ToolExecutionResult, 1)
	go func() {
		queued <- fixture.executeAs(fixture.agent, controller, "navigate", map[string]any{"url": "https://canceled.example"})
	}()
	cancel(errors.New("Canceled queued navigation"))
	close(adapter.release)
	if result := <-first; result.IsError == false && len(result.Content) == 0 {
		t.Fatal("the first call produced no content")
	}
	select {
	case canceled := <-queued:
		// The queued call never started, so it is canceled before dispatch.
		if info := errorInfo(t, canceled); info.Code != "ABORTED_BEFORE_DISPATCH" && info.Code != "ABORTED" {
			t.Fatalf("info = %+v", info)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the queued call did not return")
	}
	for _, url := range fixture.fake.urls() {
		if url == "https://canceled.example" {
			t.Fatal("the canceled queued call navigated")
		}
	}
}

// TestAFailedBrowserRollsBackAndTheNextCallRetries covers DSH's retrieval of a
// failed initialization.
func TestAFailedBrowserRollsBackAndTheNextCallRetries(t *testing.T) {
	fixture := setupProvider(t, providerOptions{launcherFailures: 1})
	failed := fixture.execute("tabs", map[string]any{"action": "list"})
	if !failed.IsError {
		t.Fatalf("the first call succeeded: %v", failed.Content)
	}
	// A launch failure surfaces with the launcher's text and no provider code.
	if !strings.Contains(resultTextOf(t, failed), "Stagehand extension failed to start") {
		t.Fatalf("content = %q", resultTextOf(t, failed))
	}
	retried := fixture.execute("tabs", map[string]any{"action": "list"})
	if retried.IsError {
		t.Fatalf("the retry failed: %v", retried.Content)
	}
	if launches := fixture.launcher.launchOptions(); len(launches) != 2 {
		t.Fatalf("launches = %d", len(launches))
	}
	// The provider reservation survives the failed activation.
	registry, ok := cordis.Get(fixture.ctx, browseruse.Key)
	if !ok {
		t.Fatal("the browserUse service is unavailable")
	}
	if name, _ := registry.ProviderName(); string(name) != ProviderName {
		t.Fatalf("provider name = %q", name)
	}
}

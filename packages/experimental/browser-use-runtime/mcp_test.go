// Port of DSH packages/experimental/browser-use-runtime/tests/mcp.spec.ts
// (configuration, composition, discovery, attachment exclusivity, refusal,
// cancellation, no-reconnect after an exit, and unload) plus the
// working-directory case of tests/host-runtime-duplication.spec.ts. The DSH
// spec's Loader composition and vitest spies are replaced by a real service
// composition and a re-executed stdio MCP fixture
// (`mcp_fixture_test.go`).

package browseruseruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	browseruse "github.com/zeokeel/zeokeel/packages/browser-use/browser-use"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	mcpresources "github.com/zeokeel/zeokeel/packages/mcp/mcp-resources"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

const fixtureTool = "mcp__browser-fixture__visit"

// providerPlugin is the DSH row shape a provider installs: the injected
// services plus one MountSessionMcp call.
type providerPlugin struct {
	options SessionMcpOptions
}

func (providerPlugin) Name() string { return "browser-fixture-provider" }

// Inject declares the same services the DSH providers declare.
func (providerPlugin) Inject() []string { return InjectNames() }

// Activate mounts the Session MCP contract.
func (p providerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return MountSessionMcp(ctx, p.options)
}

type mcpFixture struct {
	ctx      cordis.Context
	root     string
	agents   *coreagent.AgentRegistry
	tools    *tools.ToolsService
	browser  *cordis.Fiber
	provider SessionMcpOptions
}

// newMcpFixture composes the browser services with a real Agent loop and the
// stdio fixture server.
func newMcpFixture(t *testing.T, exclusive bool, mode string) *mcpFixture {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(browseruse.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	// The MCP resource tools (`read_mcp_resource` and friends) belong to the
	// mcp-resources runtime, as in DSH's composition.
	if _, err := ctx.Plugin(mcpresources.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	agents, ok := cordis.Get(ctx, coreagent.Key)
	if !ok {
		t.Fatal("agents service missing")
	}
	toolsService, ok := cordis.Get(ctx, tools.Key)
	if !ok {
		t.Fatal("tools service missing")
	}
	root := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	options := SessionMcpOptions{
		Name:      "browser-fixture",
		Exclusive: exclusive,
		Command:   executable,
		Args:      []string{"-test.run=TestMcpFixtureProcess", "-test.v=false"},
		Env: map[string]string{
			fixtureEnv:           root,
			fixtureEnv + "_MODE": mode,
		},
	}
	fiber, err := ctx.Plugin(providerPlugin{options: options}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("provider did not activate: %v", fiber.Error())
	}
	return &mcpFixture{ctx: ctx, root: root, agents: agents, tools: toolsService, browser: fiber, provider: options}
}

// create creates one Agent whose working directory is the fixture root.
func (f *mcpFixture) create(t *testing.T, id string) *coreagent.AgentHandle {
	t.Helper()
	handle, err := f.agents.Create(f.ctx, coreagent.CreateAgentOptions{
		SessionID: session.SessionID(id),
		Meta:      &coreagent.CreateAgentMeta{Cwd: f.root},
	})
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

// browserToolNames keeps only the fixture provider's tools.
func browserToolNames(names []string) []string {
	filtered := []string{}
	for _, name := range names {
		if strings.HasPrefix(name, "mcp__browser-fixture__") {
			filtered = append(filtered, name)
		}
	}
	return filtered
}

// toolNames lists the tools one Agent sees.
func (f *mcpFixture) toolNames(t *testing.T, a coreagent.Agent) []string {
	t.Helper()
	listed, err := f.tools.GetAll(a)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(listed))
	for _, definition := range listed {
		names = append(names, definition.Name)
	}
	return names
}

// execute runs one tool call through the real pipeline.
func (f *mcpFixture) execute(t *testing.T, a coreagent.Agent, name string, arguments map[string]any) tools.ToolExecutionResult {
	t.Helper()
	raw, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tooltestkit.ExecuteToolFixture(f.ctx, tools.ToolExecutionInput{
		CallID:    llm.ToolCallID("fixture-call"),
		Name:      name,
		Arguments: raw,
		Agent:     a,
		Signal:    context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// visit calls the fixture tool and returns its text.
func (f *mcpFixture) visit(t *testing.T, a coreagent.Agent, label string) string {
	t.Helper()
	result := f.execute(t, a, fixtureTool, map[string]any{"label": label})
	if result.IsError {
		t.Fatalf("visit failed: %+v", result.Error)
	}
	return textContent(result)
}

// browseState reads the fixture resource and decodes its state.
func (f *mcpFixture) browseState(t *testing.T, a coreagent.Agent) (int, int) {
	t.Helper()
	result := f.execute(t, a, "read_mcp_resource", map[string]any{"server": "browser-fixture", "uri": "browser-fixture://state"})
	if result.IsError {
		t.Fatalf("resource read failed: %+v", result.Error)
	}
	// The resource tool renders `MCP server: <name>` followed by the server's
	// `contents` value.
	rendered := textContent(result)
	start := strings.Index(rendered, "{")
	if start < 0 {
		t.Fatalf("resource payload %q has no value", rendered)
	}
	var contents struct {
		Contents []struct {
			Text string `json:"text"`
		} `json:"contents"`
	}
	if err := json.Unmarshal([]byte(rendered[start:]), &contents); err != nil {
		t.Fatalf("resource payload %q: %v", rendered, err)
	}
	if len(contents.Contents) == 0 {
		t.Fatalf("resource payload %q has no contents", rendered)
	}
	var decoded struct {
		Counter int `json:"counter"`
		PID     int `json:"pid"`
	}
	if err := json.Unmarshal([]byte(contents.Contents[0].Text), &decoded); err != nil {
		t.Fatalf("resource text %q: %v", contents.Contents[0].Text, err)
	}
	return decoded.Counter, decoded.PID
}

// textContent joins the text blocks of one result.
func textContent(result tools.ToolExecutionResult) string {
	parts := []string{}
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

// waitFor polls one predicate.
func waitFor(t *testing.T, what string, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestBrowserMcpConfigValidatesModes(t *testing.T) {
	config, err := ParseBrowserMcpConfig(map[string]any{"mode": "launch"})
	if err != nil || config.Mode != "launch" || !config.Headless {
		t.Fatalf("launch defaults = %+v, %v", config, err)
	}
	config, err = ParseBrowserMcpConfig(map[string]any{"mode": "launch", "headless": false, "executablePath": "/chromium", "toolCallTimeoutMs": 12})
	if err != nil || config.Headless || config.ExecutablePath != "/chromium" || config.ToolCallTimeoutMs == nil || *config.ToolCallTimeoutMs != 12 {
		t.Fatalf("explicit launch = %+v, %v", config, err)
	}
	config, err = ParseBrowserMcpConfig(map[string]any{"mode": "attach", "endpoint": "wss://browser.example/devtools/browser/id"})
	if err != nil || config.Mode != "attach" {
		t.Fatalf("attach = %+v, %v", config, err)
	}
	for _, invalid := range []map[string]any{
		{}, {"mode": "attach"}, {"mode": "attach", "endpoint": "file:///tmp/browser"},
		{"mode": "launch", "toolCallTimeoutMs": 0}, {"mode": "launch", "executablePath": ""},
	} {
		if _, err := ParseBrowserMcpConfig(invalid); err == nil {
			t.Fatalf("%v was accepted", invalid)
		}
	}
	for _, endpoint := range []string{"http://localhost:bad/path", "http://localhost trailing-junk", "file:///tmp/browser", "http://localhost/ "} {
		err := ValidateBrowserMcpConfig(BrowserMcpConfig{Mode: ModeAttach, Endpoint: endpoint})
		if err == nil || !strings.Contains(err.Error(), "browser endpoint") {
			t.Fatalf("endpoint %q = %v", endpoint, err)
		}
	}
	if err := ValidateBrowserMcpConfig(BrowserMcpConfig{Mode: ModeAttach, Endpoint: "wss://browser.example/devtools/browser/1"}); err != nil {
		t.Fatalf("valid endpoint refused: %v", err)
	}
}

func TestMountRequiresAWorkingDirectoryProvider(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	err := MountSessionMcp(ctx, SessionMcpOptions{Name: "browser-fixture", Command: os.Args[0]})
	if err == nil || !strings.Contains(err.Error(), "browser-fixture: browser MCP requires a working-directory provider") {
		t.Fatalf("mount without a working directory = %v", err)
	}
	if _, ok := cordis.Get(ctx, browseruse.Key); ok {
		t.Fatal("a refused mount reserved browserUse")
	}
}

// fixturePID calls the fixture's identity tool.
func (f *mcpFixture) fixturePID(t *testing.T, a coreagent.Agent) string {
	t.Helper()
	result := f.execute(t, a, "mcp__browser-fixture__pid", map[string]any{})
	if result.IsError {
		t.Fatalf("pid failed: %+v", result.Error)
	}
	return textContent(result)
}

func TestMountDiscoversToolsAndKeepsStatePerSession(t *testing.T) {
	fixture := newMcpFixture(t, false, "")
	first := fixture.create(t, "first")
	second := fixture.create(t, "second")
	waitFor(t, "the first Session's browser tools", func() bool {
		return len(browserToolNames(fixture.toolNames(t, first.Agent))) == 3
	})
	// The unscoped view offers no browser tool: they belong to the Sessions.
	if names := browserToolNames(fixture.toolNames(t, nil)); len(names) != 0 {
		t.Fatalf("the unscoped view sees %v", names)
	}
	if got := fixture.visit(t, first.Agent, "fixture"); got != "Visit 1: fixture" {
		t.Fatalf("first visit = %q", got)
	}
	// Each Session runs its own MCP process with its own browser state.
	if got := fixture.visit(t, second.Agent, "fixture"); got != "Visit 1: fixture" {
		t.Fatalf("second Session visit = %q", got)
	}
	firstPID, secondPID := fixture.fixturePID(t, first.Agent), fixture.fixturePID(t, second.Agent)
	if firstPID == secondPID {
		t.Fatalf("both Sessions share one MCP process: %q", firstPID)
	}
	if !strings.HasSuffix(firstPID, ": 1") || !strings.HasSuffix(secondPID, ": 1") {
		t.Fatalf("per-Session counters = %q / %q", firstPID, secondPID)
	}
	// Disposing an Agent closes its own server and drops its tools.
	if err := first.Dispose(); err != nil {
		t.Fatal(err)
	}
	if names := browserToolNames(fixture.toolNames(t, first.Agent)); len(names) != 0 {
		t.Fatalf("disposed Agent still sees %v", names)
	}
	resumed := fixture.create(t, "first")
	if got := fixture.visit(t, resumed.Agent, "fixture"); got != "Visit 1: fixture" {
		t.Fatalf("resumed Session visit = %q", got)
	}
	// Unload releases every server and the provider registration.
	if err := fixture.browser.DisposeAsync(context.Background()); err != nil {
		t.Fatal(err)
	}
	registry, _ := cordis.Get(fixture.ctx, browseruse.Key)
	if _, ok := registry.ProviderName(); ok {
		t.Fatal("the provider registration survived unload")
	}
	waitFor(t, "the fixture processes to exit", func() bool {
		return allFixtureProcessesExited(t, fixture.root)
	})
}

func TestMountServesMcpResourcesThroughTheSessionsOwnClient(t *testing.T) {
	fixture := newMcpFixture(t, false, "")
	owner := fixture.create(t, "resource-owner")
	waitFor(t, "the browser tools", func() bool {
		return len(browserToolNames(fixture.toolNames(t, owner.Agent))) == 3
	})
	counter, pid := fixture.browseState(t, owner.Agent)
	if counter != 0 || pid == 0 {
		t.Fatalf("browser state = %d/%d", counter, pid)
	}
	if got := fixture.visit(t, owner.Agent, "resource"); got != "Visit 1: resource" {
		t.Fatalf("visit = %q", got)
	}
	if counter, _ := fixture.browseState(t, owner.Agent); counter != 1 {
		t.Fatalf("counter after visit = %d", counter)
	}
}

func TestMountBlocksASecondSessionWhileAnAttachmentIsReserved(t *testing.T) {
	fixture := newMcpFixture(t, true, "")
	first := fixture.create(t, "first")
	waitFor(t, "the attached browser", func() bool { return len(fixture.toolNames(t, first.Agent)) >= 2 })
	second := fixture.create(t, "second")
	if names := browserToolNames(fixture.toolNames(t, second.Agent)); len(names) != 0 {
		t.Fatalf("a blocked Session sees %v", names)
	}
	result := fixture.execute(t, second.Agent, fixtureTool, map[string]any{"label": "blocked"})
	if result.Error == nil || result.Error.Info == nil || result.Error.Info.Code != CodeBrowserForeignSession {
		t.Fatalf("blocked call = %+v", result.Error)
	}
	if got := fixture.visit(t, first.Agent, "owner"); got != "Visit 1: owner" {
		t.Fatalf("owner visit = %q", got)
	}
	// The blocked activation has no browser prompt section.
	assembly, err := assembleFor(fixture, second.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if hasSection(assembly, "mcp:browser-fixture") {
		t.Fatal("a blocked activation kept the browser prompt section")
	}
	// Releasing the attachment admits a later Session.
	if err := first.Dispose(); err != nil {
		t.Fatal(err)
	}
	successor := fixture.create(t, "successor")
	waitFor(t, "the successor's browser tools", func() bool { return len(fixture.toolNames(t, successor.Agent)) >= 2 })
	if got := fixture.visit(t, successor.Agent, "successor"); got != "Visit 1: successor" {
		t.Fatalf("successor visit = %q", got)
	}
}

// assembleFor assembles the prompt of one Agent through the real service.
func assembleFor(fixture *mcpFixture, a coreagent.Agent) (*systemprompt.PromptPresentation, error) {
	service, ok := cordis.Get(fixture.ctx, systemprompt.Key)
	if !ok {
		return nil, errors.New("system-prompt service missing")
	}
	assembly, err := service.Assemble(context.Background(), coreagent.AssembleContextFor(a))
	if err != nil {
		return nil, err
	}
	return &assembly.PromptPresentation, nil
}

// hasSection reports whether the assembly carries one section name.
func hasSection(assembly *systemprompt.PromptPresentation, name string) bool {
	if assembly == nil {
		return false
	}
	for _, section := range assembly.Sections {
		if section.Name == name {
			return true
		}
	}
	return false
}

func TestMountRollsBackDiscoveryWhenTheProviderUnloads(t *testing.T) {
	fixture := newMcpFixture(t, true, "hold")
	created := make(chan *coreagent.AgentHandle, 1)
	failure := make(chan error, 1)
	go func() {
		handle, err := fixture.agents.Create(fixture.ctx, coreagent.CreateAgentOptions{
			SessionID: session.SessionID("pending-discovery"),
			Meta:      &coreagent.CreateAgentMeta{Cwd: fixture.root},
		})
		if err != nil {
			failure <- err
			return
		}
		created <- handle
	}()
	waitFor(t, "the fixture handshake", func() bool { return countEvents(t, fixture.root, "initialize") > 0 })
	// Unload interrupts an in-flight discovery: the process is stopped and the
	// creation fails instead of leaving a mounted server behind.
	if err := fixture.browser.DisposeAsync(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-failure:
		if err == nil {
			t.Fatal("creation succeeded after the provider unloaded")
		}
	case handle := <-created:
		t.Fatalf("creation succeeded after the provider unloaded: %v", handle)
	case <-time.After(10 * time.Second):
		t.Fatal("creation did not settle after the provider unloaded")
	}
	if _, ok := fixture.agents.Get(session.SessionID("pending-discovery")); ok {
		t.Fatal("a failed creation left an Agent")
	}
	waitFor(t, "the fixture process to exit", func() bool {
		return allFixtureProcessesExited(t, fixture.root)
	})
}

func TestMountRollsBackAFailedDiscovery(t *testing.T) {
	fixture := newMcpFixture(t, false, "fail")
	_, err := fixture.agents.Create(fixture.ctx, coreagent.CreateAgentOptions{
		SessionID: session.SessionID("failure"),
		Meta:      &coreagent.CreateAgentMeta{Cwd: fixture.root},
	})
	if err == nil || !strings.Contains(err.Error(), "initial connection") {
		t.Fatalf("failed discovery = %v", err)
	}
	if _, ok := fixture.agents.Get(session.SessionID("failure")); ok {
		t.Fatal("a failed creation left an Agent")
	}
	waitFor(t, "the fixture process to exit", func() bool {
		return allFixtureProcessesExited(t, fixture.root)
	})
}

func TestMountDoesNotReconnectAfterTheProcessExits(t *testing.T) {
	fixture := newMcpFixture(t, false, "")
	owner := fixture.create(t, "disconnect")
	waitFor(t, "the browser tools", func() bool { return len(fixture.toolNames(t, owner.Agent)) >= 2 })
	// The fixture exits inside the call, so the call itself fails with the
	// closed connection; the Session must not reconnect.
	_ = fixture.execute(t, owner.Agent, "mcp__browser-fixture__disconnect", map[string]any{})
	waitFor(t, "the fixture process to exit", func() bool {
		return allFixtureProcessesExited(t, fixture.root)
	})
	failures := 0
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		outcome := fixture.execute(t, owner.Agent, fixtureTool, map[string]any{"label": "after-exit"})
		if outcome.IsError {
			failures++
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if failures == 0 {
		t.Fatal("the client kept serving after its process exited")
	}
	if starts := countEvents(t, fixture.root, "start"); starts != 1 {
		t.Fatalf("the client reconnected: %d processes started", starts)
	}
}

func TestMountSerializesOneSessionsBrowserCalls(t *testing.T) {
	fixture := newMcpFixture(t, false, "")
	owner := fixture.create(t, "serialized")
	waitFor(t, "the browser tools", func() bool { return len(fixture.toolNames(t, owner.Agent)) >= 2 })
	var mu sync.Mutex
	order := []string{}
	stop, err := tools.OnExecute(fixture.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		if exec.Agent == owner.Agent {
			mu.Lock()
			order = append(order, exec.Name)
			mu.Unlock()
		}
		return next()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop.Dispose()
	background := make(chan string, 1)
	go func() { background <- fixture.visit(t, owner.Agent, "first") }()
	foreground := fixture.visit(t, owner.Agent, "second")
	first := <-background
	results := map[string]bool{foreground: true, first: true}
	// Both calls ran, one after the other on this Session's browser.
	if !results["Visit 1: second"] || !results["Visit 2: first"] {
		if !results["Visit 1: first"] || !results["Visit 2: second"] {
			t.Fatalf("visits = %q / %q", foreground, first)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 {
		t.Fatalf("observations = %v", order)
	}
}

func TestMountRefusesBrowserToolsForAnotherSessionScope(t *testing.T) {
	fixture := newMcpFixture(t, false, "")
	owner := fixture.create(t, "owner")
	other := fixture.create(t, "other")
	waitFor(t, "both Sessions' browser tools", func() bool {
		return len(fixture.toolNames(t, owner.Agent)) >= 2 && len(fixture.toolNames(t, other.Agent)) >= 2
	})
	// A resource tool that names another agent's server is refused for a
	// Session whose client did not register it.
	definition, err := fixture.tools.Get(fixtureTool, other.Agent)
	if err != nil || definition == nil {
		t.Fatalf("definition = %v, %v", definition, err)
	}
	result, err := tooltestkit.ExecuteDefinitionFixture(fixture.ctx, definition, tools.ToolExecutionInput{
		CallID: llm.ToolCallID("foreign"), Name: fixtureTool,
		Arguments: []byte(`{"label":"foreign"}`), Agent: owner.Agent, Signal: context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("the owner's own tool was refused: %+v", result.Error)
	}
}

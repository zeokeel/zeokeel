// Go-only test harness: a root context with the session, system prompt, tool
// registry, and MCP packages mounted, plus helpers that drive one stdio fake
// server through the real client, bridge, and tool registry.

package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	mcpresources "github.com/zeokeel/zeokeel/packages/mcp/mcp-resources"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// env is one mounted composition.
type env struct {
	t      *testing.T
	root   cordis.Context
	tools  *tools.ToolsService
	prompt *systemprompt.SystemPrompt
}

// boot mounts the services an MCP client needs and returns the composition.
func boot(t *testing.T) *env {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	composition := &env{t: t, root: root}
	composition.tools, _ = cordis.Get(root, tools.Key)
	composition.prompt, _ = cordis.Get(root, systemprompt.Key)
	return composition
}

// withResources mounts the MCP resource runtime.
func (e *env) withResources() *env {
	mount(e.t, e.root, &mcpresources.Plugin{}, nil)
	return e
}

// mount activates one plugin and requires it to reach Active.
func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := mountErr(root, plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

func mountErr(root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	if m, ok := config.(map[string]any); ok && m == nil {
		config = nil
	}
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = fmt.Errorf("%s did not activate (%v)", plugin.Name(), fiber.State())
		}
	}
	return fiber, err
}

// fakeCommand returns the argv that re-executes this test binary as the fake
// server in the given mode.
func fakeCommand(mode string) (string, []string, map[string]string) {
	executable, err := os.Executable()
	if err != nil {
		executable = os.Args[0]
	}
	return executable, []string{"-test.run=TestFakeServerNeverRuns"}, map[string]string{
		"ZEOKEEL_FAKE_MCP":      "1",
		"ZEOKEEL_FAKE_MCP_MODE": mode,
	}
}

// stdioConfig builds one stdio server configuration for the fake server.
func stdioConfig(serverName, mode string, extra map[string]any) map[string]any {
	command, args, env := fakeCommand(mode)
	anyArgs := make([]any, len(args))
	for index, arg := range args {
		anyArgs[index] = arg
	}
	anyEnv := map[string]any{}
	for key, value := range env {
		anyEnv[key] = value
	}
	config := map[string]any{
		"transport":  "stdio",
		"serverName": serverName,
		"command":    command,
		"args":       anyArgs,
		"env":        anyEnv,
		"reconnect":  map[string]any{"initialDelayMs": 20, "maxDelayMs": 100, "maxAttempts": 3},
	}
	for key, value := range extra {
		config[key] = value
	}
	return config
}

// waitForConnected polls one status cell until it reports a terminal-ish state
// or the deadline elapses.
func waitForStatus(t *testing.T, cell McpConnectionStatusHandle, deadline time.Duration, accept func(McpConnectionStatus) bool) McpConnectionStatus {
	t.Helper()
	end := time.Now().Add(deadline)
	for time.Now().Before(end) {
		status := cell.Current()
		if accept(status) {
			return status
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("status %+v did not reach the expected state", cell.Current())
	return McpConnectionStatus{}
}

// waitConnected waits for one instance to report `connected`.
func waitConnected(t *testing.T, cell McpConnectionStatusHandle) McpConnectionStatus {
	t.Helper()
	return waitForStatus(t, cell, 15*time.Second, func(status McpConnectionStatus) bool {
		return status.State == StateConnected
	})
}

// toolNames lists the registered tool names visible to a scope.
func (e *env) toolNames() []string {
	definitions, err := e.tools.GetAll(nil)
	if err != nil {
		e.t.Fatalf("tools.GetAll: %v", err)
	}
	names := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		names = append(names, definition.Name)
	}
	return names
}

// callTool runs one tool through the real registry and returns its rendered
// text plus whether it failed.
func (e *env) callTool(name string, arguments map[string]any) (string, bool) {
	e.t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		e.t.Fatalf("marshal arguments: %v", err)
	}
	result, err := e.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock("call-1", name, string(encoded))},
		Signal: context.Background(),
	})
	if err != nil {
		e.t.Fatalf("tools.Execute: %v", err)
	}
	if len(result.Results) != 1 {
		e.t.Fatalf("expected one result, got %d", len(result.Results))
	}
	outcome := result.Results[0].Result
	text := strings.Builder{}
	for _, block := range outcome.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	return text.String(), outcome.IsError
}

// connectedEnv mounts one stdio fake server and waits for its tools.
func connectedEnv(t *testing.T, mode string, extra map[string]any) (*env, *McpStatusCell) {
	t.Helper()
	composition := boot(t)
	fiber := mount(t, composition.root, Plugin{}, stdioConfig("fake", mode, extra))
	fiberCtx, hasCtx := fiber.Context()
	if !hasCtx {
		t.Fatal("mounted fiber has no context")
	}
	cell, ok := ConnectionStatusIn(fiberCtx)
	if !ok {
		t.Fatal("no connection status cell")
	}
	status := waitConnected(t, cell)
	if status.ToolCount == 0 {
		t.Fatalf("connected without tools: %+v", status)
	}
	return composition, cell.(*McpStatusCell)
}

// waitUntil polls until predicate holds.
func waitUntil(t *testing.T, deadline time.Duration, predicate func() bool, what string) {
	t.Helper()
	end := time.Now().Add(deadline)
	for time.Now().Before(end) {
		if predicate() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestFakeServerNeverRuns is the -test.run target of the child process; the
// child is intercepted by TestMain before any test runs.
func TestFakeServerNeverRuns(t *testing.T) {}

var _ = coreagent.EventDisposed

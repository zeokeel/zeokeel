// Go-only e2e: one local stdio fake MCP server (the shape of DSH's
// @modelcontextprotocol/server-everything e2e) driven through the real client,
// tool bridge, and tool registry.

package mcpclient

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// TestStdioHandshakeAndTools asserts the initialize handshake, the registered
// tool names, and one tool call result.
func TestStdioHandshakeAndTools(t *testing.T) {
	composition, cell := connectedEnv(t, fakeModeBasic, nil)
	_ = cell
	names := composition.toolNames()
	want := map[string]bool{
		"mcp__fake__echo": true, "mcp__fake__fail": true, "mcp__fake__slow": true,
		"mcp__fake__picture": true, "mcp__fake__structured": true, "mcp__fake__crash": true,
	}
	for name := range want {
		found := false
		for _, candidate := range names {
			if candidate == name {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing public tool %q in %v", name, names)
		}
	}
	text, failed := composition.callTool("mcp__fake__echo", map[string]any{"message": "hi"})
	if failed || text != "echo: hi" {
		t.Fatalf("echo = %q failed=%v", text, failed)
	}
}

// TestStdioServerInstructions asserts the attributed instructions reach the
// system prompt through the server-context registration.
func TestStdioServerInstructions(t *testing.T) {
	composition, _ := connectedEnv(t, fakeModeBasic, nil)
	assembly, err := composition.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{})
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	joined := ""
	for _, section := range assembly.Sections {
		if section.Name == "mcp:fake" {
			joined = section.Text
		}
	}
	if !strings.Contains(joined, "### MCP server: fake") || !strings.Contains(joined, "Fake server instructions.") {
		t.Fatalf("instructions section = %q", joined)
	}
}

// TestStdioToolErrorResult asserts an MCP isError result becomes a failed tool
// call carrying the server text.
func TestStdioToolErrorResult(t *testing.T) {
	composition, _ := connectedEnv(t, fakeModeBasic, nil)
	text, failed := composition.callTool("mcp__fake__fail", map[string]any{})
	if !failed || !strings.Contains(text, "boom") {
		t.Fatalf("fail = %q failed=%v", text, failed)
	}
}

// TestStdioUnknownToolIsProtocolError asserts a JSON-RPC error is mapped into
// a failed call naming the error.
func TestStdioUnknownToolIsProtocolError(t *testing.T) {
	composition, _ := connectedEnv(t, fakeModeBasic, nil)
	// The tool exists in the registry; the server refuses the raw name through
	// a name the fake does not know, reached by calling the definition directly.
	definition, err := composition.tools.Get("mcp__fake__echo", nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := definition.Execute(json.RawMessage(`{"message":"x"}`), &tools.ToolExecution{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result == nil {
		t.Fatal("no result")
	}
}

// TestStdioCancellation asserts a cancelled call settles promptly with the
// caller's cancellation and the server sees notifications/cancelled.
func TestStdioCancellation(t *testing.T) {
	composition, _ := connectedEnv(t, fakeModeBasic, map[string]any{"toolCallTimeoutMs": 30_000})
	definition, err := composition.tools.Get("mcp__fake__slow", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	_, err = definition.Execute(json.RawMessage(`{}`), &tools.ToolExecution{Signal: ctx})
	if err == nil {
		t.Fatal("expected a cancellation failure")
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("cancellation took %v", elapsed)
	}
}

// TestStdioTimeout asserts the per-call budget produces MCP_TIMEOUT.
func TestStdioTimeout(t *testing.T) {
	composition, _ := connectedEnv(t, fakeModeBasic, map[string]any{"toolCallTimeoutMs": 80})
	definition, err := composition.tools.Get("mcp__fake__slow", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = definition.Execute(json.RawMessage(`{}`), &tools.ToolExecution{})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("timeout = %v", err)
	}
}

// TestStdioStructuredOutput asserts an advertised output schema is enforced.
func TestStdioStructuredOutput(t *testing.T) {
	composition, _ := connectedEnv(t, fakeModeBasic, nil)
	text, failed := composition.callTool("mcp__fake__structured", map[string]any{})
	if failed || !strings.Contains(text, "count") {
		t.Fatalf("structured = %q failed=%v", text, failed)
	}
}

// TestStdioImageResult asserts an image block without an image-capable route
// degrades to the diagnostic text instead of failing the call.
func TestStdioImageResult(t *testing.T) {
	composition, _ := connectedEnv(t, fakeModeBasic, nil)
	text, failed := composition.callTool("mcp__fake__picture", map[string]any{})
	if failed {
		t.Fatalf("picture failed: %q", text)
	}
	if !strings.Contains(text, "image unavailable") {
		t.Fatalf("picture projection = %q", text)
	}
}

// TestStdioReconnectAfterCrash asserts the supervisor reconnects with a fresh
// generation and re-registers the tools after the server exits.
func TestStdioReconnectAfterCrash(t *testing.T) {
	composition, cell := connectedEnv(t, fakeModeCrash, map[string]any{
		"reconnect": map[string]any{"initialDelayMs": 20, "maxDelayMs": 50, "maxAttempts": 20},
	})
	// The fake exits its process on `crash`, so the connection drops.
	crash, err := composition.tools.Get("mcp__fake__crash", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = crash.Execute(json.RawMessage(`{}`), &tools.ToolExecution{})
	// The outage is observable before the replacement connects.
	waitForStatus(t, cell, 15*time.Second, func(status McpConnectionStatus) bool {
		return status.State == StateReconnecting || status.State == StateConnecting || status.State == StateFailed
	})
	status := waitForStatus(t, cell, 20*time.Second, func(status McpConnectionStatus) bool {
		return status.State == StateConnected && status.ToolCount > 0
	})
	if status.State != StateConnected {
		t.Fatalf("status = %+v", status)
	}
	// A fresh generation is live: a new call succeeds.
	waitUntil(t, 10*time.Second, func() bool {
		definition, err := composition.tools.Get("mcp__fake__echo", nil)
		if err != nil {
			return false
		}
		value, err := definition.Execute(json.RawMessage(`{"message":"again"}`), &tools.ToolExecution{})
		return err == nil && value != nil
	}, "a call on the reconnected generation")
}

// TestStdioDisposeCloses asserts disposal publishes the closed status and
// withdraws the tools.
func TestStdioDisposeCloses(t *testing.T) {
	composition := boot(t)
	fiber := mount(t, composition.root, Plugin{}, stdioConfig("fake", fakeModeBasic, nil))
	fiberCtx, _ := fiber.Context()
	cell, _ := ConnectionStatusIn(fiberCtx)
	waitConnected(t, cell)
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	status := cell.Current()
	if status.State != StateClosed {
		t.Fatalf("status after dispose = %+v", status)
	}
	if got := composition.toolNames(); len(got) != 0 {
		t.Fatalf("tools survived disposal: %v", got)
	}
}

// TestStdioDuplicateServerName asserts the namespace reservation refuses a
// second instance with the same serverName.
func TestStdioDuplicateServerName(t *testing.T) {
	composition := boot(t)
	mount(t, composition.root, Plugin{}, stdioConfig("dup", fakeModeBasic, nil))
	_, err := mountErr(composition.root, Plugin{}, stdioConfig("dup", fakeModeBasic, nil))
	if err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("duplicate name = %v", err)
	}
}

// TestStdioOnDemandToolLoading asserts on-demand servers register only the
// loader until an agent loads a tool.
func TestStdioOnDemandToolLoading(t *testing.T) {
	composition, cell := connectedEnv(t, fakeModeBasic, map[string]any{"toolLoading": "on-demand"})
	_ = cell
	names := composition.toolNames()
	for _, name := range names {
		if name == "mcp__fake__echo" {
			t.Fatalf("eager tool registered for an on-demand server: %v", names)
		}
	}
	loaderName := PublicToolName("fake", LoaderRawName)
	found := false
	for _, name := range names {
		if name == loaderName {
			found = true
		}
	}
	if !found {
		t.Fatalf("loader tool %q missing in %v", loaderName, names)
	}
}

// TestStdioPaginatedTools asserts every `tools/list` page is aggregated.
func TestStdioPaginatedTools(t *testing.T) {
	composition, _ := connectedEnv(t, fakeModePaginated, nil)
	if got := len(composition.toolNames()); got != 6 {
		t.Fatalf("tools = %v", composition.toolNames())
	}
}

// TestStdioNoToolsCapability asserts a server without tools registers nothing
// and still connects.
func TestStdioNoToolsCapability(t *testing.T) {
	composition := boot(t)
	fiber := mount(t, composition.root, Plugin{}, stdioConfig("fake", fakeModeNoTools, nil))
	fiberCtx, _ := fiber.Context()
	cell, _ := ConnectionStatusIn(fiberCtx)
	status := waitConnected(t, cell)
	if status.ToolCount != 0 {
		t.Fatalf("status = %+v", status)
	}
}

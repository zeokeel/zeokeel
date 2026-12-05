// Port of DSH
// packages/experimental/browser-use-playwright-mcp/tests/provider.spec.ts: the
// pinned server's argv, the scrubbed environment, and the attachment/launch
// selection. The DSH spec mocks `mountSessionMcp`; Go cannot replace a package
// function, so the argv is asserted directly and the mount contract is covered
// by packages/experimental/browser-use-runtime.

package browseruseplaywrightmcp

import (
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/browsermcp"
	browseruseruntime "github.com/zeokeel/zeokeel/packages/experimental/browser-use-runtime"
)

func TestLaunchUsesIsolatedChromiumAndScrubsUpstreamEnvironment(t *testing.T) {
	config := Config{Mode: browseruseruntime.ModeLaunch, Headless: true, ExecutablePath: "/custom/chromium", ToolCallTimeoutMs: float64Pointer(123)}
	if got, want := UpstreamArgs(config), []string{"--browser", "chromium", "--isolated", "--headless", "--executable-path", "/custom/chromium"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("launch args = %v, want %v", got, want)
	}
	// Upstream environment options are blanked, so they cannot replace the
	// configured mode or import an unrelated profile.
	scrubbed := ScrubEnvironment([]string{
		"PLAYWRIGHT_MCP_CDP_ENDPOINT=http://invalid.example:1",
		"playwright_mcp_browser=firefox",
		"PATH=/usr/bin",
	})
	if len(scrubbed) != 2 || scrubbed["PLAYWRIGHT_MCP_CDP_ENDPOINT"] != "" || scrubbed["playwright_mcp_browser"] != "" {
		t.Fatalf("scrubbed environment = %v", scrubbed)
	}
	if _, ok := scrubbed["PATH"]; ok {
		t.Fatal("an unrelated environment variable was touched")
	}
	if BrowserMcpName != "playwright-mcp" {
		t.Fatalf("server name = %q", BrowserMcpName)
	}
}

func TestHeadedLaunchAndAttachShapes(t *testing.T) {
	config := Config{Mode: browseruseruntime.ModeLaunch}
	if got, want := UpstreamArgs(config), []string{"--browser", "chromium", "--isolated"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("headed launch args = %v, want %v", got, want)
	}
	config = Config{Mode: browseruseruntime.ModeAttach, Endpoint: "http://127.0.0.1:9222"}
	if got, want := UpstreamArgs(config), []string{"--browser", "chromium", "--cdp-endpoint", "http://127.0.0.1:9222"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("attach args = %v, want %v", got, want)
	}
}

func TestMalformedEndpointsAreRefusedBeforeMounting(t *testing.T) {
	err := Apply(cordis.Root(), Config{Mode: browseruseruntime.ModeAttach, Endpoint: "http://localhost:bad/path"})
	if err == nil || !strings.Contains(err.Error(), "browser endpoint") {
		t.Fatalf("endpoint rejection = %v", err)
	}
}

func TestPlaywrightFallsBackToTheBuiltinServer(t *testing.T) {
	config := Config{Mode: browseruseruntime.ModeLaunch, Headless: true}
	launcher, err := browsermcp.Resolve(browsermcp.KindPlaywright, browsermcp.DialectPlaywright, UpstreamArgs(config), map[string]string{
		browsermcp.EnvModules: "/nonexistent/node_modules",
		browsermcp.EnvNode:    "definitely-not-node",
	})
	if err != nil {
		t.Fatal(err)
	}
	if launcher.Backend != browsermcp.BackendBuiltin {
		t.Fatalf("launcher = %+v", launcher)
	}
	joined := strings.Join(launcher.Args, " ")
	if !strings.Contains(joined, "--dialect "+string(browsermcp.DialectPlaywright)) || !strings.Contains(joined, "--isolated") {
		t.Fatalf("builtin argv = %v", launcher.Args)
	}
}

func float64Pointer(value float64) *float64 { return &value }

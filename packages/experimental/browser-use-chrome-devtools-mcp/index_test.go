// Port of DSH
// packages/experimental/browser-use-chrome-devtools-mcp/tests/provider.spec.ts:
// the pinned server's argv and the attachment/launch selection. The DSH spec
// mocks `mountSessionMcp`; Go cannot replace a package function, so the argv is
// asserted directly and the mount contract is covered by
// packages/experimental/browser-use-runtime.

package browserusechromedevtoolsmcp

import (
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/browsermcp"
	browseruseruntime "github.com/zeokeel/zeokeel/packages/experimental/browser-use-runtime"
)

func launchConfig() Config {
	return Config{Mode: browseruseruntime.ModeLaunch, Headless: true}
}

func TestLaunchSelectsIsolatedHeadedOrHeadlessChromium(t *testing.T) {
	config := launchConfig()
	config.ExecutablePath = "/custom/chrome"
	config.ToolCallTimeoutMs = float64Pointer(456)
	if got, want := UpstreamArgs(config), []string{"--no-usage-statistics", "--isolated", "--headless=true", "--executable-path", "/custom/chrome"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("launch args = %v, want %v", got, want)
	}
	config = launchConfig()
	config.Headless = false
	if got, want := UpstreamArgs(config), []string{"--no-usage-statistics", "--isolated", "--headless=false"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("headed launch args = %v, want %v", got, want)
	}
	// The provider identity and namespace are DSH's.
	if BrowserMcpName != "chrome-devtools-mcp" {
		t.Fatalf("server name = %q", BrowserMcpName)
	}
	if !reflect.DeepEqual(Inject, []string{"browserUse", "agents", "tools", "systemPrompt", "workingDirectory"}) {
		t.Fatalf("inject = %v", Inject)
	}
}

func TestAttachSelectsTheEndpointFlagAndRefusesTrailingGarbage(t *testing.T) {
	for _, testCase := range []struct{ endpoint, flag string }{
		{"http://127.0.0.1:9222", "--browser-url"},
		{"wss://browser.example/devtools/browser/id", "--ws-endpoint"},
	} {
		config := Config{Mode: browseruseruntime.ModeAttach, Endpoint: testCase.endpoint}
		if got, want := UpstreamArgs(config), []string{"--no-usage-statistics", testCase.flag, testCase.endpoint}; !reflect.DeepEqual(got, want) {
			t.Fatalf("attach args for %s = %v, want %v", testCase.endpoint, got, want)
		}
	}
	// The rejection happens before any browser resource is reserved.
	err := Apply(cordis.Root(), Config{Mode: browseruseruntime.ModeAttach, Endpoint: "http://localhost trailing-junk"})
	if err == nil || !strings.Contains(err.Error(), "browser endpoint") {
		t.Fatalf("endpoint rejection = %v", err)
	}
}

func TestLauncherSelectionPrefersConfigurationThenTheBuiltinServer(t *testing.T) {
	config := launchConfig()
	launcher, err := browsermcp.Resolve(browsermcp.KindChromeDevTools, browsermcp.DialectChromeDevTools, UpstreamArgs(config), map[string]string{
		browsermcp.EnvCommand: "/opt/mcp/chrome-devtools-mcp",
		browsermcp.EnvEntry:   "/opt/mcp/server.js",
	})
	if err != nil {
		t.Fatal(err)
	}
	if launcher.Backend != browsermcp.BackendConfigured || launcher.Command != "/opt/mcp/chrome-devtools-mcp" {
		t.Fatalf("launcher = %+v", launcher)
	}
	if launcher.Args[0] != "/opt/mcp/server.js" || launcher.Args[1] != "--no-usage-statistics" {
		t.Fatalf("launcher args = %v", launcher.Args)
	}
	builtin, err := browsermcp.Resolve(browsermcp.KindChromeDevTools, browsermcp.DialectChromeDevTools, UpstreamArgs(config), map[string]string{
		browsermcp.EnvModules: "/nonexistent/node_modules",
		browsermcp.EnvNode:    "definitely-not-node",
	})
	if err != nil {
		t.Fatal(err)
	}
	if builtin.Backend != browsermcp.BackendBuiltin {
		t.Fatalf("builtin = %+v", builtin)
	}
	joined := strings.Join(builtin.Args, " ")
	if !strings.Contains(joined, browsermcp.Subcommand) || !strings.Contains(joined, "--isolated") {
		t.Fatalf("builtin argv = %v", builtin.Args)
	}
}

func float64Pointer(value float64) *float64 { return &value }

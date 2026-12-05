// Port of DSH packages/experimental/browser-use-chrome-devtools-mcp/src/index.ts:
// Chromium inspection and automation through the pinned Chrome DevTools MCP
// server.
//
// Deviation (PARITY.md `## 偏差`): DSH resolves the pinned npm entry with
// `import.meta.resolve(...)` and runs it with `process.execPath`. Go has no
// in-memory module resolver, so `internal/browsermcp` decides the launcher:
// an explicitly configured command, else Node plus the locally installed
// pinned entry, else the built-in Go browser MCP server (`__browser-mcp`).

package browserusechromedevtoolsmcp

import (
	"strconv"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/browsermcp"
	browseruseruntime "github.com/zeokeel/zeokeel/packages/experimental/browser-use-runtime"
)

// Name is the Cordis identity for the Chrome DevTools MCP browser provider
// (DSH `export const name`).
const Name = "experimental-browser-use-chrome-devtools-mcp"

// BrowserMcpName is the MCP server name and tool namespace (DSH
// `mountSessionMcp({ name: 'chrome-devtools-mcp' })`).
const BrowserMcpName = "chrome-devtools-mcp"

// WebSocketEndpointPattern matches DSH's `/^wss?:/u` endpoint test.
var WebSocketEndpointPattern = browsermcp.WebSocketEndpoint

// Services required for scoped MCP startup and prompt readiness checks (DSH
// `export const inject`).
var Inject = browseruseruntime.InjectNames()

// Config is the fixed Chromium launch or existing-browser attachment settings.
type Config = browseruseruntime.BrowserMcpConfig

// ConfigSchema validates the launch or attachment configuration before
// activation.
var ConfigSchema = browseruseruntime.ConfigSchema

// Plugin is the Loader row (`@deepseek-ai/dsh-experimental-browser-use-chrome-devtools-mcp`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.PluginInjector.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := browseruseruntime.ParseBrowserMcpConfig(value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// UpstreamArgs builds the argv DSH passes to the pinned server (without the
// script path, which the launcher supplies).
func UpstreamArgs(config Config) []string {
	args := []string{"--no-usage-statistics"}
	if config.Mode == browseruseruntime.ModeAttach {
		if WebSocketEndpointPattern(config.Endpoint) {
			args = append(args, "--ws-endpoint", config.Endpoint)
		} else {
			args = append(args, "--browser-url", config.Endpoint)
		}
		return args
	}
	args = append(args, "--isolated", "--headless="+strconv.FormatBool(config.Headless))
	if config.ExecutablePath != "" {
		args = append(args, "--executable-path", config.ExecutablePath)
	}
	return args
}

// Apply exposes the Chrome DevTools upstream catalog through one MCP process
// per live Session. Attached browsers remain externally owned.
func Apply(ctx cordis.Context, config Config) error {
	if err := browseruseruntime.ValidateBrowserMcpConfig(config); err != nil {
		return err
	}
	launcher, err := browsermcp.Resolve(browsermcp.KindChromeDevTools, browsermcp.DialectChromeDevTools, UpstreamArgs(config), nil)
	if err != nil {
		return err
	}
	return browseruseruntime.MountSessionMcp(ctx, browseruseruntime.SessionMcpOptions{
		Name:              BrowserMcpName,
		Exclusive:         config.Mode == browseruseruntime.ModeAttach,
		Command:           launcher.Command,
		Args:              launcher.Args,
		Env:               launcher.Env,
		ToolCallTimeoutMs: config.ToolCallTimeoutMs,
	})
}

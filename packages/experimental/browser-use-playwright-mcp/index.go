// Port of DSH packages/experimental/browser-use-playwright-mcp/src/index.ts:
// Chromium browser tools from the pinned Playwright MCP server.
//
// Deviation (PARITY.md `## 偏差`): DSH resolves `@playwright/mcp`'s `cli.js`
// with `import.meta.resolve` and runs it with `process.execPath`. Go has no
// in-memory module resolver, so `internal/browsermcp` decides the launcher: an
// explicitly configured command, else Node plus the locally installed pinned
// package, else the built-in Go browser MCP server (`__browser-mcp`).

package browseruseplaywrightmcp

import (
	"os"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/browsermcp"
	browseruseruntime "github.com/zeokeel/zeokeel/packages/experimental/browser-use-runtime"
)

// Name is the Cordis identity for the Playwright MCP browser provider (DSH
// `export const name`).
const Name = "experimental-browser-use-playwright-mcp"

// BrowserMcpName is the MCP server name and tool namespace (DSH
// `mountSessionMcp({ name: 'playwright-mcp' })`).
const BrowserMcpName = "playwright-mcp"

// PlaywrightEnvironmentPrefix is the upstream environment namespace DSH
// blanks out.
const PlaywrightEnvironmentPrefix = "PLAYWRIGHT_MCP_"

// Services required for scoped MCP startup and prompt readiness checks (DSH
// `export const inject`).
var Inject = browseruseruntime.InjectNames()

// Config is the fixed Chromium launch or existing-browser attachment settings.
type Config = browseruseruntime.BrowserMcpConfig

// ConfigSchema validates the launch or attachment configuration before
// activation.
var ConfigSchema = browseruseruntime.ConfigSchema

// Plugin is the Loader row (`@deepseek-ai/dsh-experimental-browser-use-playwright-mcp`).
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

// ScrubEnvironment blanks every inherited `PLAYWRIGHT_MCP_*` variable:
// upstream environment options can otherwise replace the configured browser
// mode or import an unrelated profile, and empty values mean absent to its
// parser.
func ScrubEnvironment(environ []string) map[string]string {
	scrubbed := map[string]string{}
	for _, entry := range environ {
		equals := strings.Index(entry, "=")
		key := entry
		if equals >= 0 {
			key = entry[:equals]
		}
		if strings.HasPrefix(strings.ToUpper(key), PlaywrightEnvironmentPrefix) {
			scrubbed[key] = ""
		}
	}
	return scrubbed
}

// UpstreamArgs builds the argv DSH passes to the pinned server (without the
// script path, which the launcher supplies).
func UpstreamArgs(config Config) []string {
	args := []string{"--browser", "chromium"}
	if config.Mode == browseruseruntime.ModeAttach {
		return append(args, "--cdp-endpoint", config.Endpoint)
	}
	args = append(args, "--isolated")
	if config.Headless {
		args = append(args, "--headless")
	}
	if config.ExecutablePath != "" {
		args = append(args, "--executable-path", config.ExecutablePath)
	}
	return args
}

// Apply exposes Playwright's upstream tools in each live Session's scope. The
// pinned npm server runs under the current Node executable; browser state is
// not persisted by DSH.
func Apply(ctx cordis.Context, config Config) error {
	if err := browseruseruntime.ValidateBrowserMcpConfig(config); err != nil {
		return err
	}
	env := ScrubEnvironment(os.Environ())
	launcher, err := browsermcp.Resolve(browsermcp.KindPlaywright, browsermcp.DialectPlaywright, UpstreamArgs(config), env)
	if err != nil {
		return err
	}
	for key, value := range env {
		if launcher.Env == nil {
			launcher.Env = map[string]string{}
		}
		launcher.Env[key] = value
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

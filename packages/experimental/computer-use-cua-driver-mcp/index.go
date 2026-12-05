// Port of DSH packages/experimental/computer-use-cua-driver-mcp/src/index.ts:
// exclusive computer use through an installed Cua Driver MCP executable.
//
// Go translation notes (also in PARITY.md):
//   - DSH's one generator effect (reservation → child → `yield child.dispose`)
//     is the kernel's reverse-order effect stack: the reservation effect is
//     registered first and the MCP child last, so disposal disposes the child
//     (tools removed, connection closed) before the reservation is released.
//   - `await child.await()` is `Fiber.AwaitSettled()`; the kernel swallows a
//     child activation error in `ctx.Plugin`, so the error is read back from the
//     settled fiber.
//   - The Go MCP client mounts through its own plugin (`mcpclient.Plugin`) with a
//     resolved stdio configuration, exactly like `ctx.plugin(McpClient, connection)`.

package computerusecuadrivermcp

import (
	"fmt"
	"os"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	"github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin identity for the installed Cua Driver provider.
const Name = "experimental-computer-use-cua-driver-mcp"

// Inject lists the shared reservation and tool registry that must exist before
// connection (DSH `inject`).
var Inject = []string{computeruse.ServiceName, "tools"}

// ProviderName is the computer-use registration this provider occupies.
const ProviderName = "cua-driver-mcp"

// ServerName is the MCP server name; every public tool becomes
// `mcp__cua-driver-mcp__<rawName>`.
const ServerName = "cua-driver-mcp"

// DefaultCommand is the executable found on PATH when none is configured.
const DefaultCommand = "cua-driver"

// DefaultArgs are the arguments DSH passes without a shell.
var DefaultArgs = []string{"mcp"}

// ReconnectConfig is the optional reconnection override (DSH
// `McpClient.ReconnectConfig` as a partial object).
type ReconnectConfig struct {
	Enabled        *bool    `json:"enabled"`
	InitialDelayMs *float64 `json:"initialDelayMs"`
	MaxDelayMs     *float64 `json:"maxDelayMs"`
	MaxAttempts    *float64 `json:"maxAttempts"`
}

// Config is the installed executable and MCP connection override
// (DSH `Config`; a partial object whose resolved form fills `command` and
// `args` defaults).
type Config struct {
	// Command is the executable path or PATH command.
	Command string `json:"command"`
	// Args are passed without a shell.
	Args []string `json:"args"`
	// ToolCallTimeoutMs overrides the MCP client's per-call budget when set.
	ToolCallTimeoutMs *float64 `json:"toolCallTimeoutMs,omitempty"`
	// Reconnect overrides the MCP client's reconnection policy when set.
	Reconnect *ReconnectConfig `json:"reconnect,omitempty"`
}

// ReconnectSchema is the reconnection override section: every field is
// optional and unset fields fall back to the MCP client's defaults.
var ReconnectSchema = schemastery.Object(
	schemastery.Field("enabled", schemastery.Boolean()),
	schemastery.Field("initialDelayMs", schemastery.Number().Min(1)),
	schemastery.Field("maxDelayMs", schemastery.Number().Min(1)),
	schemastery.Field("maxAttempts", schemastery.Number().Min(1).Step(1)),
)

// ConfigSchema is DSH's `Config` schema: it validates executable options and
// leaves connection defaults to the MCP client.
var ConfigSchema = schemastery.Object(
	// DSH `z.string().pattern(/[^\s]/u)`: at least one non-whitespace character.
	schemastery.Field("command", schemastery.String().Pattern(`[^\s]`, "u").Default(DefaultCommand)),
	schemastery.Field("args", schemastery.Array(schemastery.String()).Default([]any{"mcp"})),
	schemastery.Field("toolCallTimeoutMs", schemastery.Number().Min(1)),
	schemastery.Field("reconnect", ReconnectSchema),
)

// ParseConfig validates one resolved configuration through the DSH schema and
// reports the resolved value (defaults filled).
func ParseConfig(value cordis.Value) (Config, error) {
	var config Config
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return config, err
	}
	if err := schemastery.Decode(validated, &config); err != nil {
		return config, err
	}
	if config.Command == "" {
		config.Command = DefaultCommand
	}
	if config.Args == nil {
		config.Args = append([]string(nil), DefaultArgs...)
	}
	return config, nil
}

// connection is the MCP client configuration DSH builds from the resolved
// provider config: stdio transport, the fixed server name, startup failures
// propagated as activation failures.
//
// The environment is passed through explicitly: DSH's MCP SDK inherits the host
// process environment for a stdio child, while this port's stdio transport
// spawns with exactly the configured environment (see PARITY §偏差 1).
func connection(config Config) map[string]any {
	value := map[string]any{
		"transport":          mcpclient.TransportStdio,
		"serverName":         ServerName,
		"command":            config.Command,
		"args":               append([]any{}, stringsToAny(config.Args)...),
		"env":                environ(),
		"failOnStartupError": true,
	}
	if config.ToolCallTimeoutMs != nil {
		value["toolCallTimeoutMs"] = *config.ToolCallTimeoutMs
	}
	if config.Reconnect != nil {
		reconnect := map[string]any{}
		if config.Reconnect.Enabled != nil {
			reconnect["enabled"] = *config.Reconnect.Enabled
		}
		if config.Reconnect.InitialDelayMs != nil {
			reconnect["initialDelayMs"] = *config.Reconnect.InitialDelayMs
		}
		if config.Reconnect.MaxDelayMs != nil {
			reconnect["maxDelayMs"] = *config.Reconnect.MaxDelayMs
		}
		if config.Reconnect.MaxAttempts != nil {
			reconnect["maxAttempts"] = *config.Reconnect.MaxAttempts
		}
		value["reconnect"] = reconnect
	}
	return value
}

// environ renders the host environment the child inherits.
func environ() map[string]any {
	values := map[string]any{}
	for _, entry := range os.Environ() {
		name, value, found := strings.Cut(entry, "=")
		if !found || name == "" {
			continue
		}
		values[name] = value
	}
	return values
}

// stringsToAny widens the argument list to the JSON-shaped value the MCP
// client's schema validates.
func stringsToAny(values []string) []any {
	widened := make([]any, len(values))
	for index, value := range values {
		widened[index] = value
	}
	return widened
}

// Plugin is the Loader row
// `@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInjector.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate reserves computer use and activates the installed Cua Driver's MCP
// tools. Initial connection or discovery failure rejects activation and rolls
// back both the reservation and the child. Disposal keeps the reservation until
// the MCP child has finished teardown.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	registry, ok := cordis.Get(ctx, computeruse.Key)
	if !ok {
		return fmt.Errorf("%s: the computerUse service is unavailable", Name)
	}
	if _, err := registry.Register(ctx, computeruse.NewComputerUseProviderName(ProviderName)); err != nil {
		return err
	}
	child, err := ctx.Plugin(mcpclient.Plugin{}, connection(config))
	if err != nil {
		return err
	}
	return child.AwaitSettled()
}

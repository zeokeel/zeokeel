// Port of DSH packages/mcp/mcp-manager/src/entry.ts: the fields of one managed
// server and the schema that resolves their defaults.

package mcpmanager

import (
	"github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// DefaultStartupTimeoutMs is the manager's per-attempt startup budget.
const DefaultStartupTimeoutMs = 30_000

// McpManagedServerEntry is one managed server entry. Deliberately flat rather
// than a per-transport union: write-time validation owns the per-transport
// field rules, and its refusals name the offending field.
type McpManagedServerEntry struct {
	OAuth             map[string]any             `json:"oauth,omitempty"`
	Transport         string                     `json:"transport"`
	Command           string                     `json:"command"`
	Args              []string                   `json:"args"`
	Env               map[string]string          `json:"env"`
	Cwd               string                     `json:"cwd"`
	URL               string                     `json:"url"`
	Headers           map[string]string          `json:"headers"`
	Enabled           bool                       `json:"enabled"`
	ToolCallTimeoutMs *float64                   `json:"toolCallTimeoutMs,omitempty"`
	StartupTimeoutMs  float64                    `json:"startupTimeoutMs"`
	CloseTimeoutMs    *float64                   `json:"closeTimeoutMs,omitempty"`
	Reconnect         *mcpclient.ReconnectConfig `json:"reconnect,omitempty"`
	ToolLoading       string                     `json:"toolLoading"`
}

// ServerEntrySchema is the schema of McpManagedServerEntry. `oauth` and
// `reconnect` pass through unresolved: the MCP client host owns their fields,
// defaults, and bounds.
var ServerEntrySchema = schemastery.Object(
	schemastery.Field("oauth", schemastery.Any()),
	// DSH `z.union(['stdio', 'streamable-http']).required()`: Schema.from marks
	// every literal arm required as well.
	schemastery.Field("transport", schemastery.Union(
		schemastery.Const("stdio").Required(), schemastery.Const("streamable-http").Required()).Required()),
	schemastery.Field("command", schemastery.String().Default("")),
	// DSH `z.array(String)` resolves the constructor through Schema.from, which
	// marks the element schema required (schemastery index.ts `case String`).
	schemastery.Field("args", schemastery.Array(schemastery.String().Required()).Default([]any{})),
	schemastery.Field("env", schemastery.Dict(schemastery.String().Required()).Default(map[string]any{})),
	schemastery.Field("cwd", schemastery.String().Default("")),
	schemastery.Field("url", schemastery.String().Default("")),
	schemastery.Field("headers", schemastery.Dict(schemastery.String().Required()).Default(map[string]any{})),
	schemastery.Field("enabled", schemastery.Boolean().Default(true)),
	schemastery.Field("toolCallTimeoutMs", schemastery.Number()),
	schemastery.Field("startupTimeoutMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs).Default(DefaultStartupTimeoutMs)),
	schemastery.Field("closeTimeoutMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs)),
	schemastery.Field("reconnect", schemastery.Any()),
	schemastery.Field("toolLoading", schemastery.Union(
		schemastery.Const("eager").Required(), schemastery.Const("on-demand").Required()).Default("eager")),
)

// ParseServerEntry validates one entry and resolves its defaults.
func ParseServerEntry(value any) (McpManagedServerEntry, error) {
	var entry McpManagedServerEntry
	if err := parseWithSchema(ServerEntrySchema, value, &entry); err != nil {
		return entry, err
	}
	if entry.Args == nil {
		entry.Args = []string{}
	}
	if entry.Env == nil {
		entry.Env = map[string]string{}
	}
	if entry.Headers == nil {
		entry.Headers = map[string]string{}
	}
	return entry, nil
}

// parseWithSchema validates raw value through schema and decodes it.
func parseWithSchema(schema *schemastery.Schema, value any, out any) error {
	validated, err := schema.Validate(value)
	if err != nil {
		return err
	}
	return schemastery.Decode(validated, out)
}

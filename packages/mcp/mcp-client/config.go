// Port of DSH packages/mcp/mcp-client/src/config.ts and the Config union of
// src/index.ts.
//
// One resolved configuration carries both transports' fields; the schema is
// still the DSH union (StdioSchema | StreamableHttpSchema), so the wire shape,
// defaults, and field-level refusals match. Go has no discriminated union, so
// the resolved value is a single struct discriminated by Transport.

package mcpclient

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Transport identifiers.
const (
	TransportStdio = "stdio"
	TransportHTTP  = "streamable-http"
)

// Tool-loading modes.
const (
	ToolLoadingEager    = "eager"
	ToolLoadingOnDemand = "on-demand"
)

// Default timeouts (ms).
const (
	// DefaultToolCallTimeoutMs is the default per-call budget.
	DefaultToolCallTimeoutMs = 60_000
	// DefaultCloseTimeoutMs is the default closure/cleanup budget.
	DefaultCloseTimeoutMs = 5_000
	// DefaultCatalogDescriptionMaxLength caps one on-demand summary.
	DefaultCatalogDescriptionMaxLength = 160
	// DefaultMaxInstructionBytes caps attributed server instructions.
	DefaultMaxInstructionBytes = 32_768
)

// ServerNamePattern is the valid `serverName`, kept below the public
// tool-name budget.
var ServerNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// ReconnectConfig is the automatic reconnect policy of one connection.
type ReconnectConfig struct {
	Enabled        *bool    `json:"enabled,omitempty"`
	InitialDelayMs *float64 `json:"initialDelayMs,omitempty"`
	MaxDelayMs     *float64 `json:"maxDelayMs,omitempty"`
	MaxAttempts    *float64 `json:"maxAttempts,omitempty"`
}

// Default reconnect values shared by the Config schema and
// ResolveReconnectPolicy.
const (
	DefaultReconnectInitialDelayMs = 500
	DefaultReconnectMaxDelayMs     = 30_000
	DefaultReconnectMaxAttempts    = 10
)

// ReconnectSchema is the reconnect-policy section schema shared by both
// transports.
var ReconnectSchema = schemastery.Object(
	schemastery.Field("enabled", schemastery.Boolean().Default(true)),
	schemastery.Field("initialDelayMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs).Default(DefaultReconnectInitialDelayMs)),
	schemastery.Field("maxDelayMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs).Default(DefaultReconnectMaxDelayMs)),
	schemastery.Field("maxAttempts", schemastery.Number().Step(1).Min(1).Default(DefaultReconnectMaxAttempts)),
)

// StdioSchema is the schema of a stdio server configuration.
var StdioSchema = schemastery.Object(
	schemastery.Field("transport", schemastery.Const(TransportStdio)),
	schemastery.Field("serverName", schemastery.String().Required().Pattern(ServerNamePattern.String())),
	schemastery.Field("command", schemastery.String().Required()),
	schemastery.Field("args", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("env", schemastery.Dict(schemastery.String()).Default(map[string]any{})),
	schemastery.Field("cwd", schemastery.String().Default("")),
	schemastery.Field("toolCallTimeoutMs", schemastery.Number().Default(DefaultToolCallTimeoutMs)),
	schemastery.Field("startupTimeoutMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs)),
	schemastery.Field("closeTimeoutMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs).Default(DefaultCloseTimeoutMs)),
	schemastery.Field("expandTemplates", schemastery.Boolean().Default(false)),
	schemastery.Field("failOnStartupError", schemastery.Boolean().Default(false)),
	schemastery.Field("maxInstructionBytes", schemastery.Number().Step(1).Min(1).Default(DefaultMaxInstructionBytes)),
	schemastery.Field("reconnect", ReconnectSchema),
	schemastery.Field("toolLoading", schemastery.Union(TransportEagerChoice, TransportOnDemandChoice).Default(ToolLoadingEager)),
	schemastery.Field("catalogDescriptionMaxLength", schemastery.Natural().Min(4).Default(DefaultCatalogDescriptionMaxLength)),
)

// TransportEagerChoice / TransportOnDemandChoice are the toolLoading literals.
var (
	TransportEagerChoice    = schemastery.Const(ToolLoadingEager)
	TransportOnDemandChoice = schemastery.Const(ToolLoadingOnDemand)
)

// StreamableHTTPSchema is the schema of a Streamable HTTP server
// configuration.
var StreamableHTTPSchema = schemastery.Object(
	schemastery.Field("transport", schemastery.Const(TransportHTTP)),
	schemastery.Field("oauth", schemastery.Union(schemastery.Const(nil), OAuthSchema)),
	schemastery.Field("serverName", schemastery.String().Required().Pattern(ServerNamePattern.String())),
	schemastery.Field("url", schemastery.String().Required()),
	schemastery.Field("headers", schemastery.Dict(schemastery.String()).Default(map[string]any{})),
	schemastery.Field("toolCallTimeoutMs", schemastery.Number().Default(DefaultToolCallTimeoutMs)),
	schemastery.Field("startupTimeoutMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs)),
	schemastery.Field("closeTimeoutMs", schemastery.Number().Min(1).Max(timeout.MaxTimerDelayMs).Default(DefaultCloseTimeoutMs)),
	schemastery.Field("expandTemplates", schemastery.Boolean().Default(false)),
	schemastery.Field("failOnStartupError", schemastery.Boolean().Default(false)),
	schemastery.Field("maxInstructionBytes", schemastery.Number().Step(1).Min(1).Default(DefaultMaxInstructionBytes)),
	schemastery.Field("reconnect", ReconnectSchema),
	schemastery.Field("toolLoading", schemastery.Union(TransportEagerChoice, TransportOnDemandChoice).Default(ToolLoadingEager)),
	schemastery.Field("catalogDescriptionMaxLength", schemastery.Natural().Min(4).Default(DefaultCatalogDescriptionMaxLength)),
)

// ConfigSchema is the validated union (`Config = z.union([StdioSchema,
// StreamableHttpSchema])`).
var ConfigSchema = schemastery.Union(StdioSchema, StreamableHTTPSchema)

// Config is one resolved server configuration (both transports' fields; the
// schema above refuses fields of the other transport when it is used through
// McpClientHost.Validate).
type Config struct {
	Transport  string            `json:"transport"`
	ServerName string            `json:"serverName"`
	OAuth      *McpOAuthConfig   `json:"oauth,omitempty"`
	Command    string            `json:"command,omitempty"`
	Args       []string          `json:"args,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Cwd        string            `json:"cwd,omitempty"`
	URL        string            `json:"url,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`

	ToolCallTimeoutMs float64  `json:"toolCallTimeoutMs"`
	StartupTimeoutMs  *float64 `json:"startupTimeoutMs,omitempty"`
	CloseTimeoutMs    float64  `json:"closeTimeoutMs"`

	ExpandTemplates    bool `json:"expandTemplates"`
	FailOnStartupError bool `json:"failOnStartupError"`

	MaxInstructionBytes float64 `json:"maxInstructionBytes"`

	Reconnect *ReconnectConfig `json:"reconnect,omitempty"`

	ToolLoading                 string  `json:"toolLoading"`
	CatalogDescriptionMaxLength float64 `json:"catalogDescriptionMaxLength"`
}

// ParseConfig validates one server configuration through the union schema and
// resolves its defaults.
func ParseConfig(value any) (Config, error) {
	var config Config
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return config, err
	}
	if err := schemastery.Decode(validated, &config); err != nil {
		return config, err
	}
	if config.Args == nil {
		config.Args = []string{}
	}
	if config.Env == nil {
		config.Env = map[string]string{}
	}
	if config.Headers == nil {
		config.Headers = map[string]string{}
	}
	return config, nil
}

// HasOAuthWithAuthorizationHeader reports whether a server configures OAuth
// beside its own Authorization header, which an instance refuses.
func HasOAuthWithAuthorizationHeader(config Config) bool {
	if config.Transport != TransportHTTP || config.OAuth == nil {
		return false
	}
	for name := range config.Headers {
		if strings.ToLower(name) == "authorization" {
			return true
		}
	}
	return false
}

// requireTransport refuses a resolved configuration whose transport
// discriminant is unknown (impossible after schema validation).
func (c Config) requireTransport() error {
	switch c.Transport {
	case TransportStdio, TransportHTTP:
		return nil
	}
	return fmt.Errorf("mcp-client(%s): unknown transport %q", c.ServerName, c.Transport)
}

// clone returns a copy safe to hand to another goroutine.
func (c Config) clone() Config {
	copy := c
	copy.Args = append([]string(nil), c.Args...)
	copy.Env = map[string]string{}
	for key, value := range c.Env {
		copy.Env[key] = value
	}
	copy.Headers = map[string]string{}
	for key, value := range c.Headers {
		copy.Headers[key] = value
	}
	return copy
}

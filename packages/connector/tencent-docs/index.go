// Port of DSH packages/connector/tencent-docs/src/index.ts.
//
// Tencent Docs plugin: registers Tencent Docs's hosted MCP server with the shared MCP
// manager for this plugin's lifetime, tells the model to call it the Tencent Docs
// plugin, and shows the account on the Plugins page while the account
// registry runs. The manager owns connection, OAuth authorization, saved
// grants, and sign-out.

package tencentdocs

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	mcpaccount "github.com/zeokeel/zeokeel/packages/mcp/mcp-account"
	mcpmanager "github.com/zeokeel/zeokeel/packages/mcp/mcp-manager"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name.
const Name = "tencent-docs"

// Inject lists the required services.
var Inject = []string{mcpmanager.ServiceName, systemprompt.ServiceName}

// One shared account per Host: a fixed server name keeps tool names stable and
// a fixed credential key lets a reinstalled plugin reuse its saved grant.
const (
	ServerName    = "tencent-docs"
	CredentialKey = "mcp-client/tencent-docs"
	Guidance      = "Tools named `mcp__tencent-docs__*` come from the Tencent Docs plugin. In user-facing replies, call it the Tencent Docs plugin (腾讯文档插件 in Chinese), not MCP." +
		" If no `mcp__tencent-docs__*` tool appears in your tool list, Tencent Docs is not connected yet; ask the user to connect it on the Tencent Docs plugin page in Plugins."
)

// Config is the runtime configuration schema.
var Config = schemastery.Object(
	schemastery.Field("url", schemastery.String().Default("https://docs.qq.com/openapi/mcp")),
	schemastery.Field("toolLoading", schemastery.Union("eager", "on-demand").Default("on-demand")),
)

// Options is the decoded Config.
type Options struct {
	// URL is the Streamable HTTP MCP endpoint.
	URL string `json:"url"`
	// ToolLoading is `on-demand` (default) or `eager`.
	ToolLoading string `json:"toolLoading"`
}

// ParseOptions validates config against Config and applies its defaults.
func ParseOptions(value cordis.Value) (Options, error) {
	return schemastery.Parse[Options](Config, value)
}

// Plugin is the Loader row `@deepseek-ai/dsh-tencent-docs`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate registers the server, its naming guidance, and, while the account
// registry runs, its Plugins page account; all are withdrawn when the plugin
// unloads. It fails when another configured or registered server already uses
// the name or credential key.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	options, err := ParseOptions(value)
	if err != nil {
		return err
	}
	manager, err := cordis.Require(ctx, mcpmanager.Key)
	if err != nil {
		return err
	}
	prompt, err := cordis.Require(ctx, systemprompt.Key)
	if err != nil {
		return err
	}
	// The manager owns the connection, the OAuth authorization, the saved
	// grant, and sign-out; the registration lasts for ctx's lifetime.
	dispose, err := manager.Register(ctx, ServerName, map[string]any{
		"transport": "streamable-http", "url": options.URL,
		"oauth": map[string]any{"credentialKey": CredentialKey}, "toolLoading": options.ToolLoading,
	})
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(dispose)}
	}); err != nil {
		return err
	}
	// Sections at one order sort by name.
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name: ServerName, Order: prompt.GetSectionOrder("MCP_SERVERS"), Text: Guidance,
	}); err != nil {
		return err
	}
	_, err = ctx.Inject([]string{mcpaccount.ServiceName}, func(scope cordis.Context) error {
		accounts, err := cordis.Require(scope, mcpaccount.Key)
		if err != nil {
			return err
		}
		var failure error
		_, err = scope.EffectLabeled("tencent-docs: Plugins page account", func() cordis.Effect {
			dispose, err := accounts.Register(mcpaccount.McpAccountRegistration{Server: ServerName, PackageName: PackageName, Copy: COPY})
			if err != nil {
				failure = err
				return nil
			}
			return cordis.Effect{dispose}
		})
		if err != nil {
			return err
		}
		return failure
	})
	return err
}

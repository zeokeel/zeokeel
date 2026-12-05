// Port of DSH packages/util/official-bundles/src/plugin-manager.ts.
//
// The package names the plugin manager protects, hides, orders, or marks
// experimental.

package officialbundles

// ProtectedPlugins are plugin packages the plugin manager refuses to disable
// or remove, because management itself needs them; a bundle that contains one
// is read-only as well. Removing a name drops only this `management-required`
// refusal; the manager's own entry, installation-carried bundles, and
// unaddressable rows stay protected by their own rules (DSH PROTECTED_PLUGINS).
var ProtectedPlugins = map[string]bool{
	"@deepseek-ai/dsh-plugin-manager": true, "@deepseek-ai/cordis-plugin-loader": true,
	"@deepseek-ai/cordis-plugin-include": true, "@deepseek-ai/dsh-api-gateway": true,
	"@deepseek-ai/dsh-host-webserver": true, "@deepseek-ai/dsh-client-modules": true,
	"@deepseek-ai/dsh-client-ui-plugin-manager": true,
	"@deepseek-ai/dsh-host-plugin-inventory":    true, "@deepseek-ai/dsh-typert-registry": true,
	"@deepseek-ai/dsh-api-remotes": true, "@deepseek-ai/dsh-api-remote-access": true,
	"@deepseek-ai/cordis-plugin-timer": true, "@deepseek-ai/dsh-client-connection": true,
	"@deepseek-ai/dsh-host-frontend-static": true, "@deepseek-ai/dsh-tools": true,
	"@deepseek-ai/dsh-hmr": true,
}

// HiddenBundles are built-in profile bundles, the standalone worktree tool,
// and the Computer Use MCP profile bundle, which have no plugin manager page.
// Their Host availability and activation stay intact (DSH HIDDEN_BUNDLES).
var HiddenBundles = map[string]bool{
	"@deepseek-ai/dsh-base":                       true,
	"@deepseek-ai/dsh-web-app":                    true,
	"@deepseek-ai/dsh-headless":                   true,
	"@deepseek-ai/dsh-sdk-app":                    true,
	"@deepseek-ai/dsh-acp-app":                    true,
	"@deepseek-ai/dsh-sdk-minimal":                true,
	"@deepseek-ai/dsh-experimental-tool-worktree": true,
	"@deepseek-ai/dsh-cua-mcp":                    true,
}

// DesktopOnlyBundles are bundles whose plugin manager cards and details
// require the Desktop renderer (DSH DESKTOP_ONLY_BUNDLES).
var DesktopOnlyBundles = map[string]bool{
	"@deepseek-ai/dsh-office-frame-forwarding-bundle": true,
}

// ExtensionBundles are the optional bundles the plugin manager's main and More
// lists rank first, in this order. MoreBundles, not this list, decides whether
// a bundle appears on the main list (DSH EXTENSION_BUNDLES).
var ExtensionBundles = []string{
	"@deepseek-ai/dsh-experimental-voice-input-bundle",
	"@deepseek-ai/dsh-read-aloud-bundle",
	"@deepseek-ai/dsh-experimental-plugin-market-bundle",
	"@deepseek-ai/dsh-experimental-auto-review",
}

// MoreBundles are the optional bundles the plugin manager's main list leaves
// out until the profile enables them; its More list, which includes every
// eligible bundle, ranks them last in this order (DSH MORE_BUNDLES).
var MoreBundles = []string{
	"@deepseek-ai/dsh-experimental-inspector-profile",
	"@deepseek-ai/dsh-cua-bundle",
	"@deepseek-ai/dsh-timeline",
	"@deepseek-ai/dsh-experimental-terminal-bundle",
	"@deepseek-ai/dsh-experimental-cot-translation-bundle",
	"@deepseek-ai/dsh-experimental-session-search",
	"@deepseek-ai/dsh-experimental-session-titles-bundle",
	"@deepseek-ai/dsh-experimental-badge-skill-bundle",
	"@deepseek-ai/dsh-experimental-ralph-bundle",
	"@deepseek-ai/dsh-deepseek-chat-import",
	"@deepseek-ai/dsh-office-frame-forwarding-bundle",
	"@deepseek-ai/dsh-subagent-codex",
	"@deepseek-ai/dsh-subagent-claude-code",
}

// ExperimentalBundles are official bundles the plugin manager marks with the
// Experimental badge (DSH EXPERIMENTAL_BUNDLES).
var ExperimentalBundles = map[string]bool{
	"@deepseek-ai/dsh-cua-bundle":                          true,
	"@deepseek-ai/dsh-cua-mcp":                             true,
	"@deepseek-ai/dsh-timeline":                            true,
	"@deepseek-ai/dsh-experimental-terminal-bundle":        true,
	"@deepseek-ai/dsh-experimental-voice-input-bundle":     true,
	"@deepseek-ai/dsh-read-aloud-bundle":                   true,
	"@deepseek-ai/dsh-experimental-auto-review":            true,
	"@deepseek-ai/dsh-experimental-inspector-profile":      true,
	"@deepseek-ai/dsh-experimental-forge-bundle":           true,
	"@deepseek-ai/dsh-experimental-tool-worktree":          true,
	"@deepseek-ai/dsh-experimental-cot-translation-bundle": true,
	"@deepseek-ai/dsh-experimental-session-search":         true,
	"@deepseek-ai/dsh-experimental-session-titles-bundle":  true,
	"@deepseek-ai/dsh-experimental-badge-skill-bundle":     true,
	"@deepseek-ai/dsh-experimental-ralph-bundle":           true,
	"@deepseek-ai/dsh-experimental-plugin-market-bundle":   true,
	"@deepseek-ai/dsh-experimental-liveshare":              true,
	"@deepseek-ai/dsh-deepseek-chat-import":                true,
	"@deepseek-ai/dsh-client-ui-connectors":                true,
	"@deepseek-ai/dsh-office-frame-forwarding-bundle":      true,
}

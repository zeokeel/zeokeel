// Package browseronly registers the Loader rows of every browser-only DSH
// package (Go-only, CONVENTIONS.md §1 `internal/`). Each one's Host entry is
// an empty `apply` (PARITY.md `status: done`, "no host code"), so the row
// mounts as an active no-op fiber exactly as in DSH; its browser half ships
// unchanged in the embedded DSH build and is composed by client/modules.
//
// `@deepseek-ai/dsh-client-store` is not listed: it is a browser library with
// no Host `apply` (DSH cannot mount it as a row either).
package browseronly

import "github.com/zeokeel/zeokeel/internal/registry"

func init() {
	registry.RegisterBrowserOnly(
		"@deepseek-ai/dsh-client-config",
		"@deepseek-ai/dsh-client-resources",
		"@deepseek-ai/dsh-client-script-realm",
		"@deepseek-ai/dsh-client-script-realm-iframe",
		"@deepseek-ai/dsh-client-ui-action-cards",
		"@deepseek-ai/dsh-client-ui-agent-preset",
		"@deepseek-ai/dsh-client-ui-agent-team",
		"@deepseek-ai/dsh-client-ui-approval",
		"@deepseek-ai/dsh-client-ui-attachment",
		"@deepseek-ai/dsh-client-ui-brand-official",
		"@deepseek-ai/dsh-client-ui-commands",
		"@deepseek-ai/dsh-client-ui-cordis",
		"@deepseek-ai/dsh-client-ui-creation-recommendations",
		"@deepseek-ai/dsh-client-ui-directory-picker-browse",
		"@deepseek-ai/dsh-client-ui-directory-picker-native",
		"@deepseek-ai/dsh-client-ui-dockkit",
		"@deepseek-ai/dsh-client-ui-entry-customization",
		"@deepseek-ai/dsh-client-ui-file-actions",
		"@deepseek-ai/dsh-client-ui-file-drag",
		"@deepseek-ai/dsh-client-ui-goal",
		"@deepseek-ai/dsh-client-ui-input-trigger",
		"@deepseek-ai/dsh-client-ui-jobs",
		"@deepseek-ai/dsh-client-ui-layout",
		"@deepseek-ai/dsh-client-ui-message-feedback",
		"@deepseek-ai/dsh-client-ui-model-selection",
		"@deepseek-ai/dsh-client-ui-open-in-app",
		"@deepseek-ai/dsh-client-ui-permission-presets",
		"@deepseek-ai/dsh-client-ui-plan",
		"@deepseek-ai/dsh-client-ui-plugin-market",
		"@deepseek-ai/dsh-client-ui-plugin-recommendations",
		"@deepseek-ai/dsh-client-ui-primitives",
		"@deepseek-ai/dsh-client-ui-reference",
		"@deepseek-ai/dsh-client-ui-renderer",
		"@deepseek-ai/dsh-client-ui-responsive",
		"@deepseek-ai/dsh-client-ui-schedule",
		"@deepseek-ai/dsh-client-ui-secret-mask",
		"@deepseek-ai/dsh-client-ui-session",
		"@deepseek-ai/dsh-client-ui-session-panel",
		"@deepseek-ai/dsh-client-ui-settings-agent-loop",
		"@deepseek-ai/dsh-client-ui-settings-session-log",
		"@deepseek-ai/dsh-client-ui-settings-shell",
		"@deepseek-ai/dsh-client-ui-settings-subagent",
		"@deepseek-ai/dsh-client-ui-settings-web-search",
		"@deepseek-ai/dsh-client-ui-shortcuts",
		"@deepseek-ai/dsh-client-ui-sidebar",
		"@deepseek-ai/dsh-client-ui-sidebar-browser",
		"@deepseek-ai/dsh-client-ui-sidebar-files",
		"@deepseek-ai/dsh-client-ui-sidebar-right",
		"@deepseek-ai/dsh-client-ui-sidebar-terminal",
		"@deepseek-ai/dsh-client-ui-skill",
		"@deepseek-ai/dsh-client-ui-slots",
		"@deepseek-ai/dsh-client-ui-subagent",
		"@deepseek-ai/dsh-client-ui-tool",
		"@deepseek-ai/dsh-client-ui-user-questions",
		"@deepseek-ai/dsh-client-ui-workflow-run",
		"@deepseek-ai/dsh-cordis-client-runner",
	)
}

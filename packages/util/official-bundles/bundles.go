// Port of DSH packages/util/official-bundles/src/bundles.ts.
//
// The bundle package names the dsh installation selects, offers, installs on
// demand, or retires.

package officialbundles

// ProfileTemplate is the installation-owned defaults used when a shipped
// profile is first opened.
type ProfileTemplate struct {
	// Bundles is the ordered bundle layer list.
	Bundles []string `json:"bundles"`
}

// ProfileTemplates are the shipped profile templates auto-initialized on first
// use, by name (DSH PROFILE_TEMPLATES).
var ProfileTemplates = map[string]ProfileTemplate{
	"acp": {
		Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-acp-app"},
	},
	"web": {
		Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-web-app"},
	},
	"headless": {
		Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-headless"},
	},
	"sdk": {
		Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-sdk-app"},
	},
	"sdk-minimal": {
		Bundles: []string{"@deepseek-ai/dsh-sdk-minimal"},
	},
}

// ProfileTemplateNames lists ProfileTemplates' keys in DSH declaration order
// (Go maps are unordered; DSH iterates the record in this order).
var ProfileTemplateNames = []string{"acp", "web", "headless", "sdk", "sdk-minimal"}

// InstallationOwnedProfileTuples are installation-owned bundle tuples that an
// earlier release wrote into a shipped profile; app-boot replaces an exact
// match with the ProfileTemplates entry of the same name and leaves every
// other list untouched (DSH INSTALLATION_OWNED_PROFILE_TUPLES).
var InstallationOwnedProfileTuples = map[string][]string{
	"headless": {"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-web-app", "@deepseek-ai/dsh-headless"},
}

// RetiredBundles are bundles an earlier release shipped and the installation
// no longer carries; app-boot removes them from profiles (DSH RETIRED_BUNDLES).
var RetiredBundles = map[string]bool{
	// The Web composition mounts Schedule itself
	// ([upgrade guide](../../../../docs/upgrade-guide/v0.2.0-rc.2/schedule-bundle-retired/guide.md)).
	"@deepseek-ai/dsh-experimental-schedule-bundle":    true,
	"@deepseek-ai/dsh-experimental-agent-team-profile": true,
	// The Web composition mounts personalized recommendations itself
	// ([upgrade guide](../../../../docs/upgrade-guide/v0.2.2-rc.5/personalized-recommendations-bundle-retired/guide.md)).
	"@deepseek-ai/dsh-personalized-recommendations": true,
}

// DefaultProfileBundles is the bundle list a `dsh plugin` init uses for a name
// with no shipped template (DSH DEFAULT_PROFILE_BUNDLES).
var DefaultProfileBundles = []string{"@deepseek-ai/dsh-base"}

// OptionalBundles are the bundles the dsh installation ships for a person to
// switch on: each a runtime dependency of the installation that declares
// `dsh.bundle.patch`, an `icon`, and `./locale/*.json` display metadata,
// selected by no shipped template, and offered switched off by the plugin
// manager when listed (DSH OPTIONAL_BUNDLES).
var OptionalBundles = []string{
	"@deepseek-ai/dsh-cua-bundle",
	"@deepseek-ai/dsh-cua-mcp",
	"@deepseek-ai/dsh-timeline",
	"@deepseek-ai/dsh-office-frame-forwarding-bundle",
	"@deepseek-ai/dsh-experimental-session-search",
	"@deepseek-ai/dsh-experimental-ralph-bundle",
	"@deepseek-ai/dsh-experimental-terminal-bundle",
	"@deepseek-ai/dsh-experimental-badge-skill-bundle",
	"@deepseek-ai/dsh-experimental-session-titles-bundle",
	"@deepseek-ai/dsh-experimental-voice-input-bundle",
	"@deepseek-ai/dsh-read-aloud-bundle",
	"@deepseek-ai/dsh-experimental-cot-translation-bundle",
	"@deepseek-ai/dsh-experimental-auto-review",
	"@deepseek-ai/dsh-experimental-inspector-profile",
	"@deepseek-ai/dsh-experimental-liveshare",
	"@deepseek-ai/dsh-experimental-plugin-market-bundle",
	"@deepseek-ai/dsh-experimental-tool-worktree",
	"@deepseek-ai/dsh-experimental-forge-bundle",
	"@deepseek-ai/dsh-deepseek-chat-import",
	"@deepseek-ai/dsh-client-ui-connectors",
}

// OnDemandBundles are public DSH release members available through the
// ordinary on-demand bundle installer (DSH ON_DEMAND_BUNDLES).
var OnDemandBundles = []string{
	"@deepseek-ai/dsh-subagent-claude-code",
	"@deepseek-ai/dsh-subagent-codex",
}

// ConnectorBundles are the official connector bundles: public DSH release
// members published at the DSH version and installed separately. The
// installation does not ship them, and the plugin manager does not list one
// until a profile installs it. OfficialConnectorCatalog embeds their metadata
// in this order (DSH CONNECTOR_BUNDLES).
var ConnectorBundles = []string{
	"@deepseek-ai/dsh-feishu",
	"@deepseek-ai/dsh-wecom",
	"@deepseek-ai/dsh-dingtalk",
	"@deepseek-ai/dsh-tencent-meeting",
	"@deepseek-ai/dsh-notion",
	"@deepseek-ai/dsh-tencent-docs",
	"@deepseek-ai/dsh-linear",
}

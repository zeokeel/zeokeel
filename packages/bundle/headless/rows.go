// Port of DSH packages/bundle/headless/cordis.patch.yml.
//
// The headless bundle patch: one-shot task mode directly over dsh-base. It
// mounts no Host, HTTP server, Web runtime, or browser plugin. The patch inserts
// the startup provider and the runner, then overrides base rows: the persona
// prefix, the agent-preset registry (opt-in), the sandbox policy's CLI grants, and
// the rows a one-shot run replaces (hmr, credentials, authorization,
// deepseek-account).

package headless

// Row is one inserted patch row.
type Row struct {
	// ID is the patch row id.
	ID string
	// Name is the Loader row name that resolves to an implementation.
	Name string
}

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{ID: "headless-startup", Name: "@deepseek-ai/dsh-headless/startup"},
	{ID: "headless-runner", Name: "@deepseek-ai/dsh-headless"},
}

// DisabledRow is one base row the patch disables.
type DisabledRow struct {
	// ID is the patched row id.
	ID string
	// Reason is why this bundle turns it off (the patch's comment).
	Reason string
}

// DisabledRows are the base rows this patch disables.
var DisabledRows = []DisabledRow{
	{ID: "hmr", Reason: "a one-shot run has no profile to reload"},
	{ID: "credentials", Reason: "launch-time credentials replace the interactive store"},
	{ID: "authorization", Reason: "a one-shot run performs no interactive authorization"},
	{ID: "deepseek-account", Reason: "a one-shot run has no account surface"},
}

// RowOverride is one base row the patch re-configures.
type RowOverride struct {
	// ID is the patched row id.
	ID string
	// Note is the patch's effect on that row.
	Note string
}

// RowOverrides are the base rows this patch re-configures.
var RowOverrides = []RowOverride{
	{ID: "system-prompt", Note: `personaPrefix: "You are a coding agent powered by the {{model}} model."`},
	{ID: "agent-preset-registry", Note: "disabled: false (session adoption reads its projection)"},
	{ID: "sandbox-policy", Note: "inject headlessStartup; mode from DSH_PERMISSION_MODE ?? workspace-write; workspaceRoot process.cwd(); additionalWritableRoots from --add-dir"},
}

// PersonaPrefix is the patch's system-prompt persona prefix (verbatim).
const PersonaPrefix = "You are a coding agent powered by the {{model}} model."

// PermissionModeEnv is the environment variable the patch reads for the sandbox
// mode (DSH's name is kept for profile compatibility; HANDOFF D15 renames only
// non-home DSH_* variables at M6).
const PermissionModeEnv = "DSH_PERMISSION_MODE"

// DefaultPermissionMode is the patch's fallback sandbox mode.
const DefaultPermissionMode = "workspace-write"

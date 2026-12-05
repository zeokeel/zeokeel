// Port of DSH packages/bundle/sdk-minimal/cordis.patch.yml.
//
// The bundle's substance is its patch: the ordered rows it inserts over the
// empty profile root. DSH's profile composer reads that YAML from the installed
// package; Go keeps the same rows as data so a composition can be mounted and
// tested, and so a missing row implementation is visible (HANDOFF D2).

package sdkminimal

// Row is one patch row: its Loader id and the package (or subpath entry) name
// that resolves to an implementation.
type Row struct {
	// ID is the patch row id later bundle layers and profiles address.
	ID string
	// Name is the Loader row name (a package name or a subpath entry).
	Name string
}

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{ID: "sdk-app-startup", Name: "@deepseek-ai/dsh-sdk-app"},
	{ID: "sdk-jsonrpc-server", Name: "@deepseek-ai/dsh-sdk-jsonrpc-server"},
	{ID: "deepseek-llm-api-extensions", Name: "@deepseek-ai/dsh-deepseek-llm-api-extensions"},
	{ID: "session-log-deepseek", Name: "@deepseek-ai/dsh-session-log-deepseek"},
	{ID: "plugin-package-inventory-deepseek", Name: "@deepseek-ai/dsh-plugin-package-inventory-deepseek"},
	{ID: "deepseek-auth", Name: "@deepseek-ai/dsh-deepseek-auth"},
	{ID: "llm-deepseek", Name: "@deepseek-ai/dsh-llm-deepseek-api-key"},
	{ID: "sandbox", Name: "@deepseek-ai/dsh-sandbox-local"},
	{ID: "filesystem", Name: "@deepseek-ai/dsh-fs-local"},
	{ID: "attachment-local", Name: "@deepseek-ai/dsh-attachment-local"},
	{ID: "tool-fs", Name: "@deepseek-ai/dsh-tool-fs"},
	{ID: "working-directory", Name: "@deepseek-ai/dsh-working-directory"},
	{ID: "session-projection", Name: "@deepseek-ai/dsh-session-projection"},
	{ID: "token-meter", Name: "@deepseek-ai/dsh-token-meter"},
	{ID: "compaction-basic", Name: "@deepseek-ai/dsh-compaction-basic"},
	{ID: "image-offload", Name: "@deepseek-ai/dsh-compaction-image-offload"},
	{ID: "sandbox-policy", Name: "@deepseek-ai/dsh-sandbox-policy"},
	{ID: "subprocess", Name: "@deepseek-ai/dsh-subprocess-local"},
	{ID: "pty", Name: "@deepseek-ai/dsh-terminal"},
	{ID: "terminal-bash", Name: "@deepseek-ai/dsh-terminal-bash"},
	{ID: "terminal-pwsh", Name: "@deepseek-ai/dsh-terminal-bash"},
	{ID: "timer", Name: "@deepseek-ai/cordis-plugin-timer"},
	{ID: "llm", Name: "@deepseek-ai/dsh-llm"},
	{ID: "session", Name: "@deepseek-ai/dsh-session"},
	{ID: "session-title", Name: "@deepseek-ai/dsh-session-title"},
	{ID: "system-prompt", Name: "@deepseek-ai/dsh-system-prompt"},
	{ID: "tools", Name: "@deepseek-ai/dsh-tools"},
	{ID: "tool-registry-native", Name: "@deepseek-ai/dsh-tool-registry-native"},
	{ID: "mcp-resources", Name: "@deepseek-ai/dsh-mcp-resources"},
	{ID: "agent", Name: "@deepseek-ai/dsh-agent"},
	{ID: "llm-retry", Name: "@deepseek-ai/dsh-llm-retry"},
	{ID: "jobs", Name: "@deepseek-ai/dsh-jobs-local"},
	{ID: "agent-loop", Name: "@deepseek-ai/dsh-agent-loop"},
	{ID: "persistent-bash", Name: "@deepseek-ai/dsh-tool-bash-persistent"},
	{ID: "persistent-pwsh", Name: "@deepseek-ai/dsh-tool-pwsh-persistent"},
	{ID: "sessions", Name: "@deepseek-ai/dsh-session-persistence-jsonl"},
	{ID: "session-checkpoint-policy", Name: "@deepseek-ai/dsh-session-checkpoint-policy"},
}

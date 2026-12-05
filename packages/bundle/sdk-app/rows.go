// Port of DSH packages/bundle/sdk-app/cordis.patch.yml.
//
// The bundle's substance is its patch: the ordered rows it inserts over the
// empty profile root. DSH's profile composer reads that YAML from the installed
// package; Go keeps the same rows as data so a composition can be mounted and
// tested, and so a missing row implementation is visible (HANDOFF D2).

package sdkapp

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
	{ID: "action-cards", Name: "@deepseek-ai/dsh-action-cards"},
	{ID: "creation-recommendations", Name: "@deepseek-ai/dsh-creation-recommendations"},
	{ID: "plugin-recommendations", Name: "@deepseek-ai/dsh-plugin-recommendations"},
	{ID: "office-kit", Name: "@deepseek-ai/dsh-office-kit"},
	{ID: "tool-document", Name: "@deepseek-ai/dsh-tool-document"},
	{ID: "workspace-dependencies", Name: "@deepseek-ai/dsh-tool-workspace-dependencies"},
	{ID: "skill-office", Name: "@deepseek-ai/dsh-skill-office"},
	{ID: "connection", Name: "@deepseek-ai/dsh-client-connection"},
	{ID: "file-upload", Name: "@deepseek-ai/dsh-client-file-upload"},
	{ID: "workspace", Name: "@deepseek-ai/dsh-workspace"},
	{ID: "schedule", Name: "@deepseek-ai/dsh-schedule"},
	{ID: "time-context", Name: "@deepseek-ai/dsh-time-context"},
	{ID: "tool-schedule", Name: "@deepseek-ai/dsh-tool-schedule"},
	{ID: "tool-ask-user", Name: "@deepseek-ai/dsh-tool-ask-user"},
	{ID: "present", Name: "@deepseek-ai/dsh-tool-present"},
	{ID: "file-reference-local", Name: "@deepseek-ai/dsh-file-reference-local"},
	{ID: "deliverable-file-references", Name: "@deepseek-ai/dsh-deliverable-file-references"},
	{ID: "cordis-host-runner", Name: "@deepseek-ai/dsh-cordis-host-runner"},
	{ID: "tool-cordis", Name: "@deepseek-ai/dsh-tool-cordis"},
	{ID: "mcp-manager", Name: "@deepseek-ai/dsh-mcp-manager"},
}

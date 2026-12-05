// Port of DSH packages/experimental/forge-bundle/cordis.patch.yml.
//
// The bundle's substance is its patch: the rows below in declaration order.
// Go keeps the same rows as data so the composition can be mounted and tested
// against the published patch.

package forgebundle

// Row is one patch row: its Loader id and the package name that resolves to
// an implementation.
type Row struct {
	// ID is the patch row id later bundle layers and profiles address.
	ID string
	// Name is the Loader row name.
	Name string
}

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{ID: "worktree", Name: "@deepseek-ai/dsh-experimental-worktree"},
	{ID: "tool-worktree", Name: "@deepseek-ai/dsh-experimental-tool-worktree"},
	{ID: "forge", Name: "@deepseek-ai/dsh-experimental-forge"},
	{ID: "forge-github", Name: "@deepseek-ai/dsh-experimental-forge-github"},
	{ID: "forge-gitlab", Name: "@deepseek-ai/dsh-forge-gitlab"},
	{ID: "forge-session", Name: "@deepseek-ai/dsh-experimental-forge-session"},
	{ID: "forge-panel", Name: "@deepseek-ai/dsh-experimental-client-ui-forge"},
}

// Entries renders the patch's rows as Loader entry options.
func Entries() []map[string]any {
	entries := make([]map[string]any, len(Rows))
	for index, row := range Rows {
		entries[index] = map[string]any{"id": row.ID, "name": row.Name}
	}
	return entries
}

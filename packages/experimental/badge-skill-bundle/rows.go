// Port of DSH packages/experimental/badge-skill-bundle/cordis.patch.yml.
//
// The bundle's substance is its patch: it inserts the skill-badge row. Go
// keeps the same row as data so the composition can be mounted and tested
// against the published patch.

package badgeskillbundle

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
	{ID: "skill-badge", Name: "@deepseek-ai/dsh-skill-badge"},
}

// Entries renders the patch's rows as Loader entry options.
func Entries() []map[string]any {
	entries := make([]map[string]any, len(Rows))
	for index, row := range Rows {
		entries[index] = map[string]any{"id": row.ID, "name": row.Name}
	}
	return entries
}

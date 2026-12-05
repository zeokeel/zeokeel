// Port of DSH packages/experimental/inspector-profile/cordis.patch.yml.
//
// The bundle's substance is its patch: the three rows it inserts over the empty
// profile root. DSH's profile composer reads that YAML from the installed
// package; Go keeps the same rows as data so a composition can be mounted and
// tested, and so a missing row implementation stays visible (HANDOFF D2).

package inspectorprofile

// Row is one inserted patch row: its Loader id, the package name that resolves
// to an implementation, and the row state plus config the patch declares.
type Row struct {
	// ID is the patch row id later bundle layers and profiles address.
	ID string
	// Name is the Loader row name (a package name or a subpath entry).
	Name string
	// Disabled is the row's `disabled` flag when the patch declares one.
	Disabled *bool
	// Config is the row's `config` (nil when the patch gives none).
	Config map[string]any
}

func boolPointer(value bool) *bool { return &value }

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{
		ID:       "experimental-inspector",
		Name:     "@deepseek-ai/dsh-experimental-inspector",
		Disabled: boolPointer(false),
		Config:   map[string]any{"captureFetch": true},
	},
	{ID: "session-inspector", Name: "@deepseek-ai/dsh-experimental-session-inspector"},
	{ID: "client-ui-stats", Name: "@deepseek-ai/dsh-experimental-client-ui-stats"},
}

// Entry renders the row as a Loader entry option (the YAML row shape).
func (r Row) Entry() map[string]any {
	entry := map[string]any{"id": r.ID, "name": r.Name}
	if r.Disabled != nil {
		entry["disabled"] = *r.Disabled
	}
	if r.Config != nil {
		config := make(map[string]any, len(r.Config))
		for key, value := range r.Config {
			config[key] = value
		}
		entry["config"] = config
	}
	return entry
}

// Entries renders the patch's entries as Loader entry options.
func Entries() []map[string]any {
	entries := make([]map[string]any, len(Rows))
	for index, row := range Rows {
		entries[index] = row.Entry()
	}
	return entries
}

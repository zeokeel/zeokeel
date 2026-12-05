// Port of DSH packages/experimental/session-search/cordis.patch.yml.
//
// The patch inserts one isolated `cordis:group` holding a private in-memory
// SQLite `sessionQuery` provider (opened at the first search) and the five
// session-query tools that consume it. Go keeps the rows as data so the
// composition can be mounted and tested against the published patch.

package sessionsearch

// Row is one patch row. A group row carries Isolate and Children; a plugin
// row carries Config (nil = no `config` key).
type Row struct {
	// ID is the patch row id later layers and profiles address.
	ID string
	// Name is the Loader row name.
	Name string
	// Group marks a `cordis:group` row.
	Group bool
	// Isolate lists the services the group keeps private.
	Isolate []string
	// Config is a plugin row's config.
	Config map[string]any
	// Children are a group row's member rows.
	Children []Row
}

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{
		ID: "optional-session-search", Name: "cordis:group", Group: true, Isolate: []string{"sessionQuery"},
		Children: []Row{
			{ID: "optional-session-query-sqlite", Name: "@deepseek-ai/dsh-session-query-sqlite",
				Config: map[string]any{"path": ":memory:", "openAt": "first-search"}},
			{ID: "optional-tool-session-query", Name: "@deepseek-ai/dsh-tool-session-query"},
		},
	},
}

// Entry renders the row as Loader entry options (the YAML row shape).
func (r Row) Entry() map[string]any {
	entry := map[string]any{"id": r.ID, "name": r.Name}
	if r.Group {
		entry["group"] = true
		isolate := map[string]any{}
		for _, name := range r.Isolate {
			isolate[name] = true
		}
		entry["isolate"] = isolate
		children := make([]any, len(r.Children))
		for index, child := range r.Children {
			children[index] = child.Entry()
		}
		entry["config"] = children
	} else if r.Config != nil {
		config := map[string]any{}
		for key, value := range r.Config {
			config[key] = value
		}
		entry["config"] = config
	}
	return entry
}

// Entries renders every inserted row as Loader entry options.
func Entries() []map[string]any {
	entries := make([]map[string]any, len(Rows))
	for index, row := range Rows {
		entries[index] = row.Entry()
	}
	return entries
}

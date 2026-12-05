// Port of DSH packages/experimental/ralph-bundle/cordis.patch.yml.
//
// The patch inserts one isolated `cordis:group` holding a private PTC workflow
// engine bound to the `spawn` subagent provider and the `ralph` tool that
// consumes it. Go keeps the rows as data so the composition can be mounted and
// tested against the published patch.

package ralphbundle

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
		ID: "optional-ralph", Name: "cordis:group", Group: true, Isolate: []string{"workflowEngine"},
		Children: []Row{
			{ID: "optional-ralph-workflow", Name: "@deepseek-ai/dsh-workflow-ptc", Config: map[string]any{"provider": "spawn"}},
			{ID: "tool-ralph", Name: "@deepseek-ai/dsh-tool-ralph", Config: map[string]any{"subagentProvider": "spawn", "maxRounds": 64}},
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

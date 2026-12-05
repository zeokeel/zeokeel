// Port of DSH packages/experimental/session-titles-bundle/cordis.patch.yml.
//
// The bundle's substance is its patch: it disables the base `session-title-llm`
// row and inserts the all-prompts title provider. Go keeps the same operations
// as data so the composition can be mounted and tested against the published
// patch.

package sessiontitlesbundle

// Row is one patch operation. A disabled row carries Disabled and no Name; an
// inserted row carries Name and optionally Config.
type Row struct {
	// ID is the row id the patch addresses (existing row) or inserts.
	ID string
	// Disabled marks a base row the patch turns off.
	Disabled bool
	// Name is the Loader row name of an inserted row.
	Name string
	// Config is an inserted row's `config` (nil when the patch gives none).
	Config map[string]any
}

// Rows are the patch's top-level entries in declaration order.
var Rows = []Row{
	{ID: "session-title-llm", Disabled: true},
	{
		ID:   "optional-session-title-all-prompts",
		Name: "@deepseek-ai/dsh-session-title-all-prompts-llm",
		Config: map[string]any{
			"targetWords":         5,
			"targetCjkCharacters": 10,
			"maxInputBytes":       4096,
			"maxOutputTokens":     64,
			"timeoutMs":           60000,
		},
	},
}

// Entry renders the row as a Loader entry option (the YAML row shape).
func (r Row) Entry() map[string]any {
	entry := map[string]any{"id": r.ID}
	if r.Disabled {
		entry["disabled"] = true
		return entry
	}
	entry["name"] = r.Name
	if r.Config != nil {
		config := map[string]any{}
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

// InsertedRows are the rows the patch inserts (the operations a composition
// mounts when the bundle layer is applied over its base).
func InsertedRows() []Row {
	rows := make([]Row, 0, len(Rows))
	for _, row := range Rows {
		if !row.Disabled {
			rows = append(rows, row)
		}
	}
	return rows
}

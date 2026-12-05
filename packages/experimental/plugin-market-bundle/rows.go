// Port of DSH packages/experimental/plugin-market-bundle/cordis.patch.yml.
//
// The bundle's substance is its patch: the ordered rows it inserts. DSH's
// profile composer reads that YAML from the installed package (embedded under
// frontend/dist/bundles/@deepseek-ai/dsh-experimental-plugin-market-bundle in
// ZeoKeel); Go keeps the same rows as data so the composition can be mounted
// and tested.

package pluginmarketbundle

import "github.com/zeokeel/zeokeel/third_party/loader"

// Row is one patch row: its Loader id, the package name that resolves to an
// implementation, the row config, and the row's `disabled` value as written.
type Row struct {
	// ID is the patch row id later layers and profiles address.
	ID string
	// Name is the Loader row name.
	Name string
	// Config is the row's `config`, or nil.
	Config map[string]any
	// Disabled is the patch's row-level `disabled` expression (an include
	// `!!js` scalar), or "" when the row carries none. The Loader evaluates it
	// against its own context; it is not a config field.
	Disabled string
}

// Rows are the patch's insert entries in declaration order. The market row
// runs only in a profile: DSH disables it outside one through the expression
// below, and the `plugin_market` tool row in the Creator preset registers its
// tool only while the market service is mounted.
var Rows = []Row{
	{ID: "plugin-market", Name: "@deepseek-ai/dsh-plugin-market", Disabled: "!ctx.get('profileContext')"},
	{ID: "ui-plugin-market", Name: "@deepseek-ai/dsh-client-ui-plugin-market"},
}

// Options returns the row as the Loader entry options the DSH profile
// composer inserts from the patch: `id` and `name`, `config` when the patch
// gives one, and `disabled` as an `!!js` expression so the Loader evaluates
// it instead of reading the row as enabled.
func (r Row) Options() loader.EntryOptions {
	options := loader.EntryOptions{"id": r.ID, "name": r.Name}
	if r.Config != nil {
		options["config"] = r.Config
	}
	if r.Disabled != "" {
		options["disabled"] = loader.JsExpr{Expr: r.Disabled}
	}
	return options
}

// Options returns every row's Loader entry options in patch order.
func Options() []loader.EntryOptions {
	options := make([]loader.EntryOptions, len(Rows))
	for index, row := range Rows {
		options[index] = row.Options()
	}
	return options
}

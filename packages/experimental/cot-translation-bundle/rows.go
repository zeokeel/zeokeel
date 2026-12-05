// Port of DSH packages/experimental/cot-translation-bundle/cordis.patch.yml.
//
// DSH's profile composer reads that YAML from the installed package; Go keeps
// the same rows as data so the composition can be mounted and tested.

package cottranslationbundle

// Row is one patch `insert` row: its Loader id, the package that resolves to
// an implementation, and its config (nil = none).
type Row struct {
	ID     string
	Name   string
	Config map[string]any
}

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{ID: "translator", Name: "@deepseek-ai/dsh-experimental-translator"},
	{ID: "cot-translation", Name: "@deepseek-ai/dsh-experimental-client-ui-cot-translation",
		Config: map[string]any{"provider": "bing", "targetLanguage": "auto"}},
}

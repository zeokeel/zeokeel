// Port of DSH packages/experimental/read-aloud-bundle/cordis.patch.yml.
//
// The bundle's substance is its patch: the ordered rows it inserts. DSH's
// profile composer reads that YAML from the installed package; Go keeps the
// same rows as data so the composition can be mounted and tested.

package readaloudbundle

// Row is one patch row: its Loader id, the package name that resolves to an
// implementation, and the row config (nil when the patch gives none).
type Row struct {
	// ID is the patch row id later layers and profiles address.
	ID string
	// Name is the Loader row name.
	Name string
	// Config is the row's `config`, or nil.
	Config map[string]any
}

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{ID: "text-to-speech", Name: "@deepseek-ai/dsh-text-to-speech", Config: map[string]any{"defaultProvider": "deepseek-tts"}},
	{ID: "text-to-speech-deepseek", Name: "@deepseek-ai/dsh-text-to-speech-deepseek"},
	{ID: "read-aloud", Name: "@deepseek-ai/dsh-read-aloud"},
	{ID: "ui-read-aloud", Name: "@deepseek-ai/dsh-client-ui-read-aloud"},
}

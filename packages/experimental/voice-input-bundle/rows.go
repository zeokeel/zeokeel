// Port of DSH packages/experimental/voice-input-bundle/cordis.patch.yml.
//
// The bundle's substance is its patch: the ordered rows it inserts. DSH's
// profile composer reads that YAML from the installed package; Go keeps the
// same rows as data so the composition can be mounted and tested.

package voiceinputbundle

import "github.com/zeokeel/zeokeel/third_party/loader"

// Row is one patch row: its Loader id, the package name that resolves to an
// implementation, and the row config (nil when the patch gives none).
type Row struct {
	// ID is the patch row id later layers and profiles address.
	ID string
	// Name is the Loader row name.
	Name string
	// Config is the row's `config`, or nil. A `!!js` scalar stays a
	// loader.JsExpr so the Loader evaluates it against the row's context, as
	// the shipped YAML does.
	Config map[string]any
}

// homeDataRoot is the patch's `dataRoot: !!js dshHomePath('speech-to-text', 'sensevoice')`:
// the local recognizer keeps its verified models under the Harness home, so
// DSH and ZeoKeel share the same cache directory.
var homeDataRoot = loader.JsExpr{Expr: "dshHomePath('speech-to-text', 'sensevoice')"}

// Rows are the patch's insert entries in declaration order.
var Rows = []Row{
	{ID: "speech-to-text", Name: "@deepseek-ai/dsh-experimental-speech-to-text",
		Config: map[string]any{"defaultProvider": "auto", "autoOrder": []any{"deepseek-asr", "sensevoice-local"}}},
	{ID: "speech-to-text-sensevoice", Name: "@deepseek-ai/dsh-experimental-speech-to-text-sensevoice",
		Config: map[string]any{"dataRoot": homeDataRoot}},
	{ID: "speech-to-text-deepseek", Name: "@deepseek-ai/dsh-speech-to-text-deepseek"},
	{ID: "api-speech-to-text", Name: "@deepseek-ai/dsh-experimental-api-speech-to-text"},
	{ID: "ui-voice-input", Name: "@deepseek-ai/dsh-experimental-client-ui-voice-input"},
}

// Package schemastery is the Go port of DSH vendor/schemastery
// (@deepseek-ai/schemastery): the type-driven Schema builder and validator
// that DSH plugins use to declare their `Config`.
//
// A Schema validates JSON-shaped Go values (nil, bool, numbers, string,
// []any, map[string]any), fills defaults, reports DSH's error messages
// verbatim, and serialises to the exact JSON the TypeScript library emits
// from `toJSON()` (`{"uid":…,"refs":{…}}`), which the browser revives with
// `new Schema(json)` for settings forms and config sync.
//
//	var Config = schemastery.Object(
//		schemastery.Field("host", schemastery.String().Default("127.0.0.1")),
//		schemastery.Field("port", schemastery.Natural().Max(65535).Default(3080)),
//	)
//
// *Schema implements cordis.ConfigSchema, so a plugin returns it from
// ConfigSchema() and the Loader validates the row's config before Activate;
// Decode/Parse turn the validated value into a Go struct.
package schemastery

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/schemastery"

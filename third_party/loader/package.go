// Package loader is the Go port of DSH vendor/loader
// (@deepseek-ai/cordis-plugin-loader): the entry tree that turns cordis.yml /
// cordis.patch.yml rows into running plugins.
//
// Entry names resolve through the compile-time registry (internal/registry)
// or the `cordis:<name>` builtins; a name without an implementation is
// recorded as unresolved instead of failing. `!!js` values are evaluated by a
// whitelist interpreter (evaluate.go). See PARITY.md for deviations.
package loader

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/cordis-plugin-loader"

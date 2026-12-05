// Package terminalbundle is the Go port of DSH packages/experimental/terminal-bundle
// (@deepseek-ai/dsh-experimental-terminal-bundle): an optional profile bundle
// (DSH OPTIONAL_BUNDLES, off by default, switched on in the plugin manager)
// whose substance is its cordis.patch.yml. The patch inserts the Host group
// `optional-persistent-terminals`, which isolates its own `terminals`
// registry and mounts the registry, the sidebar terminal backend and the six
// model-facing terminal tools. It registers no Loader row (`src/index.ts` is
// `export {}`).
package terminalbundle

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-terminal-bundle"

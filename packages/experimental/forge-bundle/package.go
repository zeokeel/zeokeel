// Package forgebundle is the Go port of DSH
// packages/experimental/forge-bundle
// (@deepseek-ai/dsh-experimental-forge-bundle), one of the optional bundles
// the DSH installation offers switched off. Its substance is
// `cordis.patch.yml`: the worktree tools, the forge provider registry, the two
// providers, the session bindings and the panel. `src/index.ts` is `export {}`:
// no Loader row and no Remote surface of its own.
package forgebundle

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-forge-bundle"

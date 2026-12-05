// Package inspectorprofile is the Go port of DSH
// packages/experimental/inspector-profile
// (@deepseek-ai/dsh-experimental-inspector-profile), one of the optional Web
// bundles the DSH installation offers switched off. Its substance is
// `cordis.patch.yml`: insert the cross-realm Inspector, the Session log
// inspector, and the Client stats panel. `src/index.ts` is `export {}`: no
// Loader row and no Remote surface of its own.
package inspectorprofile

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-inspector-profile"

// Package badgeskillbundle is the Go port of DSH
// packages/experimental/badge-skill-bundle
// (@deepseek-ai/dsh-experimental-badge-skill-bundle), one of the optional
// bundles the DSH installation offers switched off. Its substance is
// `cordis.patch.yml`: insert the `skill-badge` row, the discoverable skill that
// adds the "powered by DSH" badge to documents and pull requests.
// `src/index.ts` is `export {}`: no Loader row and no Remote surface of its own.
package badgeskillbundle

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-badge-skill-bundle"

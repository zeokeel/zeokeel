// Package sessiontitlesbundle is the Go port of DSH
// packages/experimental/session-titles-bundle
// (@deepseek-ai/dsh-experimental-session-titles-bundle), one of the optional
// bundles the DSH installation offers switched off. Its substance is
// `cordis.patch.yml`: disable the base `session-title-llm` provider and insert
// `optional-session-title-all-prompts`, which titles a conversation from all
// of its human prompts. `src/index.ts` is `export {}`: no Loader row and no
// Remote surface of its own.
package sessiontitlesbundle

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-session-titles-bundle"

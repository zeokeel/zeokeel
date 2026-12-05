// Package hookprotocol is the Go port of DSH packages/experimental/hook-protocol
// (@deepseek-ai/dsh-hook-protocol): the shared Claude Code / Codex hook wire
// protocol — matcher engine, stdin/exit-code/stdout codec, most-restrictive
// multi-hook merge, durable hook/* session events, and detached-run quiescence.
//
// It is a plain library (no Cordis plugin), so it registers no Loader row; the
// hook bridges own their distinct payloads, environments, matcher mode, and
// typed extension-point mappings.
package hookprotocol

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-hook-protocol"

// Package hookscodex is the Go port of DSH packages/experimental/hooks-codex
// (@deepseek-ai/dsh-hooks-codex): the Codex-dialect hook bridge — the Codex
// `hooks.json` subset, Codex-shaped stdin payloads, regex-only matchers, and
// Codex decision mapping.
package hookscodex

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-hooks-codex"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

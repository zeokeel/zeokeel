// Package subagentdshsdk is the Go port of DSH
// packages/subagent/subagent-dsh-sdk (@deepseek-ai/dsh-subagent-dsh-sdk): an
// out-of-process SDK subagent backend that drives a complete child DeepSeek
// Harness runtime in its own process over stdio JSON-RPC.
//
// This plugin uses named exports only; a default would hide its loader
// metadata (see `docs/postmortem/0001-acp-default-export-drops-inject.md`).
package subagentdshsdk

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-subagent-dsh-sdk"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

// Package agentinstructions is the Go port of DSH
// packages/context/agent-instructions (@deepseek-ai/dsh-agent-instructions):
// the workspace context loader for AGENTS.md/CLAUDE.md instruction files.
//
// Baseline instructions enter durable context before the first request;
// successful fs tool touches project nested, changed, and removed
// instructions into the inbox.
package agentinstructions

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-agent-instructions"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

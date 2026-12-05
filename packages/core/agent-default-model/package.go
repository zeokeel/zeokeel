// Package agentdefaultmodel is the Go port of DSH
// packages/core/agent-default-model (@deepseek-ai/dsh-agent-default-model):
// the `agentDefaultModel` service — the default model selection for an
// Agent created without a session-specific selection, read from volatile
// plugin config and saved through the owning profile entry.
package agentdefaultmodel

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-agent-default-model"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

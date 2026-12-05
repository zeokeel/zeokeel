// Package toolsessioncontrol is the Go port of DSH
// packages/session/tool-session-control (@deepseek-ai/dsh-tool-session-control):
// the model-facing `session_send_message` tool over `ctx.sessionController`
// and `ctx.workspaceRegistry`.
package toolsessioncontrol

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-session-control"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

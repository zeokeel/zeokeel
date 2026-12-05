// Package toolsessionlist is the Go port of DSH
// packages/session-query/tool-session-list (@deepseek-ai/dsh-tool-session-list):
// read-only paginated Workspace and Session metadata tools
// (`list_workspace`, `list_session`).
package toolsessionlist

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-session-list"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

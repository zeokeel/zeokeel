// Package deepseekchatimport is the Go port of the Host half of DSH
// packages/experimental/deepseek-chat-import
// (@deepseek-ai/dsh-deepseek-chat-import): the optional bundle that imports
// a DeepSeek chat export (chat.deepseek.com `deepseek_data-*.zip`) uploaded by
// the browser as stored Sessions in a chosen Workspace. It serves the
// owner-only upload route `/api/deepseek-chat-import/archive` and the
// `deepseekChatImport/limits` Remote. The browser half (src/client) is the
// DSH npm build collected into frontend/dist.
package deepseekchatimport

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-deepseek-chat-import"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

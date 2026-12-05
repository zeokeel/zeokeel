// Package messagequotes is the Go port of the Host half of DSH
// packages/session/message-quotes (@deepseek-ai/dsh-message-quotes): the
// browser quotation plugin. Its Host entry is an empty `apply`; the browser
// code under src/client/** ships unchanged in the embedded DSH build.
package messagequotes

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-message-quotes"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

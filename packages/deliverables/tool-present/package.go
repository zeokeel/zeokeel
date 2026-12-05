// Package toolpresent is the Go port of DSH packages/deliverables/tool-present
// (@deepseek-ai/dsh-tool-present): the scoped `present` tool that declares
// filesystem deliveries in their owning Session.
package toolpresent

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-present"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

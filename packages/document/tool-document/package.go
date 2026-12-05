// Package tooldocument is the Go port of DSH packages/document/tool-document
// (@deepseek-ai/dsh-tool-document): the model-facing Office tools that render,
// convert, and recalculate documents through the shared `officeKit` service.
package tooldocument

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-document"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

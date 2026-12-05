// Package toolcordis is the Go port of DSH packages/extensions/tool-cordis
// (@deepseek-ai/dsh-tool-cordis): read-only runtime API discovery for plugin
// development through the `cordisInspect` registry.
package toolcordis

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-cordis"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

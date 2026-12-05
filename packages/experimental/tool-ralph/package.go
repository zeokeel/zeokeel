// Package toolralph is the Go port of DSH packages/experimental/tool-ralph
// (@deepseek-ai/dsh-tool-ralph): the model-facing foreground `ralph` tool that
// runs a fixed fresh-agent loop over the workflow and subagent seams.
package toolralph

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-ralph"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

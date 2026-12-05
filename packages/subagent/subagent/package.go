// Package subagent is the Go port of DSH packages/subagent/subagent
// (@deepseek-ai/dsh-subagent): the subagent capability seam `ctx.subagents` —
// a named-provider registry, the activation manager that owns child
// execution/result delivery/resource release, durable child descriptors and
// parent catalogs, in-tree messaging, and the browser control Remote face.
//
// Providers (`@deepseek-ai/dsh-subagent-spawn-in-process`, `-fork`, and the
// stage-4 out-of-process adapters) and the model-facing consumer
// (`@deepseek-ai/dsh-tool-subagent`) are separate packages.
package subagent

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-subagent"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

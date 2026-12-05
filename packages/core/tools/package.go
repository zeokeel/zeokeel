// Package tools is the Go port of DSH packages/core/tools
// (@deepseek-ai/dsh-tools): the `tools` service (scoped tool registration,
// inclusion, restriction, guards, and root-registry selection), the shared
// execution pipeline (`tools/pre-execute`, approval, guards,
// `tools/execute`, `tools/post-execute`, `tools/result`), the batch
// scheduler, the enforced JSON Schema subset, the value-schema DSL with
// DefineTool, and the tool presentation vocabulary. The `pipeline` subpath
// entry of DSH (`@deepseek-ai/dsh-tools/pipeline`) is this same package.
package tools

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tools"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

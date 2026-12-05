// Package forge is the Go port of DSH packages/experimental/forge
// (@deepseek-ai/dsh-experimental-forge): a provider-neutral registry of code
// hosts with change requests and shared status polling.
package forge

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-forge"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

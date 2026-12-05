// Package registry is the Go port of DSH packages/typert/registry
// (@deepseek-ai/dsh-typert-registry): the `typert` service holding generated
// schemas and package reflection, local and Remote invocation descriptors,
// and the dependency-inverted lookup, Context and resource providers the
// Gateway consumes.
package registry

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	internal "github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/dsh-typert-registry"

func init() {
	internal.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

// Package bashlocal is the Go port of DSH packages/shell/bash-local
// (@deepseek-ai/dsh-bash-local): the local `ctx.shell` provider over
// `ctx.subprocess`. Public commands run as `bash -c` in a provider-managed
// range; subclasses (dsh-bash-sandbox) reuse the same mechanics with an
// explicit argv through ExecuteArgv.
package bashlocal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-bash-local"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

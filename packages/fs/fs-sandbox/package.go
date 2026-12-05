// Package fssandbox is the Go port of DSH packages/fs/fs-sandbox
// (@deepseek-ai/dsh-fs-sandbox): the sandbox-enforcing implementation of the
// `ctx.fs` seam. It embeds fs-local's *LocalFileSystem and adds only the
// per-call policy fence on the six mutations.
package fssandbox

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-fs-sandbox"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

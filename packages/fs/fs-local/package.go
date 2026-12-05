// Package fslocal is the Go port of DSH packages/fs/fs-local
// (@deepseek-ai/dsh-fs-local): the host-filesystem implementation of the
// `ctx.fs` seam. Realpath-derived target identity makes aliases share stale
// guards; writes stage an owner-only temp file and publish atomically.
package fslocal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-fs-local"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

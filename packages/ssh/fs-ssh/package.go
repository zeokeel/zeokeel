// Package fsssh is the Go port of DSH packages/ssh/fs-ssh
// (@deepseek-ai/dsh-fs-ssh): the `ctx.fs` provider that preserves remote
// identities and delegates atomic mutations to the SSH helper.
package fsssh

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-fs-ssh"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

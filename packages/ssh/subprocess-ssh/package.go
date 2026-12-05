// Package subprocessssh is the Go port of DSH packages/ssh/subprocess-ssh
// (@deepseek-ai/dsh-subprocess-ssh): the `ctx.subprocess` provider whose
// ordinary processes and PTYs run under the SSH helper, with independent
// authenticated SSH streams and helper-owned process lifetimes.
package subprocessssh

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-subprocess-ssh"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

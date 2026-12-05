// Package environmentssh is the Go port of DSH
// packages/experimental/environment-ssh (@deepseek-ai/dsh-environment-ssh):
// the SSH transport that gives one destination an execution environment through
// OpenSSH with strict host-key checking.
package environmentssh

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-environment-ssh"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

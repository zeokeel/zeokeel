// Package ssh is the Go port of DSH packages/ssh/ssh (@deepseek-ai/dsh-ssh):
// the shared OpenSSH connection (`ctx.ssh`) to one version-matched POSIX
// helper, the private length-prefixed JSON helper protocol, its strict
// schemas, TLS-PSK stream authentication, and the helper itself.
package ssh

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-ssh"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

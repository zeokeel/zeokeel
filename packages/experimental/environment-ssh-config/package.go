// Package environmentsshconfig is the Go port of DSH
// packages/experimental/environment-ssh-config
// (@deepseek-ai/dsh-environment-ssh-config): discovers the concrete Host
// aliases of a user SSH configuration and contributes each of them as an SSH
// execution environment through the single-destination SSH provider.
package environmentsshconfig

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-environment-ssh-config"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

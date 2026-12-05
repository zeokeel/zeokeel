// Package remoteaccess is the Go port of the Host half of DSH
// packages/api/remote-access (@deepseek-ai/dsh-api-remote-access): Remote
// method-level access control for non-owner Peers and the per-Peer access
// snapshot (`remoteAccess/follow`). Browser code under src/client/** is not
// ported.
package remoteaccess

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-api-remote-access"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

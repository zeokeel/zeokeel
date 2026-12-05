// Package connection is the Go port of the Host half of DSH
// packages/client/connection (@deepseek-ai/dsh-client-connection): the
// carrier-neutral RPC and exact Fetch registries, Peers, ordered credential
// verification (`connection.authentication`), the browser-trust
// Host/Origin/Fetch-Metadata fence, and the `/api` HTTP bridge mounted on
// WebServer. Browser code under src/client/** is not ported.
package connection

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-connection"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

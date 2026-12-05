// Package remoteconnection is the Go port of the Host half of DSH
// packages/client/remote-connection (@deepseek-ai/dsh-client-remote-connection):
// owner-authorized browser login through QR invitations, the private Token
// login link, and owner-approved pairing requests, including the anonymous
// HTTP surface — the durable Remote browser Cookie, QR redemption, the
// anonymous authentication page, the pairing endpoints and their generated
// script, and the `/` route. `src/client/**` is browser code and is not
// ported; see PARITY.md.
package remoteconnection

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-remote-connection"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

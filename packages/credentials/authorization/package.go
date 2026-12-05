// Package authorization is the Go port of DSH
// packages/credentials/authorization (@deepseek-ai/dsh-authorization): the
// `authorization` capability seam that runs credential-obtaining flows
// (open this page, paste that code, pick an account) one attempt per key.
package authorization

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-authorization"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

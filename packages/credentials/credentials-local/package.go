// Package credentialslocal is the Go port of DSH
// packages/credentials/credentials-local (@deepseek-ai/dsh-credentials-local):
// the file-backed `credentials` provider over `<harness home>/.credentials.yaml`,
// layered over the launch environment. The document it writes is
// byte-compatible with the one DSH writes, so the two products read and write
// each other's file.
package credentialslocal

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-credentials-local"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

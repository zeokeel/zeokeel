// Package remotes is the Go port of the Host half of DSH packages/api/remotes
// (@deepseek-ai/dsh-api-remotes): the application-selected forwarded Cordis
// event source registered with the Gateway. Browser code under src/client/**
// is not ported.
package remotes

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-api-remotes"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

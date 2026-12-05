// Package authenticationtoken is the Go port of DSH
// packages/host/authentication-token (@deepseek-ai/dsh-host-authentication-token):
// the default launch-token authentication provider, its signed browser and
// API Cookies, the root token exchange, the `/connect` API exchange, and the
// signed `dsh web` entry URL.
package authenticationtoken

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-authentication-token"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

// Package authenticationdesktop is the Go port of DSH
// packages/host/authentication-desktop
// (@deepseek-ai/dsh-host-authentication-desktop): Desktop's private
// credential verifier, registered as an ordinary Connection provider.
package authenticationdesktop

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-authentication-desktop"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

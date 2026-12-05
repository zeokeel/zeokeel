// Package uitheme is the Go port of the Host half of DSH
// packages/client/ui-theme (@deepseek-ai/dsh-client-ui-theme): the live theme
// and typography Config projected to the browser and the pre-plugin palette
// rows it contributes to every index render. Browser code under
// src/client/** ships as the embedded DSH build.
package uitheme

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-theme"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

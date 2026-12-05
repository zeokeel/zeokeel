// Package directorypickerauto is the Go port of DSH
// packages/host/directory-picker-auto
// (@deepseek-ai/dsh-host-directory-picker-auto): the adaptive chooser of the
// directory-picker seam.
package directorypickerauto

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-directory-picker-auto"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

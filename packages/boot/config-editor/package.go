// Package configeditor is the Go port of DSH packages/boot/config-editor
// (@deepseek-ai/dsh-config-editor): persistent edits to the active profile's
// plugin configuration (`ctx.configEditor`), serialized with Loader hot
// reload.
package configeditor

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-config-editor"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

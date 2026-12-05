// Package settings is the Go port of DSH packages/settings/settings
// (@deepseek-ai/dsh-settings): schema-derived plugin configuration forms
// (`ctx.settings`) projected from the profile's Loader entries, with
// path-addressed edits persisted through `ctx.configEditor`.
package settings

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-settings"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

// Package hostplugininventory is the Go port of DSH
// packages/host/plugin-inventory (@deepseek-ai/dsh-host-plugin-inventory): the
// read-only Remote projection of the current Cordis Loader plugin entries.
package hostplugininventory

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-plugin-inventory"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

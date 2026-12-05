// Package openinapp is the Go port of DSH packages/host/open-in-app
// (@deepseek-ai/dsh-host-open-in-app): the host half of open-in-app — owner
// routes serving the resolved application catalog, per-application icons,
// and the launch endpoint.
package openinapp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-open-in-app"

// SharedEntry is the browser-safe `./shared` subpath export.
const SharedEntry = PackageName + "/shared"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

// Package loggerconsole is the Go port of DSH vendor/logger-console
// (@deepseek-ai/cordis-plugin-logger-console): a console exporter for the
// Cordis logger service.
package loggerconsole

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/cordis-plugin-logger-console"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

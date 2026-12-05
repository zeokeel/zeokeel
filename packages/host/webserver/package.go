// Package webserver is the Go port of DSH packages/host/webserver
// (@deepseek-ai/dsh-host-webserver): the browser HTTP carrier — named-route
// and upgrade registration, an optional TLS listener, structured index
// injections and raw index taps, and the single fallback seat.
package webserver

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-webserver"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

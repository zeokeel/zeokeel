// Package inspector is the Go port of DSH packages/experimental/inspector
// (@deepseek-ai/dsh-experimental-inspector): the optional, experimental
// cross-realm Chrome DevTools Protocol hub that lets the Host inspect its own
// Cordis topology and the browser Client's runtime.
//
// The Host face owns the Inspector Worker (an in-process assembly of the
// loopback HTTP/CDP endpoint, the source registry, and the Cordis tree store),
// exposes the `inspector` Cordis service, injects the browser bootstrap, serves
// the authenticated DevTools routes, and optionally captures outbound HTTP.
//
// The browser half (`src/client/**`) ships unchanged in the embedded DSH build;
// this package owns the Host and Worker TS sources only.
package inspector

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-inspector"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

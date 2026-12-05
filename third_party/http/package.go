// Package http is the Go port of DSH vendor/http
// (@deepseek-ai/cordis-plugin-http): the `http` client service — requests
// through the `http/fetch` waterfall (with built-in `file:` and `data:` URL
// handlers), response decoders, proxy factories, and WebSocket connections
// through the `http/websocket` waterfall, every side effect owned by the
// calling fiber.
package http

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/cordis-plugin-http"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

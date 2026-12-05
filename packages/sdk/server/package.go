// Package sdkserver is the Go port of DSH packages/sdk/server
// (@deepseek-ai/dsh-sdk-jsonrpc-server): the stdio JSON-RPC server plugin
// out-of-process DeepSeek Harness SDK clients drive.
//
// The selected dsh profile decides whether to load it; see bundle/sdk-app.
// Stdout is reserved for protocol frames, so the tree must not load a stdout
// logger. The plugin answers `shutdown`, disposes the complete root runtime, and
// exits 0; the app bin owns EOF and signal exits.
package sdkserver

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports; it is also
// the Loader row name.
const PackageName = "@deepseek-ai/dsh-sdk-jsonrpc-server"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

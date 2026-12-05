// Package clientuiconnectors is the Go port of the Host half of DSH
// packages/experimental/client-ui-connectors
// (@deepseek-ai/dsh-client-ui-connectors): the `connectors` service that the
// Plugins page's Connectors tab streams the custom MCP server rows of the
// profile's composition from and changes one through. The browser half is the
// published DSH client bundle.
package clientuiconnectors

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-connectors"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

// Package acpapp is the Go port of DSH packages/bundle/acp-app
// (@deepseek-ai/dsh-acp-app): the ACP profile bundle. Its patch rows are Rows;
// its runtime entry is the `acp-app-startup` row implemented in index.go.
package acpapp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports; it is also the
// startup row's Loader name.
const PackageName = "@deepseek-ai/dsh-acp-app"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

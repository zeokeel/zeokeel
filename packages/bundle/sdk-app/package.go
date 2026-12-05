// Package sdkapp is the Go port of DSH packages/bundle/sdk-app
// (@deepseek-ai/dsh-sdk-app): the SDK profile bundle. Its patch rows are Rows;
// its runtime entry is the `sdk-app-startup` row implemented in index.go.
package sdkapp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports; it is also the
// startup row's Loader name.
const PackageName = "@deepseek-ai/dsh-sdk-app"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

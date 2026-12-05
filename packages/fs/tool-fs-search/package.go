// Package toolfssearch is the Go port of DSH packages/fs/tool-fs-search
// (@deepseek-ai/dsh-tool-fs-search): the model-facing filesystem discovery
// tool suite (`glob`, `grep`) over the packaged ripgrep binary, executed
// through the subprocess seam.
package toolfssearch

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-fs-search"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

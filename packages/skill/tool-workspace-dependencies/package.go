// Package toolworkspacedependencies is the Go port of DSH
// packages/skill/tool-workspace-dependencies
// (@deepseek-ai/dsh-tool-workspace-dependencies): the model-facing query for a
// bundled Python, Node.js, and pnpm payload, used in place or installed under
// the Harness home.
package toolworkspacedependencies

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-workspace-dependencies"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

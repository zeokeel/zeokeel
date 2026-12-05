// Package tooltodo is the Go port of DSH packages/todo/tool-todo
// (@deepseek-ai/dsh-tool-todo): the model-facing `todo_write` whole-list
// replacement tool, the `todos` Session projection, and the optional
// stale-list reminder.
package tooltodo

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-todo"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

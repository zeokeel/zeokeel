// Package toolstrreplaceeditor is the Go port of DSH
// packages/fs/tool-str-replace-editor (@deepseek-ai/dsh-tool-str-replace-editor):
// the model-facing `str_replace_editor` tool over the Harness filesystem seam.
package toolstrreplaceeditor

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-str-replace-editor"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

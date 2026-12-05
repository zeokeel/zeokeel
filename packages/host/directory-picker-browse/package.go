// Package directorypickerbrowse is the Go port of DSH
// packages/host/directory-picker-browse
// (@deepseek-ai/dsh-host-directory-picker-browse): the browse backend of the
// directory-picker seam.
package directorypickerbrowse

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-directory-picker-browse"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

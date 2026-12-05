// Package directorypickernative is the Go port of DSH
// packages/host/directory-picker-native
// (@deepseek-ai/dsh-host-directory-picker-native): the native backend of the
// directory-picker seam.
package directorypickernative

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-directory-picker-native"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

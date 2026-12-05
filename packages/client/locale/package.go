// Package locale is the Go port of the Host half of DSH packages/client/locale
// (@deepseek-ai/dsh-client-locale): the live locale preference projected to
// the browser. The browser half (src/client/**, dictionaries) ships unchanged
// from the embedded npm build.
package locale

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	internal "github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name and the Loader row name.
const PackageName = "@deepseek-ai/dsh-client-locale"

func init() {
	internal.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

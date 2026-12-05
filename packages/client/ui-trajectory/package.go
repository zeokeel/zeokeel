// Package uitrajectory is the Go port of the Host half of DSH
// packages/client/ui-trajectory (@deepseek-ai/dsh-client-ui-trajectory): the
// `sessionToolResults` inspector retaining tool values only for live Session
// instances, served through the `toolResults` Remote namespace. The browser
// half (src/client/**) ships as the embedded DSH build.
package uitrajectory

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	internal "github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/dsh-client-ui-trajectory"

func init() {
	internal.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

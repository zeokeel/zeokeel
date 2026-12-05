// Package uisessionstatus is the Go port of the Host half of DSH
// packages/client/ui-session-status
// (@deepseek-ai/dsh-client-ui-session-status): Host-authoritative Session
// reading records, kept in memory, and the `sessionStatus` Remote service.
// The browser half (src/client/**) ships as the embedded DSH build.
package uisessionstatus

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	internal "github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name.
const PackageName = "@deepseek-ai/dsh-client-ui-session-status"

func init() {
	internal.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

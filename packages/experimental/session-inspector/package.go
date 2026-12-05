// Package sessioninspector is the Host half of DSH
// packages/experimental/session-inspector
// (@deepseek-ai/dsh-experimental-session-inspector): the Session log inspector
// contribution of the `inspector-profile` bundle. Its Host entry is DSH's
// inert `export function apply(): void {}` ("Session inspection belongs to the
// Client"), so the Loader row mounts as an active no-op fiber; the browser
// half ships unchanged in the embedded DSH build and reads the raw session log
// through the regular client APIs.
package sessioninspector

import "github.com/zeokeel/zeokeel/internal/registry"

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-session-inspector"

func init() {
	registry.RegisterBrowserOnly(PackageName)
}

// Package clientuistats is the Host half of DSH
// packages/experimental/client-ui-stats
// (@deepseek-ai/dsh-experimental-client-ui-stats): the browser-only
// performance view of the `inspector-profile` bundle. Its Host entry is DSH's
// inert `export function apply(): void {}` ("Provides no host-side behavior"),
// so the Loader row mounts as an active no-op fiber; the browser half ships
// unchanged in the embedded DSH build and derives its tables from the session
// events the host already records.
package clientuistats

import "github.com/zeokeel/zeokeel/internal/registry"

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-client-ui-stats"

func init() {
	registry.RegisterBrowserOnly(PackageName)
}

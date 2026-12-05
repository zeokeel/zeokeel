// Package clientuireadaloud is the Host half of DSH
// packages/experimental/client-ui-read-aloud
// (@deepseek-ai/dsh-client-ui-read-aloud): the optional browser read-aloud
// contribution. Its Host entry is DSH's empty `export function apply() {}`
// ("Browser behavior is provided by the client export"), so the Loader row
// mounts as an active no-op fiber; the browser half ships unchanged in the
// embedded DSH build and talks to the `readAloud` Remote namespace.
package clientuireadaloud

import "github.com/zeokeel/zeokeel/internal/registry"

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-read-aloud"

func init() {
	registry.RegisterBrowserOnly(PackageName)
}

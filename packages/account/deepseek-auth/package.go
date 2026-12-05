// Package deepseekauth is the Go port of DSH packages/account/deepseek-auth
// (@deepseek-ai/dsh-deepseek-auth): DeepSeek request authentication
// (`ctx.deepseekAuth`). DeepSeek APIs accept two kinds of credential, the API
// key and the account sign-in; a consumer names the kinds its API accepts and
// the billing its settings choose, and this service orders the kinds, binds
// each to the deployment its credential belongs to, and releases the request
// headers of the first kind that has a credential.
package deepseekauth

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-deepseek-auth"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

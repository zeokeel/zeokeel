// Package deepseekaccount is the Go port of DSH packages/account/deepseek-account
// (@deepseek-ai/dsh-deepseek-account): the DeepSeek account service
// (`ctx.deepseekAccount`, Remote namespace `account`) — browser sign-in with
// PKCE over a loopback callback, the stored account grant, Platform profile /
// wallet / notification reads, sign-out with background revocation, and the
// request credential released to inference destinations.
package deepseekaccount

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-deepseek-account"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

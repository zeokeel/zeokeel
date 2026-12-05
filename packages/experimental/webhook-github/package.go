// Package webhookgithub is the Go port of DSH
// packages/experimental/webhook-github (@deepseek-ai/dsh-webhook-github): a
// signed GitHub HTTP webhook adapter for the provider-neutral webhook runtime.
package webhookgithub

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-webhook-github"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

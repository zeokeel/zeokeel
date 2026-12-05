// Package uiconversation is the Go port of the Host half of DSH
// packages/client/ui-conversation (@deepseek-ai/dsh-client-ui-conversation): the browser conversation preferences (live Config projected to the browser).
// Browser code under src/client/** ships as the embedded DSH build.
package uiconversation

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-client-ui-conversation"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

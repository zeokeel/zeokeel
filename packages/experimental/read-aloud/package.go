// Package readaloud is the Go port of DSH packages/experimental/read-aloud
// (@deepseek-ai/dsh-read-aloud): the `readAloud` Remote controller that plans
// and paces read-aloud of finalized assistant replies through
// `ctx.textToSpeech`.
package readaloud

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-read-aloud"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

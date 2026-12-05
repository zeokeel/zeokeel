// Package apispeechtotext is the Go port of DSH
// packages/experimental/api-speech-to-text
// (@deepseek-ai/dsh-experimental-api-speech-to-text): authenticated,
// cancellation-aware Client access to the speech capability through the
// `speech/*` Remote methods of `ctx.speechController`.
package apispeechtotext

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-api-speech-to-text"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

// Package texttospeech is the Go port of DSH packages/experimental/text-to-speech
// (@deepseek-ai/dsh-text-to-speech): the `ctx.textToSpeech` registry of speech
// synthesis providers with explicit routing and the saved voice preference.
package texttospeech

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-text-to-speech"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

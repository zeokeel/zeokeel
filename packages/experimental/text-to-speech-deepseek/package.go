// Package texttospeechdeepseek is the Go port of DSH
// packages/experimental/text-to-speech-deepseek
// (@deepseek-ai/dsh-text-to-speech-deepseek): the optional DeepSeek cloud
// synthesizer registered as `deepseek-tts` with `ctx.textToSpeech`.
package texttospeechdeepseek

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-text-to-speech-deepseek"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

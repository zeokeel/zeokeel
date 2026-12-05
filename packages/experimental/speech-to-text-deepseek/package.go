// Package speechtotextdeepseek is the Go port of DSH
// packages/experimental/speech-to-text-deepseek
// (@deepseek-ai/dsh-speech-to-text-deepseek): the optional DeepSeek cloud
// recognizer `deepseek-asr`, registered with `ctx.speechToText`.
package speechtotextdeepseek

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-speech-to-text-deepseek"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

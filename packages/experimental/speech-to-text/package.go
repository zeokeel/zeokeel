// Package speechtotext is the Go port of DSH packages/experimental/speech-to-text
// (@deepseek-ai/dsh-experimental-speech-to-text): the `ctx.speechToText`
// registry of named speech recognition providers, with explicit routing, a
// persisted selection and provider-owned preparation.
package speechtotext

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-speech-to-text"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

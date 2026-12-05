// Package speechtotextsensevoice is the Go port of DSH
// packages/experimental/speech-to-text-sensevoice
// (@deepseek-ai/dsh-experimental-speech-to-text-sensevoice): the optional
// local SenseVoice recognizer, which prepares verified ONNX models on demand
// and runs inference in one managed, authenticated loopback worker process.
//
// The native sherpa-onnx inference DSH loads in that worker
// (`src/inference.ts`, `src/worker.ts`) is not part of this build; see
// PARITY.md.
package speechtotextsensevoice

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-speech-to-text-sensevoice"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

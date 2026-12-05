// Package clientuivoiceinput is the Host half of DSH
// packages/experimental/client-ui-voice-input
// (@deepseek-ai/dsh-experimental-client-ui-voice-input): the optional browser
// voice-input contribution. Its Host entry is DSH's empty
// `export function apply() {}` ("Host marker for the optional browser voice
// input contribution"), so the Loader row mounts as an active no-op fiber; the
// browser half ships unchanged in the embedded DSH build and calls the
// `speech` Remote namespace of `@deepseek-ai/dsh-experimental-api-speech-to-text`.
package clientuivoiceinput

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-client-ui-voice-input"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

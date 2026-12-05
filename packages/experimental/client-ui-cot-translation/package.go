// Package cottranslation is the Go port of the Host half of DSH
// packages/experimental/client-ui-cot-translation
// (@deepseek-ai/dsh-experimental-client-ui-cot-translation): the
// `cotTranslation` Remote service that translates displayed reasoning
// through the `translator` service. Browser code under src/client/** ships as
// the embedded DSH build.
package cottranslation

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-client-ui-cot-translation"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

// Port of DSH packages/test-support/llm-replay/package.json.
//
// Keyless snapshot-test LLM replay: the Loader row that replaces the model
// route with recorded Session streams. Unlike its sibling test-support
// packages this one *is* a Loader row (DSH snapshot profiles mount
// `@deepseek-ai/dsh-llm-replay`), so it registers with the compile-time
// registry like any other row. It is still not a product row: no shipped
// bundle references it.
package llmreplay

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-llm-replay"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

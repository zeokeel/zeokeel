// Port of DSH packages/spill/spill/src/index.ts.
//
// Service Definition for the spill storage capability seam
// (`ctx.spillStore`): persist oversized text and return a model-facing
// locator plus retrieval guidance. It owns no retention policy, no
// tool-result replacement, and no retrieval or search API.

package spill

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ServiceName is the Cordis service name (`ctx.spillStore`).
const ServiceName = "spillStore"

// SpillStore is the abstract spill storage service. Implementations
// register as `spillStore` (one per context).
//
// SaveText persists the FULL content verbatim and returns an opaque locator,
// exact byte length, and retrieval guidance; storage is scoped by the
// owner's session in a private location under a name derived from (never
// equal to) the suggested name; it fails on a real storage failure.
type SpillStore interface {
	SaveText(ctx context.Context, input SaveTextSpill) (SpillRef, error)
}

// Key resolves `ctx.spillStore`.
var Key = cordis.NewServiceKey[SpillStore](ServiceName)

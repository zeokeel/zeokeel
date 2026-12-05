// Port of DSH packages/session/session-format-v1-to-v2/src/index.ts.
//
// Frozen released-v1 physical codec and assistant-stream migration into v2.

package sessionformatv1tov2

import v0 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"

// ReleasedV1SessionFormatCodec re-exports the released-v1 codec owned by v0-to-v1.
var ReleasedV1SessionFormatCodec = v0.ReleasedV1SessionFormatCodec

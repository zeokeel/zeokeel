// Port of DSH packages/session/session-format-v2-to-v3/src/index.ts.
//
// Released-V2 codec and streaming system, canonical-envelope, and PTC migration into V3.

package sessionformatv2tov3

import v1 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"

// ReleasedV2SessionFormatCodec re-exports the released-v2 codec owned by v1-to-v2.
var ReleasedV2SessionFormatCodec = v1.ReleasedV2SessionFormatCodec

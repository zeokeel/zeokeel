// Go-only: the cross-package imports DSH takes from
// @deepseek-ai/dsh-session-format-v2-to-v3 (which itself re-exports the
// released-v2 codec owned by v1-to-v2).

package sessionformatv3tov4

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v1tov2 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"
	v2tov3 "github.com/zeokeel/zeokeel/packages/session/session-format-v2-to-v3"
)

// releasedV2Codec is `releasedV2SessionFormatCodec` (owned by v1-to-v2,
// re-exported by v2-to-v3).
var releasedV2Codec = v1tov2.ReleasedV2SessionFormatCodec

// ReleasedV3SessionFormatCodec re-exports the released-v3 codec owned by v2-to-v3.
var ReleasedV3SessionFormatCodec = v2tov3.ReleasedV3SessionFormatCodec

func assertReleasedV3Header(header sf.Header) error { return v2tov3.AssertReleasedV3Header(header) }

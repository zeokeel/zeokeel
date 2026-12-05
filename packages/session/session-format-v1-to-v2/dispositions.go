// Port of DSH packages/session/session-format-v1-to-v2/src/dispositions.ts.

package sessionformatv1tov2

import (
	"sort"

	v0 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"
)

// ReleasedV2EventDispositions is the exact top-level event and payload-member
// inventory frozen for released v2.
var ReleasedV2EventDispositions = func() map[string]v0.ReleasedV0PayloadDisposition {
	out := map[string]v0.ReleasedV0PayloadDisposition{}
	for typ, d := range v0.ReleasedV0EventDispositions {
		if typ != "assistant/chunk" && typ != "assistant/message" &&
			typ != "session-log-deepseek/delivery-accepted" && typ != "session/end-seed" {
			out[typ] = d
		}
	}
	out["assistant/attempt"] = v0.DefineReleasedPayloadDisposition([]string{"turn", "step", "stream"}, nil, nil)
	out["assistant/message"] = v0.DefineReleasedPayloadDisposition(
		[]string{"turn", "step", "message", "stream"},
		[]string{"usage", "interrupted"}, nil)
	out["session-log-deepseek/delivery-accepted"] = v0.DefineReleasedPayloadDisposition(
		[]string{"sessionId", "throughSeq"},
		[]string{"sessionFormatVersion"}, nil)
	out["session/end-seed"] = v0.DefineReleasedPayloadDisposition(nil, []string{"inherited"}, nil)
	return out
}()

// ReleasedV2EventTypes is the stable sorted released-v2 event inventory.
var ReleasedV2EventTypes = func() []string {
	out := make([]string, 0, len(ReleasedV2EventDispositions))
	for typ := range ReleasedV2EventDispositions {
		out = append(out, typ)
	}
	sort.Slice(out, func(i, j int) bool { return localeCompareEN(out[i], out[j]) < 0 })
	return out
}()

// localeCompareEN orders event names like `localeCompare(…, 'en')` for the
// admitted vocabulary (lowercase ASCII letters, digits, '-', '/', '_'): ICU
// root collation orders punctuation before digits before letters, with '_'
// before '-' before '/'.
func localeCompareEN(a, b string) int {
	weight := func(c byte) int {
		switch {
		case c == '_':
			return 1
		case c == '-':
			return 2
		case c == '/':
			return 3
		case c >= '0' && c <= '9':
			return 10 + int(c-'0')
		case c >= 'a' && c <= 'z':
			return 30 + int(c-'a')
		case c >= 'A' && c <= 'Z':
			return 30 + int(c-'A')
		}
		return 100 + int(c)
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		if wa, wb := weight(a[i]), weight(b[i]); wa != wb {
			return wa - wb
		}
	}
	return len(a) - len(b)
}

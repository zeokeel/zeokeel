// Go-only glue for the workflow-ptc host: JS-compatible URI encoding, numeric
// predicates, and slice identity (no DSH counterpart file).

package workflowptc

import (
	"math"
	"reflect"
	"strings"
)

// uriComponentUnreserved are the characters JS `encodeURIComponent` leaves
// unescaped.
const uriComponentUnreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.!~*'()"

// encodeURIComponent implements JavaScript's encodeURIComponent over UTF-8.
func encodeURIComponent(value string) string {
	var builder strings.Builder
	for _, b := range []byte(value) {
		if strings.IndexByte(uriComponentUnreserved, b) >= 0 {
			builder.WriteByte(b)
			continue
		}
		builder.WriteByte('%')
		const hex = "0123456789ABCDEF"
		builder.WriteByte(hex[b>>4])
		builder.WriteByte(hex[b&0x0f])
	}
	return builder.String()
}

// isFinite reports whether number is finite (JS `Number.isFinite` for a
// float64).
func isFinite(number float64) bool {
	return !math.IsNaN(number) && !math.IsInf(number, 0)
}

// isNonFinite is the negation used by the materializer.
func isNonFinite(number float64) bool { return !isFinite(number) }

// sliceIdentity returns an identity key for one slice value.
func sliceIdentity(value []any) any {
	if len(value) == 0 {
		return reflect.ValueOf(value).Pointer()
	}
	return reflect.ValueOf(value).Pointer()
}

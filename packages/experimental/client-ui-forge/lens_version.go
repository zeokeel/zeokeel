// Port of DSH packages/experimental/client-ui-forge/src/lens-version.ts:
// the version of a diff's files that a lens request names.

package clientuiforge

import (
	"strconv"
	"unicode/utf16"
)

// LensVersion names the files of one diff: equal versions describe the same
// paths with the same changes in the same order. It is cyrb53 folded over each
// path and change digest, as 14 hexadecimal digits.
func LensVersion(files []ForgeLensFile) string {
	return lensVersionOf(func(yield func(string) bool) {
		for _, file := range files {
			for _, text := range []string{file.Path, "\u0000", file.Digest, "\u0001"} {
				if !yield(text) {
					return
				}
			}
		}
	})
}

// lensVersionOf hashes the texts a file list yields in order.
func lensVersionOf(yield func(func(string) bool)) string {
	hash := cyrb53(yield)
	high := uint64(hash) >> 32
	low := uint64(uint32(hash))
	value := (high&2097151)<<32 | low
	hexed := strconv.FormatUint(value, 16)
	for len(hexed) < 14 {
		hexed = "0" + hexed
	}
	return hexed
}

// cyrb53 is DSH's two-lane 53-bit hash over the UTF-16 code units of each text.
func cyrb53(yield func(func(string) bool)) uint64 {
	h1, h2 := uint32(0xdeadbeef), uint32(0x41c6ce57)
	yield(func(text string) bool {
		for _, code := range utf16.Encode([]rune(text)) {
			h1 = imul(h1^uint32(code), 2654435761)
			h2 = imul(h2^uint32(code), 1597334677)
		}
		return true
	})
	h1 = imul(h1^(h1>>16), 2246822507) ^ imul(h2^(h2>>13), 3266489909)
	h2 = imul(h2^(h2>>16), 2246822507) ^ imul(h1^(h1>>13), 3266489909)
	return uint64(h2)<<32 | uint64(h1)
}

// imul is JavaScript's Math.imul: a 32-bit wrapping multiplication.
func imul(a, b uint32) uint32 {
	return uint32(int64(int32(a)) * int64(int32(b)))
}

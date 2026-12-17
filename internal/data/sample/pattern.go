package sample

import (
	"math/rand/v2"

	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

// fromPattern 生成匹配 JSON Schema pattern 的字符串，并满足 minLen / maxLen（实现见 jsonfmt.PatternString）。
func fromPattern(r *rand.Rand, pattern string, minLen, maxLen int) (string, bool) {
	return jsonfmt.PatternString(r, pattern, minLen, maxLen)
}

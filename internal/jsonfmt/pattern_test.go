package jsonfmt

import (
	"math/rand/v2"
	"regexp"
	"testing"
	"unicode/utf8"
)

// 常见 pattern（手机号、编号前缀、邮编、字符类与量词）都能生成匹配的示例，且结果确定。
func TestPatternExample(t *testing.T) {
	for _, c := range []struct {
		pattern        string
		minLen, maxLen int
	}{
		{`^1[3-9]\d{9}$`, 0, 0},
		{`^PO-\d{6}$`, 0, 0},
		{`^\d{6}$`, 6, 6},
		{`^[A-Z]{2}-\d{3,5}$`, 0, 0},
		{`^(CN|US)[0-9]+$`, 0, 0},
		{`^[a-z]+$`, 5, 6},
		{`^\+?\d{7,15}$`, 0, 0},
		{`[\x{4e00}-\x{9fa5}]{2,4}`, 0, 0},
	} {
		s, ok := PatternExample(c.pattern, c.minLen, c.maxLen)
		if !ok || !regexp.MustCompile(c.pattern).MatchString(s) {
			t.Errorf("%s: %q %v", c.pattern, s, ok)
		}
		if n := utf8.RuneCountInString(s); (c.minLen > 0 && n < c.minLen) || (c.maxLen > 0 && n > c.maxLen) {
			t.Errorf("%s: 长度 %d", c.pattern, n)
		}
		if again, _ := PatternExample(c.pattern, c.minLen, c.maxLen); again != s {
			t.Errorf("%s: 结果不确定 %q / %q", c.pattern, s, again)
		}
	}
	// 无法编译、长度约束与模式矛盾时返回 false。
	for _, c := range []struct {
		pattern        string
		minLen, maxLen int
	}{{`(?<=a)b`, 0, 0}, {`^\d{6}$`, 0, 3}, {`^a$`, 2, 0}} {
		if s, ok := PatternExample(c.pattern, c.minLen, c.maxLen); ok {
			t.Errorf("%s 应失败，得到 %q", c.pattern, s)
		}
	}
}

func TestPatternString(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 7))
	for range 50 {
		s, ok := PatternString(r, `^[A-Z]{2}-\d{3}$`, 0, 0)
		if !ok || !regexp.MustCompile(`^[A-Z]{2}-\d{3}$`).MatchString(s) {
			t.Fatalf("%q %v", s, ok)
		}
	}
}

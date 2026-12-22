package jsonfmt

import (
	"math/rand/v2"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode/utf8"
)

// PatternExample 为字符串字段的 pattern 确定地生成一个示例值（能力示例、示例数据生成用，第 10.1.1 节）。
// 支持常见写法：字面量前缀、字符类、\d \w、量词、分组与选择；无法编译或无法满足长度约束时返回 false，
// 此时应由 DSL 作者在字段中提供 examples。
func PatternExample(pattern string, minLen, maxLen int) (string, bool) {
	return PatternString(rand.New(rand.NewPCG(1, 2)), pattern, minLen, maxLen)
}

// maxPatternLen 是按 pattern 生成的字符串的长度上限。
const maxPatternLen = 4096

// PatternString 生成匹配 JSON Schema pattern 的字符串（遍历 regexp/syntax 语法树），并满足 minLen / maxLen（按字符计，0 表示不限）。
// 模式无法解析或多次尝试仍不满足时返回 false。
func PatternString(r *rand.Rand, pattern string, minLen, maxLen int) (string, bool) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", false
	}
	tree, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return "", false
	}
	tree = tree.Simplify()
	// 无上限的重复（*、+、{n,}）最多多取 open 次；有长度下限时放宽，使较长的串也能生成。
	if minLen > maxPatternLen {
		return "", false // 不按声明分配内存（ADR-508）
	}
	open := 3
	if minLen > 0 {
		open = max(open, minLen+2)
		if maxLen > 0 {
			open = max(3, maxLen)
		}
	}
	open = min(open, maxPatternLen+2)
	for range 20 {
		var b strings.Builder
		walk(r, tree, &b, open)
		s := b.String()
		n := utf8.RuneCountInString(s)
		if (minLen > 0 && n < minLen) || (maxLen > 0 && n > maxLen) || !re.MatchString(s) {
			continue
		}
		return s, true
	}
	return "", false
}

func walk(r *rand.Rand, re *syntax.Regexp, b *strings.Builder, open int) {
	switch re.Op {
	case syntax.OpLiteral:
		for _, c := range re.Rune {
			b.WriteRune(c)
		}
	case syntax.OpCharClass:
		b.WriteRune(classRune(r, re.Rune))
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		b.WriteRune(rune('a' + r.IntN(26)))
	case syntax.OpCapture:
		walk(r, re.Sub[0], b, open)
	case syntax.OpConcat:
		for _, s := range re.Sub {
			walk(r, s, b, open)
		}
	case syntax.OpAlternate:
		walk(r, re.Sub[r.IntN(len(re.Sub))], b, open)
	case syntax.OpStar:
		repeat(r, re.Sub[0], b, 0, open, open)
	case syntax.OpPlus:
		repeat(r, re.Sub[0], b, 1, open+1, open)
	case syntax.OpQuest:
		repeat(r, re.Sub[0], b, 0, 1, open)
	case syntax.OpRepeat:
		hi := re.Max
		if hi < 0 {
			hi = re.Min + open
		}
		repeat(r, re.Sub[0], b, re.Min, hi, open)
	}
	// 锚点、单词边界、空匹配不产生字符。
}

func repeat(r *rand.Rand, re *syntax.Regexp, b *strings.Builder, lo, hi, open int) {
	n := lo
	if hi > lo {
		n += r.IntN(hi - lo + 1)
	}
	for range n {
		walk(r, re, b, open)
	}
}

// classRune 从字符类（成对的区间）中取一个字符：优先可打印 ASCII 与常用汉字区间，避免控制字符。
func classRune(r *rand.Rand, ranges []rune) rune {
	type span struct{ lo, hi rune }
	var good []span
	for i := 0; i+1 < len(ranges); i += 2 {
		lo, hi := ranges[i], ranges[i+1]
		for _, w := range []span{{0x21, 0x7E}, {0x4E00, 0x9FA5}} {
			a, z := max(lo, w.lo), min(hi, w.hi)
			if a <= z {
				good = append(good, span{a, z})
			}
		}
	}
	if len(good) == 0 {
		if len(ranges) == 0 {
			return 'a'
		}
		return ranges[0]
	}
	s := good[r.IntN(len(good))]
	return s.lo + rune(r.IntN(int(s.hi-s.lo)+1))
}

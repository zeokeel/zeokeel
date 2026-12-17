package platform

import (
	"strings"
	"unicode"
)

// 记忆关键词切分（第 21.14.2 节，ADR-257）：不用向量库、不引入分词依赖。
//
//   - 连续汉字（及其他非空格分词文字）按相邻两字切分；只有一个字时保留该字；
//   - 字母与数字按连续片段成词并转小写；
//   - 其余字符（标点、空白、符号）作为分隔；结果去重保序。
//
// 写入时以空格连接存 to_tsvector('simple', …)；查询时同样切分后以 | 组成 to_tsquery('simple', …)。
// 词项只含字母、数字与汉字，不会带入 tsquery 运算符。

const agentMemoryMaxQueryTerms = 64

func isAgentMemoryHan(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

// agentMemoryTerms 返回文本的关键词项（去重保序）。
func agentMemoryTerms(s string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(t string) {
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		out = append(out, t)
	}
	var han []rune
	var word []rune
	flushHan := func() {
		switch len(han) {
		case 0:
		case 1:
			add(string(han))
		default:
			for i := 0; i+1 < len(han); i++ {
				add(string(han[i : i+2]))
			}
		}
		han = han[:0]
	}
	flushWord := func() {
		if len(word) > 0 {
			add(strings.ToLower(string(word)))
			word = word[:0]
		}
	}
	for _, r := range s {
		switch {
		case isAgentMemoryHan(r):
			flushWord()
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			word = append(word, r)
		default:
			flushHan()
			flushWord()
		}
	}
	flushHan()
	flushWord()
	return out
}

// agentMemoryTSText 是写入 to_tsvector('simple', …) 的文本。
func agentMemoryTSText(s string) string {
	return strings.Join(agentMemoryTerms(s), " ")
}

// agentMemoryTSQuery 是 to_tsquery('simple', …) 的查询串（OR）；没有词项时为空串。
func agentMemoryTSQuery(s string) string {
	terms := agentMemoryTerms(s)
	if len(terms) > agentMemoryMaxQueryTerms {
		terms = terms[:agentMemoryMaxQueryTerms]
	}
	return strings.Join(terms, " | ")
}

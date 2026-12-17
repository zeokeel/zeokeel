package search

import "unicode"

// 摘要参数（第 13.2.3 节第 4 步）：命中词前后各 60 个字符；命中词用【】标记。
const (
	snippetContext = 60
	HighlightOpen  = "【"
	HighlightClose = "】"
)

// Snippet 由应用层从匹配行的原文生成摘要：按查询分词结果定位第一个命中的词（不区分大小写），
// 截取前后各 60 个字符并标记命中词。不使用 ts_headline（simple 配置无法定位中文词）。未命中时返回开头 120 个字符。
func Snippet(content string, tokens []string) string {
	rs := []rune(content)
	low := make([]rune, len(rs))
	for i, r := range rs {
		low[i] = unicode.ToLower(r)
	}
	start, end := -1, -1
	for _, tok := range tokens {
		t := []rune(tok)
		for i := range t {
			t[i] = unicode.ToLower(t[i])
		}
		if i := indexRunes(low, t); i >= 0 && (start < 0 || i < start) {
			start, end = i, i+len(t)
		}
	}
	if start < 0 {
		if len(rs) > 2*snippetContext {
			return string(rs[:2*snippetContext]) + "…"
		}
		return content
	}
	from, to := max(0, start-snippetContext), min(len(rs), end+snippetContext)
	out := ""
	if from > 0 {
		out = "…"
	}
	out += string(rs[from:start]) + HighlightOpen + string(rs[start:end]) + HighlightClose + string(rs[end:to])
	if to < len(rs) {
		out += "…"
	}
	return out
}

func indexRunes(s, sub []rune) int {
	if len(sub) == 0 {
		return -1
	}
outer:
	for i := 0; i+len(sub) <= len(s); i++ {
		for j := range sub {
			if s[i+j] != sub[j] {
				continue outer
			}
		}
		return i
	}
	return -1
}

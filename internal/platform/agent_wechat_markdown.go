package platform

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Markdown → 微信纯文本（第 21.12.5 节，ADR-322）。
// iLink 文本消息（item type 1）只有纯文本，不渲染 Markdown；官方插件 @tencent-weixin/openclaw-weixin 2.4.10
// 只过滤五、六级标题和图片，表格、代码围栏、粗体原样发出。员工在微信里看到满屏符号体验差，这里按以下规则转换：
//   - 标题 → 单独一行【标题】；粗体 / 斜体 / 删除线 / 行内代码去标记；
//   - 列表 → "• " 或 "1. "（任务列表 ☐ / ☑）；引用 → "｜" 前缀；分隔线去掉；
//   - 表格 → 每条记录一行 "列名：值；列名：值"（空值省略）；
//   - 代码块保留内容、去掉 ``` 围栏；链接 → "文字（URL）"；图片 → "[图片]（URL）"；
//   - 合并多余空行。

var (
	mdHeadingRe   = regexp.MustCompile(`^#{1,6}\s+(.*?)\s*#*\s*$`)
	mdHRRe        = regexp.MustCompile(`^\s{0,3}([-*_])(\s*[-*_]){2,}\s*$`)
	mdQuoteRe     = regexp.MustCompile(`^\s{0,3}>\s?(.*)$`)
	mdUListRe     = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	mdOListRe     = regexp.MustCompile(`^(\s*)(\d{1,9})[.)]\s+(.*)$`)
	mdTaskRe      = regexp.MustCompile(`^\[([ xX])\]\s+(.*)$`)
	mdFenceRe     = regexp.MustCompile("^\\s{0,3}(```+|~~~+)")
	mdTableSepRe  = regexp.MustCompile(`^\s*\|?\s*:?-{1,}:?\s*(\|\s*:?-{1,}:?\s*)*\|?\s*$`)
	mdImageRe     = regexp.MustCompile(`!\[[^\]]*\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)`)
	mdLinkRe      = regexp.MustCompile(`\[([^\]]+)\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)`)
	mdAutoLinkRe  = regexp.MustCompile(`<((?:https?|mailto):[^>\s]+)>`)
	mdBoldRe      = regexp.MustCompile(`\*\*([^*\n]+?)\*\*|__([^_\n]+?)__`)
	mdStrikeRe    = regexp.MustCompile(`~~([^~\n]+?)~~`)
	mdStarItalic  = regexp.MustCompile(`(^|[^\pL\pN*\\])\*([^*\s\\](?:[^*\n]*?[^*\s\\])?)\*`)
	mdUnderItalic = regexp.MustCompile(`(^|[^\pL\pN_\\])_([^_\s\\](?:[^_\n]*?[^_\s\\])?)_([^\pL\pN_]|$)`)
	mdEscapeRe    = regexp.MustCompile("\\\\([\\\\`*_{}\\[\\]()#+\\-.!|~>])")
	mdBlankRe     = regexp.MustCompile(`\n{3,}`)
)

// wechatPlainText 把 Markdown 转为适合微信阅读的纯文本。
func wechatPlainText(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blank := func() { out = append(out, "") }
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		// 代码块：内容原样保留，去掉围栏
		if m := mdFenceRe.FindStringSubmatch(line); m != nil {
			fence := m[1]
			for i++; i < len(lines); i++ {
				if strings.HasPrefix(strings.TrimSpace(lines[i]), fence[:3]) && strings.Trim(strings.TrimSpace(lines[i]), fence[:1]) == "" {
					break
				}
				out = append(out, strings.TrimRight(lines[i], " \t"))
			}
			continue
		}
		// 表格：表头 + 分隔行 + 记录行
		if strings.Contains(line, "|") && i+1 < len(lines) && mdTableSepRe.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-") {
			head := mdTableCells(line)
			i += 2
			for ; i < len(lines) && strings.Contains(lines[i], "|") && strings.TrimSpace(lines[i]) != ""; i++ {
				cells := mdTableCells(lines[i])
				var kv []string
				for j, c := range cells {
					v := mdInline(c)
					if v == "" {
						continue
					}
					if j < len(head) && mdInline(head[j]) != "" {
						kv = append(kv, mdInline(head[j])+"："+v)
					} else {
						kv = append(kv, v)
					}
				}
				if len(kv) > 0 {
					out = append(out, strings.Join(kv, "；"))
				}
			}
			i--
			continue
		}
		if mdHRRe.MatchString(line) {
			blank()
			continue
		}
		if m := mdHeadingRe.FindStringSubmatch(line); m != nil {
			blank()
			out = append(out, "【"+mdInline(m[1])+"】")
			continue
		}
		if m := mdQuoteRe.FindStringSubmatch(line); m != nil {
			out = append(out, "｜"+mdInline(m[1]))
			continue
		}
		if m := mdUListRe.FindStringSubmatch(line); m != nil {
			item := m[2]
			if t := mdTaskRe.FindStringSubmatch(item); t != nil {
				mark := "☐ "
				if t[1] != " " {
					mark = "☑ "
				}
				item = mark + t[2]
			}
			out = append(out, mdIndent(m[1])+"• "+mdInline(item))
			continue
		}
		if m := mdOListRe.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[2])
			out = append(out, mdIndent(m[1])+strconv.Itoa(n)+". "+mdInline(m[3]))
			continue
		}
		out = append(out, mdInline(strings.TrimRight(line, " \t")))
	}
	for i, l := range out {
		out[i] = strings.TrimRight(l, " \t")
	}
	s := mdBlankRe.ReplaceAllString(strings.Join(out, "\n"), "\n\n")
	return strings.Trim(s, "\n")
}

// mdIndent 把列表缩进规整为每级两个空格。
func mdIndent(ws string) string {
	n := len(strings.ReplaceAll(ws, "\t", "    "))
	if n == 0 {
		return ""
	}
	return strings.Repeat("  ", (n+1)/2)
}

func mdTableCells(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	cells := strings.Split(s, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

// mdInline 处理行内标记；行内代码的内容原样保留。
func mdInline(s string) string {
	parts := strings.Split(s, "`")
	if len(parts)%2 == 0 { // 反引号不成对：最后一个当普通字符
		parts[len(parts)-2] += "`" + parts[len(parts)-1]
		parts = parts[:len(parts)-1]
	}
	var b strings.Builder
	for i, p := range parts {
		if i%2 == 1 {
			b.WriteString(p)
			continue
		}
		b.WriteString(mdInlineText(p))
	}
	return strings.TrimSpace(b.String())
}

func mdInlineText(s string) string {
	s = mdImageRe.ReplaceAllString(s, "[图片]（$1）")
	s = mdLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		g := mdLinkRe.FindStringSubmatch(m)
		text, url := strings.TrimSpace(g[1]), g[2]
		if text == url {
			return url
		}
		return text + "（" + url + "）"
	})
	s = mdAutoLinkRe.ReplaceAllString(s, "$1")
	s = mdBoldRe.ReplaceAllString(s, "$1$2")
	s = mdStrikeRe.ReplaceAllString(s, "$1")
	s = mdStarItalic.ReplaceAllString(s, "$1$2")
	s = mdUnderItalic.ReplaceAllString(s, "$1$2$3")
	return mdEscapeRe.ReplaceAllString(s, "$1")
}

// ---- 长回复切分 ----

// wechatReplyMaxParts 是一次回复最多发几条；wechatReplyLinkReserve 是最后一条给"完整版"链接留的字数。
const (
	wechatReplyMaxParts    = 3
	wechatReplyLinkReserve = 120
)

// wechatSplitReply 把纯文本按段落 / 标题边界切成每条不超过 limit 字的消息：
// 段落尽量合并；单段超长时按行、再按句子切，不在句子中间断开（没有标点时才硬切）；
// 表格转换后的记录行在同一段，只有整段超长才按行切。超过 maxParts 条时保留前 maxParts 条并返回 more=true，
// 最后一条留出 wechatReplyLinkReserve 字放"完整版"链接。
func wechatSplitReply(text string, limit, maxParts int) (parts []string, more bool) {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= limit {
		return []string{text}, false
	}
	// 段落块；标题（【…】）与其后的段落合为一块，避免标题落在上一条末尾
	var blocks []string
	for _, p := range strings.Split(text, "\n\n") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if n := len(blocks); n > 0 && mdIsHeadingLine(blocks[n-1]) {
			blocks[n-1] += "\n" + p
			continue
		}
		blocks = append(blocks, p)
	}
	var pieces []string // 每块不超过 limit
	for _, b := range blocks {
		pieces = append(pieces, splitToFit(b, limit)...)
	}
	var cur string
	for _, p := range pieces {
		switch {
		case cur == "":
			cur = p
		case utf8.RuneCountInString(cur)+2+utf8.RuneCountInString(p) <= limit:
			cur += "\n\n" + p
		default:
			parts = append(parts, cur)
			cur = p
		}
	}
	if cur != "" {
		parts = append(parts, cur)
	}
	if len(parts) <= maxParts {
		return parts, false
	}
	parts = parts[:maxParts]
	last := parts[maxParts-1]
	if room := max(limit-wechatReplyLinkReserve, limit/2); utf8.RuneCountInString(last) > room {
		last = splitToFit(last, room)[0]
	}
	parts[maxParts-1] = last
	return parts, true
}

func mdIsHeadingLine(s string) bool {
	return !strings.Contains(s, "\n") && strings.HasPrefix(s, "【") && strings.HasSuffix(s, "】")
}

// splitToFit 把一块文字切成不超过 limit 字的片段：先按行，再按句子，最后硬切。
func splitToFit(s string, limit int) []string {
	if utf8.RuneCountInString(s) <= limit {
		return []string{s}
	}
	type unit struct {
		text    string
		newLine bool // 是否另起一行（同一行里切出的句子接回去不加换行）
	}
	var units []unit
	for _, line := range strings.Split(s, "\n") {
		if utf8.RuneCountInString(line) <= limit {
			units = append(units, unit{line, true})
			continue
		}
		first := true
		for _, sen := range splitSentences(line) {
			for utf8.RuneCountInString(sen) > limit {
				r := []rune(sen)
				units = append(units, unit{string(r[:limit]), first})
				first = false
				sen = string(r[limit:])
			}
			if sen != "" {
				units = append(units, unit{sen, first})
				first = false
			}
		}
	}
	var out []string
	var cur strings.Builder
	curN := 0
	for _, u := range units {
		n := utf8.RuneCountInString(u.text)
		sep := 0
		if curN > 0 && u.newLine {
			sep = 1
		}
		if curN > 0 && curN+sep+n > limit {
			out = append(out, cur.String())
			cur.Reset()
			curN, sep = 0, 0
		}
		if sep == 1 {
			cur.WriteString("\n")
		}
		cur.WriteString(u.text)
		curN += sep + n
	}
	if curN > 0 {
		out = append(out, cur.String())
	}
	return out
}

// splitSentences 在句末标点（。！？；!?;… 以及后跟空格的英文句点）之后切分。
func splitSentences(s string) []string {
	var out []string
	r := []rune(s)
	start := 0
	for i, c := range r {
		end := strings.ContainsRune("。！？；!?;…", c) || (c == '.' && i+1 < len(r) && r[i+1] == ' ')
		if end && (i+1 >= len(r) || !strings.ContainsRune("。！？；!?;…”’）)", r[i+1])) {
			out = append(out, string(r[start:i+1]))
			start = i + 1
		}
	}
	if start < len(r) {
		out = append(out, string(r[start:]))
	}
	return out
}

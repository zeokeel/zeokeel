package botchannel

import (
	"strings"
	"unicode/utf8"
)

// fenceClose 是切开代码块时补在前一条末尾的闭合围栏。
const fenceClose = "\n```"

// SplitText 把回答按渠道上限（UTF-8 字节）切成多条（第 23.6.3.1 节，ADR-400）：
// 优先在空行、换行、空格处断开，不切断字符；代码块被切开时在前一条末尾补闭合围栏、后一条开头重新打开（保留语言）。
// 空白内容返回 nil。
func SplitText(text string, max int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if max < 32 {
		max = 32
	}
	var out []string
	rem := text
	for rem != "" {
		head, rest := splitFirst(rem, max)
		if strings.TrimSpace(head) != "" {
			out = append(out, head)
		}
		rem = rest
	}
	return out
}

// splitFirst 切出不超过 max 字节的第一条，返回它与剩余部分（剩余部分已去掉开头空白；代码块被切开时以重新打开的围栏开头）。
// rem 不超过 max 时整条返回、剩余为空。
func splitFirst(rem string, max int) (string, string) {
	if len(rem) <= max {
		return rem, ""
	}
	cut := chooseCut(rem, max-len(fenceClose))
	chunk := strings.TrimRight(rem[:cut], " \t\r\n")
	rest := strings.TrimLeft(rem[cut:], "\r\n")
	if open, line := openFence(chunk); open {
		reopened := line + "\n" + rest
		if len(reopened) < len(rem) { // 保证每轮都有进展
			chunk += fenceClose
			rest = reopened
		}
	}
	rest = strings.TrimLeft(rest, " \t\r\n")
	if strings.TrimSpace(rest) == "" {
		rest = ""
	}
	return chunk, rest
}

// chooseCut 在 rem 的前 budget 字节内选断点：空行 > 换行 > 空格 > 字符边界；断点太靠前（不足三分之一）时退一级。
func chooseCut(rem string, budget int) int {
	if budget > len(rem) {
		budget = len(rem)
	}
	for budget > 0 && !utf8.RuneStart(rem[budget]) {
		budget--
	}
	if budget == 0 { // 单个字符超过上限（不会发生在合理的上限上）：至少前进一个字符
		_, n := utf8.DecodeRuneInString(rem)
		return n
	}
	window := rem[:budget]
	min := budget / 3
	for _, sep := range []string{"\n\n", "\n", " "} {
		if i := strings.LastIndex(window, sep); i >= min && i > 0 {
			return i
		}
	}
	return budget
}

// openFence 报告 chunk 结束时是否处于未闭合的代码块中，并返回打开它的那一行（如 "```go"）。
func openFence(chunk string) (bool, string) {
	open, line := false, ""
	for _, l := range strings.Split(chunk, "\n") {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(t, "```") {
			continue
		}
		if open {
			open = false
			continue
		}
		open, line = true, t
	}
	if len(line) > 24 { // 围栏行带了很长的信息串时只保留围栏本身
		line = "```"
	}
	return open, line
}

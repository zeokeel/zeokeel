// Port of DSH packages/experimental/read-aloud/tests/speech-text.spec.ts:
// which parts of reply Markdown are read aloud.

package readaloud

import (
	"strings"
	"testing"
)

func expectSpeech(t *testing.T, markdown, want string) {
	t.Helper()
	if got := SpeechText(markdown); got != want {
		t.Fatalf("SpeechText(%q)\n got %q\nwant %q", markdown, got, want)
	}
}

func TestTurnsHeadingsParagraphsQuotesAndListItemsIntoOneLineEach(t *testing.T) {
	expectSpeech(t, "# 标题\n\n第一段。\n\n> 引用的话\n\n- 甲\n- 乙\n\n1. 丙\n", "标题\n第一段。\n引用的话\n甲\n乙\n丙")
}

func TestKeepsTheTextOfEmphasisLinksAndInlineCodeAndDropsUnpairedMarkup(t *testing.T) {
	expectSpeech(t, "运行 `pnpm test`，见 [文档](https://example.com)，这很 **重要**、*强调*、~~删除~~。", "运行 pnpm test，见 文档，这很 重要、强调、删除。")
	expectSpeech(t, "未闭合的 **标记 和 __init__ 以及 ~~波浪", "未闭合的 标记 和 init 以及 波浪")
	expectSpeech(t, "参见 [引用][ref]。\n\n[ref]: https://example.com", "参见 引用。")
}

func TestLeavesOutCodeBlocksTablesImagesHTMLRulesBlockFormulasAndFootnotes(t *testing.T) {
	markdown := strings.Join([]string{
		"开头。", "```sh\nrm -rf build\n```", "| 列 | 值 |\n| --- | --- |\n| a | 1 |", "![图](a.png)", "<details>隐藏</details>", "---",
		"$$\nE = mc^2\n$$", "结尾[^1]。", "[^1]: 脚注内容",
	}, "\n\n")
	expectSpeech(t, markdown, "开头。\n结尾。")
	expectSpeech(t, "```ts\nconst a = 1\n```", "")
}

func TestReadsAShortInlineFormulaAsWrittenAndSkipsALongOne(t *testing.T) {
	expectSpeech(t, "质能方程 $E = mc^2$ 很短。", "质能方程 E = mc^2 很短。")
	expectSpeech(t, "这个 $\\int_0^1 x^2 \\, dx = \\frac{1}{3}$ 很长。", "这个  很长。")
	// Punctuation inside a kept formula is no markup: the underscores and
	// asterisks are read, not paired.
	expectSpeech(t, "下标 $a_1 * b_2 * c_3$ 照读。", "下标 a_1 * b_2 * c_3 照读。")
	expectSpeech(t, "行内 $$E = mc^2$$ 也按块级公式略过。", "行内  也按块级公式略过。")
}

func TestReadsADollarAsAFormulaDelimiterOnlyOutsideCodeAndHTMLAndOnlyInPairs(t *testing.T) {
	expectSpeech(t, "运行 `echo $HOME $PATH` 即可。", "运行 echo $HOME $PATH 即可。")
	expectSpeech(t, "```sh\necho $A $B\n```\n\n价格是 \\$5 和 \\$10。", "价格是 $5 和 $10。")
	expectSpeech(t, "只有一个 $ 符号。\n\n下一段还有一个 $ 符号。", "只有一个 $ 符号。\n下一段还有一个 $ 符号。")
	expectSpeech(t, "<kbd>$x$</kbd> 之后 $y$ 照读。", "x 之后 y 照读。")
	expectSpeech(t, "<div>\n$x$\n</div>\n\n之后 $y$ 照读。", "之后 y 照读。")
}

func TestKeepsAmountsOfMoneyAsTextAndStillFindsAFormulaBesideThem(t *testing.T) {
	plans := "Plan A costs $20 per month while plan B costs $35."
	expectSpeech(t, plans, plans)
	expectSpeech(t, "套餐 A 每月 $20，套餐 B 每月 $35。", "套餐 A 每月 $20，套餐 B 每月 $35。")
	expectSpeech(t, "Between $5-$10 each, or US$5 and CA$7.", "Between $5-$10 each, or US$5 and CA$7.")
	expectSpeech(t, "It costs $5 and the formula $x$ shows it.", "It costs $5 and the formula x shows it.")
	// Dollars padded with spaces on the inside delimit no formula.
	expectSpeech(t, "写成 $ x + y $ 时照原样读。", "写成 $ x + y $ 时照原样读。")
}

func TestTreatsASourceLineBreakAsSpacingAndAHardBreakAsANewLine(t *testing.T) {
	expectSpeech(t, "第一行\n第二行", "第一行 第二行")
	expectSpeech(t, "第一行  \n第二行", "第一行\n第二行")
	expectSpeech(t, "\n\n", "")
}

// Go-only coverage of the Markdown subset beyond the DSH spec's cases.
func TestMarkdownSubsetBeyondTheSpec(t *testing.T) {
	expectSpeech(t, "标题\n===\n\n副标题\n---\n\n正文", "标题\n副标题\n正文")
	expectSpeech(t, "- [ ] 待办\n- [x] 完成", "待办\n完成")
	expectSpeech(t, "> 引用\n延续\n\n后文", "引用 延续\n后文")
	expectSpeech(t, "    缩进代码\n\n正文", "正文")
	expectSpeech(t, "~~~\n波浪围栏\n~~~\n正文", "正文")
	expectSpeech(t, "a &amp; b &copy; <https://example.com> 与 <a@b.co>", "a & b © https://example.com 与 a@b.co")
	expectSpeech(t, "***粗斜体*** 和 *a **b** c*", "粗斜体 和 a b c")
	expectSpeech(t, "行尾反斜杠\\\n换行", "行尾反斜杠\n换行")
	expectSpeech(t, "[未定义][nope] 与 [^2]", "[未定义][nope] 与 [^2]")
	expectSpeech(t, "1. 一\n   继续\n2. 二\n\n   第二段", "一 继续\n二\n第二段")
	expectSpeech(t, "<!-- 注释 -->\n\n正文", "正文")
}

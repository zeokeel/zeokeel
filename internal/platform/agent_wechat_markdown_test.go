package platform

import (
	"strings"
	"testing"
)

// Markdown → 微信纯文本（ADR-322）：iLink 的文本消息不渲染 Markdown（官方插件 2.4.10 只做少量过滤），
// 助理的回复是 Markdown，原样发出去员工会看到满屏的 # * | ```。
func TestWechatPlainText(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"标题", "# 本周汇总\n内容", "【本周汇总】\n内容"},
		{"多级标题", "## 一、客户\n### 华东 🚀", "【一、客户】\n\n【华东 🚀】"},
		{"粗体斜体行内代码", "**重要**：请看 *这里* 和 `crm.contract` 以及 __下划线粗__ ~~删除~~", "重要：请看 这里 和 crm.contract 以及 下划线粗 删除"},
		{"不误伤乘号与下划线标识符", "3*4*5 = 60，字段 owner_id 和 snake_case_name", "3*4*5 = 60，字段 owner_id 和 snake_case_name"},
		{"行内代码里的星号保留", "运行 `a**b` 即可", "运行 a**b 即可"},
		{"无序列表", "- 苹果\n* 香蕉\n+ 橙子\n  - 子项", "• 苹果\n• 香蕉\n• 橙子\n  • 子项"},
		{"有序列表", "1. 第一\n2) 第二\n10. 第十", "1. 第一\n2. 第二\n10. 第十"},
		{"任务列表", "- [ ] 待办\n- [x] 已办", "• ☐ 待办\n• ☑ 已办"},
		{"链接", "详见 [合同列表](https://paas.example.com/apps/crm) 和 <https://a.b/c>", "详见 合同列表（https://paas.example.com/apps/crm） 和 https://a.b/c"},
		{"链接文字即地址", "[https://a.b](https://a.b)", "https://a.b"},
		{"图片", "![销售趋势](https://x.y/chart.png \"图\")", "[图片]（https://x.y/chart.png）"},
		{"引用", "> 客户说：\n> 尽快发货", "｜客户说：\n｜尽快发货"},
		{"代码块保留内容", "看：\n```sql\nSELECT *  FROM t -- **不处理**\n```\n完", "看：\nSELECT *  FROM t -- **不处理**\n完"},
		{"分隔线", "上\n\n---\n\n下", "上\n\n下"},
		{"多余空行合并", "甲\n\n\n\n乙   \n\n\n丙", "甲\n\n乙\n\n丙"},
		{"转义", `价格 \*不是斜体\* 和 \_x\_`, "价格 *不是斜体* 和 _x_"},
		{"中英混排与 emoji", "## Q3 Report 📈\n**Revenue** 增长 *12%* 👍", "【Q3 Report 📈】\nRevenue 增长 12% 👍"},
		{"纯文本不变", "本周新增客户 12 个。", "本周新增客户 12 个。"},
	}
	for _, c := range cases {
		if got := wechatPlainText(c.in); got != c.want {
			t.Errorf("%s:\n输入 %q\n得到 %q\n期望 %q", c.name, c.in, got, c.want)
		}
	}
}

func TestWechatPlainTextTable(t *testing.T) {
	in := "客户如下：\n\n| 客户 | 金额 | 阶段 |\n|:---|---:|---|\n| 华东 **A** | 1,200 | 谈判 |\n| 华南 B |  | 签约 😀 |\n\n以上。"
	want := "客户如下：\n\n客户：华东 A；金额：1,200；阶段：谈判\n客户：华南 B；阶段：签约 😀\n\n以上。"
	if got := wechatPlainText(in); got != want {
		t.Fatalf("表格:\n得到 %q\n期望 %q", got, want)
	}
	// 没有表头分隔行的竖线文字不是表格
	if got := wechatPlainText("a | b"); got != "a | b" {
		t.Fatalf("非表格 = %q", got)
	}
}

// 长回复按段落 / 标题边界切分，不在句子或表格中间断开；超过条数上限时截断并提示。
func TestWechatSplitReply(t *testing.T) {
	para := func(n int, ch string) string { return strings.Repeat(ch, n-1) + "。" }
	// 不超长：原样一条
	parts, more := wechatSplitReply("短回复", 100, 3)
	if len(parts) != 1 || parts[0] != "短回复" || more {
		t.Fatalf("短 = %q %v", parts, more)
	}
	// 段落边界：3 段各 60 字，上限 100 → 3 条，每条是完整段落
	text := para(60, "甲") + "\n\n" + para(60, "乙") + "\n\n" + para(60, "丙")
	parts, more = wechatSplitReply(text, 100, 3)
	if more || len(parts) != 3 || parts[0] != para(60, "甲") || parts[2] != para(60, "丙") {
		t.Fatalf("段落切分 = %q %v", parts, more)
	}
	// 能合并的段落合并：两段 40 字 → 1 条
	parts, _ = wechatSplitReply(para(40, "甲")+"\n\n"+para(40, "乙"), 100, 3)
	if len(parts) != 1 {
		t.Fatalf("应合并 = %q", parts)
	}
	// 表格（连续的记录行）不拆开：表格整体 87 字放进下一条
	table := strings.Repeat("客户：华东；金额：1\n", 8) // 8 行 × 10 字
	table = strings.TrimSuffix(table, "\n")
	parts, _ = wechatSplitReply(para(30, "前")+"\n\n"+table, 100, 3)
	if len(parts) != 2 || parts[1] != table {
		t.Fatalf("表格不应拆开 = %q", parts)
	}
	// 一段超过上限：按句子切，不在句子中间断开
	long := strings.Repeat("这是一句话。", 30) // 180 字
	parts, more = wechatSplitReply(long, 100, 3)
	if more || len(parts) != 2 {
		t.Fatalf("长段落 = %d %v", len(parts), more)
	}
	for _, p := range parts {
		if !strings.HasSuffix(p, "。") || len([]rune(p)) > 100 {
			t.Fatalf("句子被截断 = %q", p)
		}
	}
	// 没有任何标点的超长文本：只能硬切，但每条不超过上限
	parts, _ = wechatSplitReply(strings.Repeat("客", 250), 100, 3)
	for _, p := range parts {
		if len([]rune(p)) > 100 {
			t.Fatalf("超过上限 %d", len([]rune(p)))
		}
	}
	// 超过条数上限：保留前 3 条，more=true，最后一条给链接留出空间
	many := strings.Repeat(para(290, "长")+"\n\n", 10)
	parts, more = wechatSplitReply(many, 300, 3)
	if !more || len(parts) != 3 {
		t.Fatalf("超长 = %d %v", len(parts), more)
	}
	if n := len([]rune(parts[2])); n > 300-wechatReplyLinkReserve {
		t.Fatalf("最后一条应给链接留位置，长度 %d", n)
	}
	// 标题边界：标题与其后的内容在同一条里，不把标题孤零零留在上一条末尾
	withHead := para(50, "甲") + "\n\n【第二部分】\n" + para(60, "乙")
	parts, _ = wechatSplitReply(withHead, 100, 3)
	if len(parts) != 2 || !strings.HasPrefix(parts[1], "【第二部分】") {
		t.Fatalf("标题边界 = %q", parts)
	}
}

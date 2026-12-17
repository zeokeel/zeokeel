package search

import (
	"strings"
	"testing"
)

func TestSnippet(t *testing.T) {
	long := strings.Repeat("甲", 100) + "采购合同" + strings.Repeat("乙", 100)
	cases := []struct {
		content string
		tokens  []string
		want    string
	}{
		{"本合同由双方签订", []string{"合同"}, "本【合同】由双方签订"},
		{"Order ABC shipped", []string{"abc"}, "Order 【ABC】 shipped"},
		// 定位第一个命中的词（按在原文中的位置）。
		{"金额与合同", []string{"合同", "金额"}, "【金额】与合同"},
		{long, []string{"合同"}, "…" + strings.Repeat("甲", 58) + "采购【合同】" + strings.Repeat("乙", 60) + "…"},
		// 未命中时取开头。
		{"无关内容", []string{"合同"}, "无关内容"},
	}
	for _, c := range cases {
		if got := Snippet(c.content, c.tokens); got != c.want {
			t.Errorf("%q:\n得到 %q\n期望 %q", c.tokens, got, c.want)
		}
	}
	if got := []rune(Snippet(strings.Repeat("字", 500), []string{"无"})); len(got) > 121 {
		t.Errorf("未命中时截取 120 字: %d", len(got))
	}
}

package platform

import (
	"slices"
	"strings"
	"testing"
)

// 记忆关键词切分（ADR-257）：汉字两字切分、单字保留，字母数字按词转小写，去重保序。
func TestAgentMemoryTerms(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"我负责华东区", []string{"我负", "负责", "责华", "华东", "东区"}},
		{"周报发给王经理", []string{"周报", "报发", "发给", "给王", "王经", "经理"}},
		{"金额用万元，CRM 系统 v2", []string{"金额", "额用", "用万", "万元", "crm", "系统", "v2"}},
		{"区", []string{"区"}},
		{"  ", nil},
		{"华东 华东", []string{"华东"}},
		{"it's ok", []string{"it", "s", "ok"}},
	}
	for _, c := range cases {
		got := agentMemoryTerms(c.in)
		if !slices.Equal(got, c.want) {
			t.Errorf("agentMemoryTerms(%q) = %v，want %v", c.in, got, c.want)
		}
	}
}

func TestAgentMemoryTSQuery(t *testing.T) {
	if q := agentMemoryTSQuery("我负责哪个区？"); q != "我负 | 负责 | 责哪 | 哪个 | 个区" {
		t.Fatalf("tsquery = %q", q)
	}
	if q := agentMemoryTSQuery("！？。"); q != "" {
		t.Fatalf("无词时应为空: %q", q)
	}
	// 词项只含字母数字与汉字，不会把 tsquery 运算符带进查询。
	if q := agentMemoryTSQuery("a&b|c!(d):*"); strings.ContainsAny(q, "&!():*") {
		t.Fatalf("tsquery 含运算符: %q", q)
	}
	// 词项过多时截断（避免超长查询）。
	long := strings.Repeat("甲乙丙丁戊己庚辛壬癸", 30)
	if n := len(strings.Split(agentMemoryTSQuery(long), " | ")); n > agentMemoryMaxQueryTerms {
		t.Fatalf("查询词项 %d 超过上限", n)
	}
}

package platform

import "testing"

// 微信里的确认词表（第 21.12.5 节，ADR-389）：去掉空白和标点后精确匹配，可带编号，"全部" 作用于全部。
func TestParseWechatDecision(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		want wechatDecision
	}{
		{"同意", true, wechatDecision{Approve: true}},
		{" 同意。", true, wechatDecision{Approve: true}},
		{"确认！", true, wechatDecision{Approve: true}},
		{"可以", true, wechatDecision{Approve: true}},
		{"发送", true, wechatDecision{Approve: true}},
		{"好", true, wechatDecision{Approve: true}},
		{"OK", true, wechatDecision{Approve: true}},
		{"ok~", true, wechatDecision{Approve: true}},
		{"允许", true, wechatDecision{Approve: true}},
		{"不同意", true, wechatDecision{}},
		{"取消", true, wechatDecision{}},
		{"不发", true, wechatDecision{}},
		{"拒绝", true, wechatDecision{}},
		{"不允许", true, wechatDecision{}},
		{"同意 2", true, wechatDecision{Approve: true, No: 2}},
		{"同意第2项", true, wechatDecision{Approve: true, No: 2}},
		{"取消 12", true, wechatDecision{No: 12}},
		{"全部同意", true, wechatDecision{Approve: true, All: true}},
		{"全部 取消", true, wechatDecision{All: true}},
		{"同意全部", true, wechatDecision{Approve: true, All: true}},
		// 不算决定：作为新指示交给助理
		{"好的", false, wechatDecision{}},
		{"同意，但去掉王五", false, wechatDecision{}},
		{"去掉王五再发", false, wechatDecision{}},
		{"同意 0", false, wechatDecision{}},
		{"", false, wechatDecision{}},
		{"2", false, wechatDecision{}},
	}
	for _, c := range cases {
		got, ok := parseWechatDecision(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("parseWechatDecision(%q) = %+v, %v；期望 %+v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

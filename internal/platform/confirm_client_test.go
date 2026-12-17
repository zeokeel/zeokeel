package platform

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 确认卡 "发起方"：员工在对话里交给个人助理的事，发起方是 "助理"，不是浏览器或平台界面（ADR-217）。
func TestBuiltinClientName(t *testing.T) {
	cases := []struct {
		client string
		ch     contract.Channel
		want   string
		ok     bool
	}{
		{contract.ClientWebConsole, contract.ChannelAgent, "助理", true},
		{contract.ClientWebConsole, contract.ChannelUI, "平台界面", true},
		{contract.ClientAssistant, contract.ChannelUI, "AI 配置助手", true},
		{"workflow:abc", contract.ChannelUI, "流程", true},
		{"oauth-client-1", contract.ChannelAgent, "助理", true},
		{"oauth-client-1", contract.ChannelMCP, "", false},
	}
	for _, c := range cases {
		got, ok := builtinClientName(c.client, c.ch)
		if got != c.want || ok != c.ok {
			t.Errorf("builtinClientName(%q, %q) = %q, %v；期望 %q, %v", c.client, c.ch, got, ok, c.want, c.ok)
		}
	}
}

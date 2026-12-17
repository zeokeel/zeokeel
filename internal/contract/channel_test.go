package contract

import "testing"

// ADR-080：外部通道（MCP、API）在暴露、scope、外部接入阶段与确认规则上相同。
func TestChannelExternal(t *testing.T) {
	cases := map[Channel]bool{ChannelMCP: true, ChannelAPI: true, ChannelUI: false, ChannelWorkflow: false, ChannelAssistant: false, ChannelAgent: false, "": false}
	for ch, want := range cases {
		if got := ch.External(); got != want {
			t.Errorf("%q.External() = %v，期望 %v", ch, got, want)
		}
	}
	if ChannelAPI != "api" || VerbPrint != "print" {
		t.Error("常量取值")
	}
}

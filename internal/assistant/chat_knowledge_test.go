package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakeChannels struct{ chs []ChannelInfo }

func (f fakeChannels) NotifyChannels(context.Context) ([]ChannelInfo, error) { return f.chs, nil }

// 每轮的系统提示词带可调用能力索引（平台能力、其他应用、外部工具，只含 Catalog 返回的即当前用户有权调用的能力）与通知渠道；
// 模型可用内部工具 capability_describe 取得完整定义。
func TestChatCapabilityIndexAndDescribe(t *testing.T) {
	h := newHarness(t,
		toolReply(ToolCapabilityDescribe, `{"ids":["platform.notification.send","oa.leave.get","hr.secret.thing"]}`),
		textReply("好的。"),
	)
	h.catalog.caps = append(h.catalog.caps,
		CapabilityInfo{ID: "platform.notification.send", Title: "发送通知", Kind: contract.KindMutation, Idempotent: true, Risk: contract.RiskMedium,
			Input: json.RawMessage(`{"type":"object","required":["title"],"properties":{"title":{"type":"string","maxLength":200}}}`)},
		CapabilityInfo{ID: "oa.leave.get", Title: "查看请假", Kind: contract.KindQuery, Input: json.RawMessage(`{"type":"object","required":["id"]}`)},
	)
	h.svc.opts.Channels = fakeChannels{chs: []ChannelInfo{{Name: "sales_bot", Type: "wecom", Kinds: []string{"automation"}}}}
	_, err := h.chat(t, ChatInput{Message: "加一个赢单后通知财务的流程"})
	require.NoError(t, err)

	req := h.model.request(0)
	sys := req["system"].(string)
	assert.Contains(t, sys, "## 可调用能力索引")
	assert.Contains(t, sys, "- platform.notification.send｜发送通知｜mutation·medium·流程可用｜必填 title")
	assert.Contains(t, sys, "- oa.leave（leave）：get\n")
	assert.Contains(t, sys, "sales_bot（wecom，推送 automation）")
	assert.NotContains(t, sys, "hr.secret.thing")
	assert.Contains(t, toolNames(req), ToolCapabilityDescribe)

	res := lastToolResults(h.model.request(1))
	require.Len(t, res, 1)
	body := res[0]["content"].(string)
	assert.Contains(t, body, `"maxLength":200`, "返回完整 inputSchema")
	assert.Contains(t, body, `"notFound":["hr.secret.thing"]`, "无权或不存在的能力不返回定义")
	assert.False(t, strings.Contains(body, `"id":"hr.secret.thing"`))
	assert.NotContains(t, h.inv.ids(), "platform.notification.send", "capability_describe 不调用能力")
	// 列出能力：助手调用者（本应用与全部），以及以 system 身份运行的本应用流程（只用于列出，从不用于调用）
	var flowP *contract.Principal
	for _, p := range h.catalog.all {
		if p.Channel == contract.ChannelWorkflow {
			flowP = p
		} else {
			assert.Equal(t, contract.ChannelAssistant, p.Channel)
			assert.Equal(t, h.user.UserID, p.UserID)
		}
	}
	require.NotNil(t, flowP)
	assert.True(t, flowP.IsSystem())
	assert.Equal(t, "crm", flowP.App)
	for _, c := range h.inv.calls {
		assert.Equal(t, contract.ChannelAssistant, c.P.Channel, "能力调用一律以助手调用者身份")
	}
}

package assistant

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// template_get 是构建助手的内置模板读取工具（参考 DSH/Anthropic 工具设计：按需读取、结果精简、可检索）：
// 只在新应用/构建轮次（非数据问答）可用，帮助模型按匹配模板保留全部核心对象。
func TestToolsetTemplateGetOnlyForBuilder(t *testing.T) {
	builder := NewToolset("crm", nil, ToolsetOptions{AllowTemplates: true})
	assert.True(t, builder.Internal(ToolTemplateGet))
	_, ok := builder.Resolve(ToolTemplateGet)
	assert.False(t, ok, "内部工具不是能力")
	names := map[string]bool{}
	for _, d := range builder.Tools() {
		names[d.Name] = true
		require.True(t, json.Valid(d.InputSchema), d.Name)
	}
	assert.True(t, names[ToolTemplateGet])

	plain := NewToolset("crm", nil, ToolsetOptions{})
	assert.False(t, plain.Internal(ToolTemplateGet))
	data := NewToolset("crm", nil, ToolsetOptions{AllowTemplates: true, Data: true})
	assert.False(t, data.Internal(ToolTemplateGet), "数据问答不应带模板工具")
}

// 模型调用 template_get：以助手身份读取 platform.template.get；默认去掉大的 sources 原文，
// include_sources=true 时才返回，减少上下文消耗。
func TestChatTemplateGet(t *testing.T) {
	h := newHarness(t,
		toolReply(ToolTemplateGet, `{"name":"visitor"}`),
		toolReply(ToolTemplateGet, `{"name":"visitor","include_sources":true}`),
		textReply("好的。"),
	)
	h.inv.handlers["platform.template.get"] = func(raw json.RawMessage) (*contract.Result, error) {
		var in map[string]any
		require.NoError(t, json.Unmarshal(raw, &in))
		assert.Equal(t, "visitor", in["name"])
		return &contract.Result{Value: map[string]any{
			"name": "visitor", "title": "访客管理", "summary": "预约与签到",
			"scopeDetail": map[string]any{"objects": []any{map[string]any{"name": "visit", "title": "来访预约", "fields": 5}, map[string]any{"name": "check_in", "title": "签到记录", "fields": 3}}},
			"sources":     strings.Repeat("apiVersion: zeokeel.com/v1\n", 20),
		}}, nil
	}
	_, err := h.chat(t, ChatInput{Message: "做一个访客预约签到应用"})
	require.NoError(t, err)
	assert.Contains(t, h.inv.ids(), "platform.template.get")
	seen := 0
	for _, c := range h.inv.calls {
		if c.ID == "platform.template.get" {
			seen++
			assert.Equal(t, contract.ChannelAssistant, c.P.Channel)
		}
	}
	assert.Equal(t, 2, seen)

	r1 := lastToolResults(h.model.request(1))[0]["content"].(string)
	assert.Contains(t, r1, "check_in")
	assert.Contains(t, r1, "sourcesBytes")
	assert.NotContains(t, r1, "apiVersion: zeokeel.com/v1", "默认不返回模板 DSL 原文")
	r2 := lastToolResults(h.model.request(2))[0]["content"].(string)
	assert.Contains(t, r2, "apiVersion: zeokeel.com/v1", "显式要求时才返回模板 DSL 原文")
}

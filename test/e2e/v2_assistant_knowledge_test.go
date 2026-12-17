package e2e

// AI 构建助手的系统提示词（第 14.3.1 节）：在真实部署上用 fakellm 记录发给模型的请求，断言系统提示词包含 DSL 规范摘要、
// 工作流与脚本、CEL 函数库与可调用能力索引；索引只含当前用户有权调用的能力（看不到他人应用的能力）；
// 不含任何密钥（模型 API 密钥、通知渠道地址与加签密钥）。

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

const (
	kbMarker       = "能力知识测试"
	channelToken   = "TOKEN_SHOULD_NOT_LEAK"
	channelSignKey = "SEC_SHOULD_NOT_LEAK"
)

// createPublishedApp 以模板新建（已发布）应用并等待 active。
func (e *env) createPublishedApp(sid, key, name, template string) {
	e.t.Helper()
	e.confirm(sid, "platform.app.create", map[string]any{"key": key, "name": name, "template": template})
	e.eventually(180*time.Second, "应用 "+key+" 变为 active", func() bool {
		_, out := e.call(sid, "platform.app.get", map[string]any{"key": key})
		return out["status"] == "active"
	})
	e.waitCapability(sid, key+".dsl.get", map[string]any{})
}

func TestV2AssistantPromptKnowledge(t *testing.T) {
	e := setupV2(t, v2Options{AI: true, Script: fakellm.Script{Cases: []fakellm.Case{{
		Name: "knowledge", Match: kbMarker,
		Turns: []fakellm.Turn{
			{ToolCalls: []fakellm.ToolCall{{Name: "capability_describe", Arguments: []byte(`{"ids":["platform.notification.send"]}`)}}},
			{ExpectLast: "inputSchema", Text: "已了解可用能力。"},
		},
	}}}})
	// 他人的应用：构建者不是其成员
	e.createPublishedApp(e.admin, "hidden", "管理员的应用", "visitor")
	// 通知渠道（地址与加签密钥不得进入提示词）
	e.confirm(e.admin, "platform.settings.update", map[string]any{"key": "notify.channels",
		"value": []any{map[string]any{"name": "sales_bot", "type": "dingtalk", "kinds": []any{"automation"},
			"url": "https://oapi.dingtalk.com/robot/send?access_token=" + channelToken, "secret": channelSignKey}}})

	_, builder := e.makeBuilder("builder_kb")
	const app = "kbapp"
	e.createPublishedApp(builder, app, "能力测试", "expense")

	code, evs, errOut := e.chat(builder, app, map[string]any{"message": kbMarker + "：赢单后通知财务"})
	require.Equal(t, http.StatusOK, code, "%v", errOut)
	require.NotNil(t, lastEvent(evs, "done"), "%v", evs)
	e.requireNoLLMErrors()

	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	var sys string
	for _, m := range reqs[0].Messages {
		if m.Role == "system" {
			sys += m.Content
		}
	}
	require.NotEmpty(t, sys)
	assert.Contains(t, reqs[0].Tools, "capability_describe")
	if a, b := strings.Index(sys, "## 可调用能力索引"), strings.Index(sys, "## 本应用的对象"); a > 0 && b > a {
		t.Logf("系统提示词 %d 字节；可调用能力索引 %d 字节", len(sys), b-a)
	}
	for _, s := range []string{
		"## DSL 规范摘要", "`multiref`", "`kanban`", "`subordinates`", ".record.transitioned",
		"## 工作流与脚本", "call: zeokeel", "run: script", "ctx.call",
		"## CEL 函数库", "daysBetween(timestamp, timestamp) -> int", "user.hasRole(string) -> bool",
		"## 可调用能力索引", "### 本应用 " + app, "- platform.notification.send｜", "sales_bot（dingtalk，推送 automation）",
	} {
		assert.Contains(t, sys, s)
	}
	assert.Regexp(t, `- `+app+`\.[a-z_]+\.create｜`, sys, "本应用对象的能力在索引中")
	// 只含当前用户有权调用的能力
	assert.NotContains(t, sys, "hidden.", "他人应用的能力不在索引中")
	assert.NotContains(t, sys, "platform.app.delete", "需要确认 / 管理类平台能力不在索引中")
	// 不含任何密钥
	for _, secret := range []string{fakeAPIKey, channelToken, channelSignKey, "oapi.dingtalk.com"} {
		assert.NotContains(t, sys, secret)
	}
	// 静态知识在前、随用户变化的索引在后
	assert.Less(t, strings.Index(sys, "## CEL 函数库"), strings.Index(sys, "## 可调用能力索引"))

	// 第二次请求带 capability_describe 的结果（完整 inputSchema）
	last := reqs[1].Messages[len(reqs[1].Messages)-1]
	assert.Contains(t, last.Content, `"inputSchema"`)
	assert.Contains(t, last.Content, "toRole")
	for _, secret := range []string{fakeAPIKey, channelToken, channelSignKey} {
		for _, m := range reqs[1].Messages {
			assert.NotContains(t, m.Content, secret)
		}
	}
}

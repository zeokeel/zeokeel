package e2e

// 控制台 "AI 模型" 页（第 12.2 节 /admin/ai、第 14.2 节）的能力层：真实二进制 + fakellm。
// platform.system.status 的 assistant 段、platform.assistant.test（经出站客户端访问 fakellm）、
// platform.settings.update 的批量形式（一次人工确认；secrets 在确认页显示 ***，确认后加密保存、读取为 ***）。

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

func TestV2AssistantAdmin(t *testing.T) {
	e := setupV2(t, v2Options{AI: true, Script: fakellm.Script{Cases: []fakellm.Case{
		{Name: "probe", Model: "probe-model", Turns: []fakellm.Turn{{Text: "pong"}}},
		{Name: "probe2", Model: "probe-model-2", Turns: []fakellm.Turn{{Text: "pong"}}},
	}}})

	st := e.callOK(e.admin, "platform.system.status", map[string]any{})
	a, _ := st["assistant"].(map[string]any)
	require.Equal(t, true, a["enabled"], "%v", st["assistant"])
	require.Equal(t, true, a["configured"], "%v", st["assistant"])

	// 测试连接：只覆盖模型名，其余（含 api_key）取已保存的设置
	out := e.callOK(e.admin, "platform.assistant.test", map[string]any{"model": "probe-model"})
	require.Equal(t, true, out["ok"], "%v", out)
	assert.Equal(t, "pong", out["reply"])
	// 错误的密钥：ok = false，带模型服务的说明
	out = e.callOK(e.admin, "platform.assistant.test", map[string]any{"model": "probe-model", "apiKey": "sk-wrong"})
	require.Equal(t, false, out["ok"], "%v", out)
	// 普通用户不能测试
	_, user := e.makeEndUser("asst_user")
	code, _ := e.call(user, "platform.assistant.test", map[string]any{})
	assert.Equal(t, 403, code)

	// 批量保存：一次确认；确认页不展示密钥
	code, pending := e.call(e.admin, "platform.settings.update", map[string]any{
		"values":  map[string]any{"assistant.model": "probe-model-2", "assistant.max_fix_rounds": 2, "assistant.base_url": e.llm.URL + "/v1"},
		"secrets": map[string]any{"assistant.api_key": fakeAPIKey},
	})
	require.Equal(t, 428, code, "%v", pending)
	id, _ := pending["confirmationId"].(string)
	view := e.callOK(e.admin, "platform.confirmation.view", map[string]any{"id": id})
	args, _ := view["args"].(map[string]any)
	assert.Equal(t, "***", args["secrets"], "%v", args)
	res := e.callOK(e.admin, "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"})
	require.Equal(t, "executed", res["status"], "%v", res)
	got := e.callOK(e.admin, "platform.settings.get", map[string]any{"keys": []string{"assistant.model", "assistant.api_key", "assistant.max_fix_rounds"}})
	s, _ := got["settings"].(map[string]any)
	assert.Equal(t, "probe-model-2", s["assistant.model"])
	assert.Equal(t, "***", s["assistant.api_key"])
	assert.EqualValues(t, 2, s["assistant.max_fix_rounds"])
	out = e.callOK(e.admin, "platform.assistant.test", map[string]any{})
	require.Equal(t, true, out["ok"], "保存后的设置可用：%v", out)
	assert.Equal(t, "probe-model-2", out["model"])

	// 取值不合法：确认前即被拒绝（registry 确认前校验，第 10.5 节），不创建确认记录，设置不变
	for _, bad := range []map[string]any{
		{"values": map[string]any{"assistant.model": "x", "assistant.max_fix_rounds": 9}},
		{"key": "assistant.provider", "value": "openai"},
	} {
		code, out := e.call(e.admin, "platform.settings.update", bad)
		require.Equal(t, 422, code, "%v", out)
		assert.Equal(t, "validation_failed", out["code"], "%v", out)
		assert.Nil(t, out["confirmationId"], "%v", out)
	}
	got = e.callOK(e.admin, "platform.settings.get", map[string]any{"keys": []string{"assistant.model"}})
	assert.Equal(t, "probe-model-2", got["settings"].(map[string]any)["assistant.model"])
}

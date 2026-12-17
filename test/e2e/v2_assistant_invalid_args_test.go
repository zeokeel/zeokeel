package e2e

// 缺陷回归（ADR-036）：真实模型评测中，模型返回的工具调用参数（流式拼接后的 arguments）不是合法 JSON（多出反斜杠等），
// 助手把它原样作为 JSON 存进会话消息，保存时编码失败，整轮以 internal 错误结束，之前的成果全部丢失。
// 修复后：非法参数的调用不执行，以合法形式保存，回传 tool_result 错误要求重新调用；模型重新调用后照常得到提议。

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

const invalidArgsRequirement = "我需要一个完整的客户关系管理系统（工具参数不是合法 JSON）"

func TestV2AssistantInvalidToolArgs(t *testing.T) {
	if testing.Short() {
		t.Skip("端到端测试")
	}
	changes := templateChanges(t, "crm")
	good := finalProposeArgs("按需求生成完整的客户关系管理应用", changes...)
	// 非法参数：changes 数组之后多出反斜杠与引号（评测中观察到的形态："invalid character '\\' after array value"）
	s := string(good)
	bad := s[:len(s)-1] + `\"}`
	require.False(t, json.Valid([]byte(bad)))
	badArg, err := json.Marshal(bad) // 以 JSON 字符串交给 fakellm：原样作为 arguments 输出
	require.NoError(t, err)

	e := setupV2(t, v2Options{AI: true, Script: fakellm.Script{Cases: []fakellm.Case{{
		Name:  "invalid-args",
		Match: "工具参数不是合法 JSON",
		Turns: []fakellm.Turn{
			{Text: "开始生成整套应用。", ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: badArg}}},
			{Text: "参数有误，重新提交。", ExpectLast: "不是合法的 JSON",
				ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: good}}},
			{Text: "提议已生成，请在右侧逐项确认。"},
		},
	}}}})
	_, builder := e.makeBuilder("builder_badargs")
	const app = "crm"
	e.createDraftApp(builder, app, "客户关系管理", "", invalidArgsRequirement)
	code, evs, errOut := e.chat(builder, app, map[string]any{"message": invalidArgsRequirement})
	require.Equal(t, http.StatusOK, code, "%v", errOut)
	require.Nil(t, lastEvent(evs, "error"), "不应有错误事件：%v", lastEvent(evs, "error"))
	e.requireNoLLMErrors()

	// 第一次调用失败（未执行），第二次调用形成提议
	var results []map[string]any
	for _, ev := range evs {
		if ev.Event == "tool_result" {
			results = append(results, ev.Data)
		}
	}
	require.Len(t, results, 2)
	assert.Equal(t, false, results[0]["ok"])
	er, _ := results[0]["error"].(map[string]any)
	assert.Equal(t, "invalid_input", er["code"])
	assert.Contains(t, er["message"], "不是合法的 JSON")
	assert.Equal(t, true, results[1]["ok"])
	assert.Equal(t, 0, countEvents(evs, "fix_round"), "非法参数不消耗修复轮次")

	require.Equal(t, 1, countEvents(evs, "proposal"))
	p := proposalOf(t, evs)
	assert.Len(t, proposalItems(t, p), len(changes))
	res := lastEvent(evs, "result")
	require.NotNil(t, res)
	assert.Equal(t, "end_turn", res["stopReason"])

	// 第二次模型请求中，上一次的工具调用参数以 {} 传回
	reqs := e.llm.Requests()
	require.GreaterOrEqual(t, len(reqs), 2)
	found := false
	for _, m := range reqs[1].Messages {
		for _, tc := range m.ToolCalls {
			found = true
			var a string
			require.NoError(t, json.Unmarshal(tc.Arguments, &a))
			assert.Equal(t, "{}", strings.TrimSpace(a))
		}
	}
	assert.True(t, found)

	// 会话已保存，可以读取
	convID, _ := lastEvent(evs, "conversation")["conversationId"].(string)
	conv := e.callOK(builder, app+".assistant.conversation.get", map[string]any{"conversationId": convID})
	assert.NotEmpty(t, asSlice(conv["messages"]))
}

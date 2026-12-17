package e2e

// 缺陷回归（ADR-032）：真实模型一次 propose_changes 输出整套应用 DSL 时超过单次输出上限，工具调用参数被截断
// （finish_reason = length），助手曾把截断当作 "以文本结束"，本轮没有提议。
// 修复后：截断后追加系统说明要求分多次较小的 propose_changes，多次提交累积为一个提议；截断计为一次续写
// （ADR-034，原 ADR-032 计入修复轮次），连续截断到续写上限时给出明确的不可重试错误。单次输出上限为平台设置 assistant.max_output_tokens。

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

const (
	truncSplitRequirement   = "我需要一个完整的客户关系管理系统（截断后分批提交）"
	truncExhaustRequirement = "我需要一个完整的客户关系管理系统（连续截断）"
)

// truncatedTurn 是在 propose_changes 参数中途以 length 结束的回复。
func truncatedTurn(t *testing.T, full json.RawMessage, expectLast string) fakellm.Turn {
	t.Helper()
	partial, err := json.Marshal(string(full[:len(full)/3])) // 参数只输出了前三分之一
	require.NoError(t, err)
	return fakellm.Turn{Text: "开始生成整套应用。", ExpectLast: expectLast, FinishReason: "length",
		ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: partial}}}
}

func TestV2AssistantTruncatedOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("端到端测试")
	}
	changes := templateChanges(t, "crm")
	// 第一批：对象、角色与流程；第二批：表单、视图与导航（被引用的资源先提交）。
	var first, second []map[string]any
	for _, c := range changes {
		switch c["kind"] {
		case "Form", "View", "Navigation":
			second = append(second, c)
		default:
			first = append(first, c)
		}
	}
	require.NotEmpty(t, first)
	require.NotEmpty(t, second)
	full := proposeArgs("按需求生成完整的客户关系管理应用", changes...)
	const note = "单次输出上限（8192 tokens）被截断"

	e := setupV2(t, v2Options{AI: true, Script: fakellm.Script{Cases: []fakellm.Case{
		{
			Name:  "truncate-then-split",
			Match: "截断后分批提交",
			Turns: []fakellm.Turn{
				truncatedTurn(t, full, ""),
				{Text: "分批提交：先对象、角色与流程。", ExpectLast: note,
					ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: proposeArgs("第一批：对象、角色与流程", first...)}}},
				{Text: "再提交表单、视图与导航。",
					ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: proposeArgs("客户关系管理应用（分两批提交）", second...)}}},
				{Text: "提议已生成，请在右侧逐项确认。"},
			},
		},
		{
			Name:  "truncate-exhausted",
			Match: "连续截断",
			Turns: []fakellm.Turn{
				truncatedTurn(t, full, ""),
				truncatedTurn(t, full, note),
				truncatedTurn(t, full, note),
				truncatedTurn(t, full, note),
				truncatedTurn(t, full, note),
				truncatedTurn(t, full, note),
				truncatedTurn(t, full, note),
			},
		},
	}}})
	// 单次输出上限经 platform.settings.update 的批量形式（人工确认）设置，运行时生效。
	e.confirm(e.admin, "platform.settings.update", map[string]any{"values": map[string]any{"assistant.max_output_tokens": 8192}})
	got := e.callOK(e.admin, "platform.settings.get", map[string]any{"keys": []string{"assistant.max_output_tokens"}})
	assert.EqualValues(t, 8192, got["settings"].(map[string]any)["assistant.max_output_tokens"])

	_, builder := e.makeBuilder("builder_trunc")

	t.Run("截断后分批提交，累积为一个提议", func(t *testing.T) {
		const app = "crm" // 模板中 Workflow 的 document.namespace 为 crm
		e.createDraftApp(builder, app, "客户关系管理", "", truncSplitRequirement)
		code, evs, errOut := e.chat(builder, app, map[string]any{"message": truncSplitRequirement})
		require.Equal(t, http.StatusOK, code, "%v", errOut)
		require.Nil(t, lastEvent(evs, "error"), "不应有错误事件：%v", lastEvent(evs, "error"))
		e.requireNoLLMErrors()

		// 截断计为一次续写（ADR-034），不消耗修复轮次
		assert.Equal(t, 0, countEvents(evs, "fix_round"))
		require.Equal(t, 1, countEvents(evs, "continue_round"))
		cr := lastEvent(evs, "continue_round")
		assert.Equal(t, "truncated", cr["reason"])
		assert.EqualValues(t, 1, cr["round"])

		// 半截的工具调用没有执行：只有两次完整的 propose_changes
		calls := 0
		for _, ev := range evs {
			if ev.Event == "tool_call" && ev.Data["tool"] == "propose_changes" {
				calls++
			}
		}
		assert.Equal(t, 2, calls)

		require.Equal(t, 1, countEvents(evs, "proposal"), "多次提交只输出一个提议")
		p := proposalOf(t, evs)
		assert.EqualValues(t, 0, p["fixRounds"])
		val, _ := p["validation"].(map[string]any)
		assert.Empty(t, val["errors"], "合并后的提议没有 error：%v", val)
		assert.Len(t, proposalItems(t, p), len(changes), "两批资源合并为一个提议")
		res := lastEvent(evs, "result")
		require.NotNil(t, res)
		assert.Equal(t, "end_turn", res["stopReason"])

		// 系统提示词按单次输出上限给出每批资源数
		reqs := e.llm.Requests()
		require.NotEmpty(t, reqs)
		require.Equal(t, "system", reqs[0].Messages[0].Role)
		assert.Contains(t, reqs[0].Messages[0].Content, "每次不超过约 4 个资源")

		// 接受全部变更：合并后的提议可以保存为有效草稿
		code, saved := e.acceptItems(builder, app, p)
		require.Equal(t, 200, code, "%v", saved)
		assert.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])

		// 截断说明不作为界面上的用户消息
		convID, _ := lastEvent(evs, "conversation")["conversationId"].(string)
		conv := e.callOK(builder, app+".assistant.conversation.get", map[string]any{"conversationId": convID})
		users := 0
		for _, m := range asSlice(conv["messages"]) {
			if m.(map[string]any)["role"] == "user" {
				users++
			}
		}
		assert.Equal(t, 1, users)
	})

	t.Run("连续截断到续写上限：明确错误", func(t *testing.T) {
		const app = "crmexhaust"
		e.createDraftApp(builder, app, "客户关系管理", "", truncExhaustRequirement)
		code, evs, errOut := e.chat(builder, app, map[string]any{"message": truncExhaustRequirement})
		require.Equal(t, http.StatusOK, code, "%v", errOut)
		e.requireNoLLMErrors()
		assert.Equal(t, 6, countEvents(evs, "continue_round"), "自动续写上限 6 次（ADR-034）")
		assert.Equal(t, 0, countEvents(evs, "fix_round"))
		assert.Nil(t, lastEvent(evs, "proposal"))
		er := lastEvent(evs, "error")
		require.NotNil(t, er, "应以错误事件结束：%v", evs)
		assert.Equal(t, "unavailable", er["code"])
		assert.NotEqual(t, true, er["retryable"])
		msg, _ := er["message"].(string)
		assert.Contains(t, msg, "模型单次输出超过上限 8192 tokens")
		assert.Contains(t, msg, "单次输出上限")
	})
}

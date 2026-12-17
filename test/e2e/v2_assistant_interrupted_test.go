package e2e

// 缺陷回归（ADR-037）：本轮已形成提议（多批 propose_changes 累积的候选）后，续写或修复中的模型调用出错
// （HTTP 4xx/5xx、流中断等）时，本轮以错误结束、提议不显示、草稿无变更，用户几分钟的生成全部丢失。
// 修复后：已累积的候选照常作为提议输出（带校验结果、尚缺的部分与中断原因），本轮照常保存，随后以 event: error 说明
// 后续步骤失败，用户可接受已形成的变更或继续对话让 AI 补完。

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

func TestV2AssistantInterruptedKeepsProposal(t *testing.T) {
	if testing.Short() {
		t.Skip("端到端测试")
	}
	visitor := templateChanges(t, "visitor")
	first, _ := splitTemplate(visitor, "Object", "Role")
	require.NotEmpty(t, first)

	cases := []struct {
		name, app, match string
		fail             fakellm.Turn
		code             string
	}{
		{"第二次调用返回 500", "visita", "（中断 500）", fakellm.Turn{Status: 500, Error: "上游过载"}, "unavailable"},
		{"第二次调用返回 400", "visitb", "（中断 400）", fakellm.Turn{Status: 400, Error: "请求体过大"}, ""},
		{"第二次调用流中断", "visitc", "（中断流）", fakellm.Turn{Text: "继续生成界面", Error: "连接被重置"}, "unavailable"},
	}
	var script []fakellm.Case
	for _, c := range cases {
		script = append(script, fakellm.Case{Name: c.app, Match: c.match, Turns: []fakellm.Turn{
			{Text: "先提交对象与角色。", ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: proposeArgs("第一批：对象与角色", first...)}}},
			c.fail,
		}})
	}
	e := setupV2(t, v2Options{AI: true, Script: fakellm.Script{Cases: script}})
	_, builder := e.makeBuilder("builder_interrupted")

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := e.forT(t)
			msg := "我需要一个访客登记系统" + c.match
			e.createDraftApp(builder, c.app, "访客登记", "", msg)
			code, evs, errOut := e.chat(builder, c.app, map[string]any{"message": msg})
			require.Equal(t, http.StatusOK, code, "%v", errOut)

			// 提议照常输出，带中断原因与尚缺的部分；随后 done（已保存）与 error（后续步骤失败）
			p := proposalOf(t, evs)
			assert.Len(t, proposalItems(t, p), len(first))
			in, _ := p["interrupted"].(map[string]any)
			require.NotNil(t, in, "提议带中断原因：%v", p)
			assert.NotEmpty(t, in["message"])
			assert.NotEmpty(t, p["incomplete"], "新建应用附尚缺的部分")
			done := lastEvent(evs, "done")
			require.NotNil(t, done, "本轮已保存")
			ev := lastEvent(evs, "error")
			require.NotNil(t, ev, "随后输出错误事件")
			assert.Equal(t, "error", evs[len(evs)-1].Event)
			if c.code != "" {
				assert.Equal(t, c.code, ev["code"])
			}
			assert.Contains(t, ev["hint"], "提议")
			assert.Nil(t, lastEvent(evs, "result"))

			// 会话照常保存：conversation.get 还原出带提议的整轮回复
			convID, _ := lastEvent(evs, "conversation")["conversationId"].(string)
			conv := e.callOK(builder, c.app+".assistant.conversation.get", map[string]any{"conversationId": convID})
			msgs := asSlice(conv["messages"])
			require.Len(t, msgs, 2)
			bot := msgs[1].(map[string]any)
			assert.Equal(t, done["messageId"], bot["id"])
			hasProposal := false
			for _, part := range asSlice(bot["parts"]) {
				if part.(map[string]any)["type"] == "proposal" {
					hasProposal = true
				}
			}
			assert.True(t, hasProposal, "保存的回复含提议：%v", bot)

			// 草稿可接受
			code, saved := e.acceptItems(builder, c.app, p)
			require.Equal(t, 200, code, "%v", saved)
		})
	}
	e.requireNoLLMErrors()
}

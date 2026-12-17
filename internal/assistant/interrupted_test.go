package assistant

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 本轮已形成提议后，后续模型调用出错（ADR-037，第 14.3.2 节）：已累积的候选照常作为提议输出（带校验结果、尚缺的部分与
// 中断原因），本轮照常保存，错误仍由适配器以 event: error 输出。

const appOnlyDSL = "apiVersion: paas.example.com/v1\nkind: Application\nmetadata:\n  name: crm\n"

func TestModelErrorAfterProposalKeepsProposal(t *testing.T) {
	// 第一批提交后，第二次模型调用返回 500（脚本用完）
	h := newHarness(t, toolReply("propose_changes", proposeArgs("第一批：对象", upsert("Object", "a", objA))))
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"source": appOnlyDSL})
	f := &fakeDSL{}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "新建一个应用"})
	require.Error(t, err, "错误仍交给适配器以 event: error 输出")
	assert.Nil(t, out)
	ce := contract.AsError(err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.Contains(t, ce.Hint, "提议", "错误说明已形成的提议照常输出、可以继续对话")
	assert.Empty(t, h.sink.byName("error"), "助手本身不输出 error 事件")

	ps := h.sink.byName(EventProposal)
	require.Len(t, ps, 1, "已累积的候选照常作为提议输出")
	p := ps[0]["proposal"].(map[string]any)
	assert.Len(t, p["items"], 1)
	in, _ := p["interrupted"].(map[string]any)
	require.NotNil(t, in, "提议带中断原因")
	assert.Equal(t, "unavailable", in["code"])
	assert.Contains(t, p["incomplete"], "对象 a 没有 Form", "新建应用附尚缺的部分")
	require.Len(t, h.sink.byName(EventDone), 1, "本轮已保存")
	types := h.sink.types()
	assert.Equal(t, EventDone, types[len(types)-1])

	// 会话照常保存：结果带提议、停止原因 error 与错误
	id, _ := uuid.Parse(h.sink.byName(EventConversation)[0]["conversationId"].(string))
	msgs, err := h.store.Messages(context.Background(), id)
	require.NoError(t, err)
	last := msgs[len(msgs)-1]
	require.NotNil(t, last.Result)
	var res ChatOutput
	require.NoError(t, json.Unmarshal(last.Result, &res))
	assert.Equal(t, "error", res.StopReason)
	require.NotNil(t, res.Error)
	var proposal *Proposal
	note := ""
	for _, part := range res.Message.Parts {
		switch part.Type {
		case PartProposal:
			proposal = part.Proposal
		case PartText:
			note += part.Text
		}
	}
	require.NotNil(t, proposal)
	assert.Equal(t, res.Message.ID, proposal.ID)
	require.NotNil(t, proposal.Interrupted)
	assert.Contains(t, note, "后续步骤出错", "消息中说明本轮未完成")
	assert.Contains(t, note, "继续对话")

	// 下一轮可以继续：会话历史完整
	h.model.fallback = textReply("好的")
	_, err = h.chat(t, ChatInput{ConversationID: id.String(), Message: "继续"})
	require.NoError(t, err)
}

// 截断续写次数用尽（以错误结束）时同样保留已形成的提议。
func TestTruncationExhaustedAfterProposalKeepsProposal(t *testing.T) {
	h := newHarness(t, toolReply("propose_changes", proposeArgs("第一批：对象", upsert("Object", "a", objA))))
	h.model.fallback = truncatedTextReply("很长的输出")
	h.svc.opts.Limits.MaxContinueRounds = 1
	f := &fakeDSL{}
	f.install(t, h)
	_, err := h.chat(t, ChatInput{Message: "加对象 a"})
	require.Error(t, err)
	require.Len(t, h.sink.byName(EventProposal), 1)
	require.Len(t, h.sink.byName(EventDone), 1)
}

// 本轮尚无候选时只返回错误（不输出提议，也不发 done）。
func TestModelErrorWithoutProposalOnlyError(t *testing.T) {
	h := newHarness(t, toolReply("dsl_get", `{}`))
	_, err := h.chat(t, ChatInput{Message: "读取"})
	require.Error(t, err)
	assert.Empty(t, contract.AsError(err).Hint)
	assert.Empty(t, h.sink.byName(EventProposal))
	assert.Empty(t, h.sink.byName(EventDone))
}

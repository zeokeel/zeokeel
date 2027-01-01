package assistant

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 新建应用的完整性与 final（第 14.3.2 节、ADR-039）：final: true 不能结束不完整的新应用。

const blankApp = "apiVersion: zeokeel.com/v1\nkind: Application\nmetadata:\n  name: crm\n"

func tableView(name, obj string) string {
	return "apiVersion: zeokeel.com/v1\nkind: View\nmetadata:\n  name: " + name + "\nspec: {object: " + obj + ", type: table}\n"
}

func objForm(name, obj string) string {
	return "apiVersion: zeokeel.com/v1\nkind: Form\nmetadata:\n  name: " + name + "\nspec:\n  object: " + obj +
		"\n  uischema:\n    type: VerticalLayout\n    elements:\n      - {type: Control, scope: '#/properties/title'}\n"
}

const navAll = "apiVersion: zeokeel.com/v1\nkind: Navigation\nmetadata:\n  name: main\nspec:\n  items:\n    - {view: a_list}\n    - {view: b_list}\n    - {object: c}\n"

// threeObjects 是三个对象各有表单与列表视图、一个角色的变更；导航只覆盖 a。
func threeObjects() []map[string]any {
	var out []map[string]any
	for _, o := range []string{"a", "b", "c"} {
		out = append(out, upsert("Object", o, hintObjectYAML(o, "title")), upsert("Form", o+"_form", objForm(o+"_form", o)),
			upsert("View", o+"_list", tableView(o+"_list", o)))
	}
	return append(out, upsert("Role", "r", roleR), upsert("Navigation", "main", navN))
}

// 模型带 final: true 提交，但导航漏掉两个对象：工具结果说明 final 不能结束本轮并逐项给出指引；模型以文本结束时
// 平台续写一次（列出具体缺项与修正方法），模型补齐导航后得到完整提议。
func TestFinalButIncompleteNavigationAutoContinues(t *testing.T) {
	h := newHarness(t,
		toolReply("propose_changes", finalArgs("完整应用", threeObjects()...)),
		textReply("应用已生成"),
		toolReply("propose_changes", finalArgs("补齐导航", upsert("Navigation", "main", navAll))),
		textReply("导航已补齐"))
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"source": blankApp})
	f := &fakeDSL{}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "新建一个应用"})
	require.NoError(t, err)
	assert.Equal(t, 4, h.model.calls())

	r1 := lastToolResults(h.model.request(1))[0]["content"].(string)
	assert.Contains(t, r1, "导航未覆盖对象 b")
	assert.Contains(t, r1, "final: true", "说明 final 不能结束不完整的新应用")
	assert.Contains(t, r1, "{view: b_list}", "指引给出具体入口")

	note := lastUserText(h.model.request(2))
	assert.Contains(t, note, "导航未覆盖对象 b：请在 Navigation/main")
	assert.Contains(t, note, "导航未覆盖对象 c：请在 Navigation/main")
	assert.Contains(t, note, "{view: c_list}")
	assert.NotContains(t, note, "导航未覆盖对象 a")
	cr := h.sink.byName(EventContinueRound)
	require.Len(t, cr, 1)
	assert.Equal(t, "incomplete", cr[0]["reason"])

	require.NotNil(t, out.Proposal)
	assert.Empty(t, out.Proposal.Incomplete)
	assert.Equal(t, string(StopEndTurn), out.StopReason)
	assert.Equal(t, "导航已补齐", out.Reply)
}

// run7（create_crm）：模型一直在分批提交，本轮在模型调用次数上限处结束，从未以文本结束，自动续写没有机会触发。
// 修复后：调用次数用尽时新建应用仍不完整且续写次数未用尽，计为一次续写（reason incomplete）继续，说明中列出缺项。
func TestModelCallLimitStillCompletesNewApp(t *testing.T) {
	changes := threeObjects()
	h := newHarness(t,
		toolReply("propose_changes", proposeArgs("第一批", changes[:5]...)),
		toolReply("propose_changes", proposeArgs("第二批", changes[5:]...)),
		toolReply("propose_changes", finalArgs("补齐导航", upsert("Navigation", "main", navAll))),
		textReply("已完成"))
	h.svc.opts.Limits.MaxModelCalls = 2
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"source": blankApp})
	f := &fakeDSL{}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "新建一个应用"})
	require.NoError(t, err)
	assert.Equal(t, 3, h.model.calls(), "上限 2 次 + 1 次补齐续写；补齐后达到上限即结束")
	note := lastUserText(h.model.request(2))
	assert.Contains(t, note, "模型调用次数")
	assert.Contains(t, note, "导航未覆盖对象 b：请在 Navigation/main")
	cr := h.sink.byName(EventContinueRound)
	require.Len(t, cr, 1)
	assert.Equal(t, "incomplete", cr[0]["reason"])
	require.NotNil(t, out.Proposal)
	assert.Empty(t, out.Proposal.Incomplete)
	assert.Equal(t, StoppedLimit, out.StopReason)
}

// 续写次数也用尽时本轮在调用上限处结束：结束说明列出尚缺的部分，便于用户继续对话补完。
func TestModelCallLimitIncompleteNoteListsGaps(t *testing.T) {
	changes := threeObjects()
	h := newHarness(t, toolReply("propose_changes", proposeArgs("第一批", changes...)))
	h.model.fallback = toolReply("propose_changes", proposeArgs("又一批", upsert("Role", "r", roleR)))
	h.svc.opts.Limits.MaxModelCalls = 2
	h.svc.opts.Limits.MaxContinueRounds = 1
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"source": blankApp})
	f := &fakeDSL{}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "新建一个应用"})
	require.NoError(t, err)
	assert.Equal(t, 3, h.model.calls())
	assert.Equal(t, StoppedLimit, out.StopReason)
	assert.Contains(t, out.Reply, "已达到本轮模型调用次数上限")
	assert.Contains(t, out.Reply, "尚缺：导航未覆盖对象 b")
	require.NotNil(t, out.Proposal)
	assert.Equal(t, []string{"导航未覆盖对象 b", "导航未覆盖对象 c"}, out.Proposal.Incomplete)
}

// 模型调用次数用尽时若候选仍有可修复的校验错误（修复轮次未用尽），也应追加一次续写让模型修复，而不是直接以“调用上限”结束。
func TestModelCallLimitContinuesToFixValidationErrors(t *testing.T) {
	changes := threeObjects()
	changes = append(changes[:len(changes)-1], upsert("Navigation", "main", navAll))
	h := newHarness(t,
		toolReply("propose_changes", proposeArgs("完整应用", changes...)),
		toolReply("propose_changes", proposeArgs("修复对象", upsert("Object", "a", hintObjectYAML("a", "title")))),
		textReply("已完成"))
	h.svc.opts.Limits.MaxModelCalls = 1
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"source": blankApp})
	f := &fakeDSL{errsFor: func(n int) []any {
		if n == 0 {
			return []any{map[string]any{"severity": "error", "code": "structure", "kind": "Object", "name": "a", "path": "/spec", "message": "对象 a 缺少 title"}}
		}
		return nil
	}}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "新建一个应用"})
	require.NoError(t, err)
	assert.Equal(t, 2, h.model.calls(), "模型调用上限 1 次 + 1 次校验修复续写")
	note := lastUserText(h.model.request(1))
	assert.Contains(t, note, "校验错误")
	assert.Contains(t, note, "对象 a 缺少 title")
	cr := h.sink.byName(EventContinueRound)
	require.Len(t, cr, 1)
	assert.Equal(t, "errors", cr[0]["reason"])
	require.NotNil(t, out.Proposal)
	assert.Empty(t, out.Proposal.Validation.Errors)
	assert.Equal(t, 1, out.Proposal.FixRounds)
}

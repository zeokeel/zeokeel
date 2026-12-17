package e2e

// 缺陷回归（ADR-034）：真实模型评测 "一句话新建整套应用" 时，模型按 ADR-032 分批提交，但中间批次中 "引用尚未提交的资源"
// 与真实的校验错误都消耗共享的修复轮次（max_fix_rounds = 3），轮次耗尽后其余批次（视图、表单、导航）从未提交，
// 应用不完整；模型以文本结束时也没有人提醒它应用还缺什么。
// 修复后：中间批次中的待定引用不计错误、不消耗修复轮次；只有修改出错资源的提交计为一轮修复；最后一批以 final: true 声明完成；
// 新建应用以文本结束但不完整时平台自动提示继续（续写次数单独计数）。

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

const (
	batchRequirement    = "我需要一个完整的客户关系管理系统（分三批提交）"
	continueRequirement = "我需要一个访客登记系统（以文本结束后自动续写）"
)

func finalProposeArgs(summary string, changes ...map[string]any) []byte {
	b := proposeArgs(summary, changes...)
	return append(b[:len(b)-1], []byte(`,"final":true}`)...)
}

// splitTemplate 按 kind 把模板资源分组。
func splitTemplate(changes []map[string]any, kinds ...string) (in, out []map[string]any) {
	set := map[string]bool{}
	for _, k := range kinds {
		set[k] = true
	}
	for _, c := range changes {
		if set[c["kind"].(string)] {
			in = append(in, c)
		} else {
			out = append(out, c)
		}
	}
	return in, out
}

func TestV2AssistantBatchedCreate(t *testing.T) {
	if testing.Short() {
		t.Skip("端到端测试")
	}
	crm := templateChanges(t, "crm")
	// 第 1 批：视图与导航（引用的对象尚未提交 → 待定）；第 2 批：对象与表单（一个表单 scope 写错 → 真实错误）；
	// 第 3 批（final）：修复的表单 + 其余资源。
	b1, rest := splitTemplate(crm, "View", "Navigation")
	b2, b3 := splitTemplate(rest, "Object", "Form")
	require.NotEmpty(t, b1)
	require.NotEmpty(t, b3)
	var brokenForm, fixedForm map[string]any
	for i, c := range b2 {
		if c["kind"] == "Form" && brokenForm == nil {
			y := c["yaml"].(string)
			require.Contains(t, y, "#/properties/")
			bad := map[string]any{"op": "upsert", "kind": "Form", "name": c["name"], "yaml": strings.Replace(y, "#/properties/", "#/properties/zz_missing_", 1)}
			brokenForm, fixedForm = bad, c
			b2[i] = bad
		}
	}
	require.NotNil(t, brokenForm)
	b3 = append([]map[string]any{fixedForm}, b3...)

	// 第三个场景：final: true，但导航漏掉两个对象（run7 create_crm 的缺陷形态，ADR-039）；用 itsm 模板（流程的 namespace 须等于应用 key）。
	navFull, navRest := splitTemplate(templateChanges(t, "itsm"), "Navigation")
	require.Len(t, navFull, 1)
	var navObjs []string
	tableOf := map[string]string{}
	for _, c := range navRest {
		y := c["yaml"].(string)
		if c["kind"] == "Object" {
			navObjs = append(navObjs, c["name"].(string))
		}
		if c["kind"] == "View" && strings.Contains(y, "type: table") {
			for _, line := range strings.Split(y, "\n") {
				if o, ok := strings.CutPrefix(strings.TrimSpace(line), "object: "); ok && tableOf[o] == "" {
					tableOf[o] = c["name"].(string)
				}
			}
		}
	}
	require.GreaterOrEqual(t, len(navObjs), 3)
	missing := navObjs[len(navObjs)-2:]
	var navItems strings.Builder
	for _, o := range navObjs[:len(navObjs)-2] {
		require.NotEmpty(t, tableOf[o], "模板对象 %s 应有 table 视图", o)
		navItems.WriteString("    - {view: " + tableOf[o] + "}\n")
	}
	partialNav := upsert("Navigation", "main", "apiVersion: paas.example.com/v1\nkind: Navigation\nmetadata: {name: main, title: 主菜单}\nspec:\n  items:\n"+navItems.String())

	visitor := templateChanges(t, "visitor")
	// 先提交对象、角色、流程与审批，再提交界面；公开表单引用表单，按系统提示的顺序与界面一起提交（ADR-089）。
	v1, v2 := splitTemplate(visitor, "View", "Form", "Navigation", "PublicForm", "PrintTemplate")
	v1, v2 = v2, v1

	e := setupV2(t, v2Options{AI: true, Script: fakellm.Script{Cases: []fakellm.Case{
		{
			Name:  "three-batches",
			Match: "分三批提交",
			Turns: []fakellm.Turn{
				{Text: "先提交视图与导航。", ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: proposeArgs("第一批：视图与导航", b1...)}}},
				{Text: "再提交对象与表单。", ExpectLast: "pending",
					ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: proposeArgs("第二批：对象与表单", b2...)}}},
				{Text: "修正表单并提交其余资源。", ExpectLast: "zz_missing_",
					ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: finalProposeArgs("客户关系管理应用（分三批提交）", b3...)}}},
				{Text: "提议已生成，请在右侧逐项确认。"},
			},
		},
		{
			Name:  "auto-continue",
			Match: "自动续写",
			Turns: []fakellm.Turn{
				{Text: "先提交对象、角色与流程。", ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: proposeArgs("第一批", v1...)}}},
				{Text: "对象与流程已提交。"},
				{Text: "补齐表单、视图与导航。", ExpectLast: "新建应用尚不完整",
					ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: finalProposeArgs("访客登记应用", v2...)}}},
				{Text: "完整应用已生成。"},
			},
		},
		{
			Name:  "final-missing-nav",
			Match: "导航漏项",
			Turns: []fakellm.Turn{
				{Text: "一次提交整套应用。", ToolCalls: []fakellm.ToolCall{{Name: "propose_changes",
					Arguments: finalProposeArgs("IT 服务管理应用", append(append([]map[string]any{}, navRest...), partialNav)...)}}},
				{Text: "应用已生成。", ExpectLast: "导航未覆盖对象 " + missing[0]},
				{Text: "补齐导航。", ExpectLast: "请在 Navigation/main 的 spec.items 中为其添加入口",
					ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: finalProposeArgs("补齐导航", navFull...)}}},
				{Text: "导航已补齐，完整应用已生成。"},
			},
		},
	}}})
	_, builder := e.makeBuilder("builder_batch")

	t.Run("分三批提交：待定引用不计错误，修复轮次 = 1", func(t *testing.T) {
		const app = "crm"
		e.createDraftApp(builder, app, "客户关系管理", "", batchRequirement)
		code, evs, errOut := e.chat(builder, app, map[string]any{"message": batchRequirement})
		require.Equal(t, http.StatusOK, code, "%v", errOut)
		require.Nil(t, lastEvent(evs, "error"), "不应有错误事件：%v", lastEvent(evs, "error"))
		e.requireNoLLMErrors()

		require.Equal(t, 3, countEvents(evs, "batch"))
		require.Equal(t, 1, countEvents(evs, "fix_round"), "只有修改出错资源的提交计为修复")
		assert.Equal(t, 0, countEvents(evs, "continue_round"))
		var batches []map[string]any
		for _, ev := range evs {
			if ev.Event == "batch" {
				batches = append(batches, ev.Data)
			}
		}
		assert.Greater(t, batches[0]["pending"], float64(0), "第 1 批引用尚未提交的对象：待定")
		assert.EqualValues(t, 0, batches[0]["errors"])
		assert.EqualValues(t, 1, batches[1]["errors"], "第 2 批：表单 scope 错误")
		assert.Equal(t, true, batches[2]["final"])
		assert.EqualValues(t, 0, batches[2]["errors"])
		assert.EqualValues(t, 0, batches[2]["pending"])

		// 第 2 批的工具结果带修正指引：对象实际存在的字段与出错位置的当前片段
		var second string
		for _, r := range e.llm.Requests() {
			if r.Case == "three-batches" && r.Turn == 2 {
				second = r.Messages[len(r.Messages)-1].Content
			}
		}
		assert.Contains(t, second, `"hint"`)
		assert.Contains(t, second, "的字段：")
		assert.Contains(t, second, `"current"`)

		require.Equal(t, 1, countEvents(evs, "proposal"), "多批只输出一个提议")
		p := proposalOf(t, evs)
		assert.EqualValues(t, 1, p["fixRounds"])
		val, _ := p["validation"].(map[string]any)
		assert.Empty(t, val["errors"], "最终提议没有 error：%v", val)
		assert.Len(t, proposalItems(t, p), len(crm))
		code, saved := e.acceptItems(builder, app, p)
		require.Equal(t, 200, code, "%v", saved)
		assert.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])
	})

	t.Run("以文本结束但应用不完整：自动续写一次后完成", func(t *testing.T) {
		const app = "visitor"
		e.createDraftApp(builder, app, "访客登记", "", continueRequirement)
		code, evs, errOut := e.chat(builder, app, map[string]any{"message": continueRequirement})
		require.Equal(t, http.StatusOK, code, "%v", errOut)
		require.Nil(t, lastEvent(evs, "error"), "不应有错误事件：%v", lastEvent(evs, "error"))
		e.requireNoLLMErrors()

		require.Equal(t, 1, countEvents(evs, "continue_round"))
		cr := lastEvent(evs, "continue_round")
		assert.Equal(t, "incomplete", cr["reason"])
		assert.EqualValues(t, 1, cr["round"])
		assert.Equal(t, 0, countEvents(evs, "fix_round"))
		p := proposalOf(t, evs)
		assert.EqualValues(t, 0, p["fixRounds"])
		val, _ := p["validation"].(map[string]any)
		assert.Empty(t, val["errors"], "%v", val)
		assert.Len(t, proposalItems(t, p), len(visitor))
		res := lastEvent(evs, "result")
		require.NotNil(t, res)
		assert.Equal(t, "end_turn", res["stopReason"])

		// 续写说明不作为界面上的用户消息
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

	t.Run("final: true 但导航漏掉两个对象：平台续写一次并列出缺项，模型补齐后得到完整提议", func(t *testing.T) {
		const app = "itsm"
		const req = "我需要一个 IT 服务管理系统（导航漏项）"
		e.createDraftApp(builder, app, "IT 服务管理", "", req)
		code, evs, errOut := e.chat(builder, app, map[string]any{"message": req})
		require.Equal(t, http.StatusOK, code, "%v", errOut)
		require.Nil(t, lastEvent(evs, "error"), "不应有错误事件：%v", lastEvent(evs, "error"))
		e.requireNoLLMErrors()

		// 第 1 批（final）的工具结果：说明 final 不能结束不完整的新应用，并给出缺项与具体入口
		var first, note string
		for _, r := range e.llm.Requests() {
			if r.Case != "final-missing-nav" {
				continue
			}
			switch r.Turn {
			case 1:
				first = r.Messages[len(r.Messages)-1].Content
			case 2:
				note = r.Messages[len(r.Messages)-1].Content
			}
		}
		for _, o := range missing {
			assert.Contains(t, first, "导航未覆盖对象 "+o)
			assert.Contains(t, note, "导航未覆盖对象 "+o+"：请在 Navigation/main")
			if v := tableOf[o]; v != "" {
				assert.Contains(t, note, "{view: "+v+"}")
			}
		}
		assert.Contains(t, first, "final: true")
		assert.Contains(t, note, "包含已有菜单项的完整 YAML")

		require.Equal(t, 1, countEvents(evs, "continue_round"))
		assert.Equal(t, "incomplete", lastEvent(evs, "continue_round")["reason"])
		assert.Equal(t, 2, countEvents(evs, "batch"))
		p := proposalOf(t, evs)
		assert.Nil(t, p["incomplete"], "补齐后的提议是完整应用：%v", p["incomplete"])
		val, _ := p["validation"].(map[string]any)
		assert.Empty(t, val["errors"], "%v", val)
		assert.Equal(t, "end_turn", lastEvent(evs, "result")["stopReason"])
		code, saved := e.acceptItems(builder, app, p)
		require.Equal(t, 200, code, "%v", saved)
		assert.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])
	})
}

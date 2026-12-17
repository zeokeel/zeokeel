package assistant

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 分批提交与修复轮次（第 14.3.2 节、ADR-034）。

func codeDiag(code, kind, name, path, msg string) map[string]any {
	return map[string]any{"severity": "error", "code": code, "kind": kind, "name": name, "path": path, "line": 3, "column": 1, "message": msg}
}

func finalArgs(summary string, changes ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"summary": summary, "final": true, "changes": changes})
	return string(b)
}

const (
	viewV  = "apiVersion: paas.example.com/v1\nkind: View\nmetadata:\n  name: a_list\nspec: {object: a, type: table}\n"
	formF  = "apiVersion: paas.example.com/v1\nkind: Form\nmetadata:\n  name: a_form\nspec:\n  object: a\n  uischema:\n    type: VerticalLayout\n    elements:\n      - {type: Control, scope: '#/properties/zz'}\n"
	formOK = "apiVersion: paas.example.com/v1\nkind: Form\nmetadata:\n  name: a_form\nspec:\n  object: a\n  uischema:\n    type: VerticalLayout\n    elements:\n      - {type: Control, scope: '#/properties/title'}\n"
	roleR  = "apiVersion: paas.example.com/v1\nkind: Role\nmetadata:\n  name: r\nspec:\n  permissions: []\n"
	navN   = "apiVersion: paas.example.com/v1\nkind: Navigation\nmetadata:\n  name: main\nspec:\n  items:\n    - {object: a}\n"
)

var (
	objA     = hintObjectYAML("a", "title")
	pendingA = codeDiag("reference", "View", "a_list", "/spec/object", `对象 "a" 不存在`)
	scopeErr = codeDiag("reference", "Form", "a_form", "/spec/uischema/elements/0/scope", `scope "#/properties/zz" 应为 "#/properties/<字段名>" 且字段 "zz" 存在`)
)

// 第 1 批引用尚未提交的对象（待定，不计错误）；第 2 批有一个真实错误，下一次提交修复（计 1 轮）；第 3 批声明完成。
func TestBatchesDoNotConsumeFixRounds(t *testing.T) {
	h := newHarness(t,
		toolReply("propose_changes", proposeArgs("第一批：视图", upsert("View", "a_list", viewV))),
		toolReply("propose_changes", proposeArgs("第二批：对象与表单", upsert("Object", "a", objA), upsert("Form", "a_form", formF))),
		toolReply("propose_changes", finalArgs("完整应用", upsert("Form", "a_form", formOK), upsert("Role", "r", roleR))),
		textReply("已分三批提交"))
	f := &fakeDSL{errsFor: func(n int) []any {
		switch n {
		case 0:
			return []any{pendingA}
		case 1:
			return []any{scopeErr}
		}
		return nil
	}}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "加对象 a"})
	require.NoError(t, err)
	require.Len(t, f.validates, 3)

	r1 := lastToolResults(h.model.request(1))[0]["content"].(string)
	assert.Contains(t, r1, `"pending"`)
	assert.Contains(t, r1, "待定")
	assert.Contains(t, r1, `"errors":[]`)
	assert.NotContains(t, r1, "自动修复第")

	r2 := lastToolResults(h.model.request(2))[0]["content"].(string)
	assert.Contains(t, r2, "Form/a_form")
	assert.Contains(t, r2, `"hint"`)
	assert.Contains(t, r2, `"current"`)
	assert.Contains(t, r2, "对象 a 的字段：title", "列出对象实际存在的字段")

	fr := h.sink.byName(EventFixRound)
	require.Len(t, fr, 1, "只有修改出错资源的提交计为修复轮次")
	assert.Equal(t, map[string]any{"round": float64(1), "errors": float64(1)}, fr[0])
	bs := h.sink.byName(EventBatch)
	require.Len(t, bs, 3)
	assert.Equal(t, float64(1), bs[0]["batch"])
	assert.Equal(t, float64(1), bs[0]["pending"])
	assert.Equal(t, true, bs[2]["final"])

	require.NotNil(t, out.Proposal)
	assert.Equal(t, 1, out.Proposal.FixRounds)
	assert.Empty(t, out.Proposal.Validation.Errors)
	assert.Len(t, out.Proposal.Items, 4)
	assert.Len(t, f.plans, 1)
	assert.Empty(t, h.sink.byName(EventContinueRound))
}

// final 批次中的 "引用尚未提交的资源" 是错误。
func TestPendingIsErrorInFinalBatch(t *testing.T) {
	h := newHarness(t, toolReply("propose_changes", finalArgs("视图", upsert("View", "a_list", viewV))), textReply("好"), textReply("仍未解决"))
	h.svc.opts.Limits.MaxContinueRounds = 1
	f := &fakeDSL{errsFor: func(int) []any { return []any{pendingA} }}
	f.install(t, h)
	_, err := h.chat(t, ChatInput{Message: "x"})
	require.NoError(t, err)
	r := lastToolResults(h.model.request(1))[0]["content"].(string)
	var v struct {
		Errors  []fixError `json:"errors"`
		Pending []fixError `json:"pending"`
	}
	require.NoError(t, json.Unmarshal([]byte(r), &v))
	assert.Len(t, v.Errors, 1)
	assert.Empty(t, v.Pending)
}

// 修复轮次用尽后：不能再修改出错的资源，但仍可提交其余批次（不再因修复上限而中断整套应用的生成）。
func TestBatchesContinueAfterFixRoundsExhausted(t *testing.T) {
	roleBad := codeDiag("expr", "Role", "r", "/spec/permissions", "CEL 表达式错误：未定义的字段 'x'")
	h := newHarness(t,
		toolReply("propose_changes", proposeArgs("角色", upsert("Role", "r", roleR))),
		toolReply("propose_changes", proposeArgs("修复角色", upsert("Role", "r", roleR+"#2\n"))),
		toolReply("propose_changes", proposeArgs("下一批", upsert("Object", "b", objYAML("b", "spec: {}\n")))),
		toolReply("propose_changes", proposeArgs("再修", upsert("Role", "r", roleR+"#3\n"))),
		textReply("有一个问题未能修复"))
	h.svc.opts.Settings = fixedSettings{s: Settings{Provider: ProviderAnthropic, BaseURL: h.model.srv.URL, APIKey: "k", MaxFixRounds: ptr(1)}}
	h.svc.opts.Limits.MaxContinueRounds = 1
	f := &fakeDSL{errsFor: func(int) []any { return []any{roleBad} }}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "x"})
	require.NoError(t, err)
	assert.Len(t, f.validates, 3, "第 3 批（不涉及出错资源）照常校验，第 4 次（修改出错资源）被拒绝")
	r2 := lastToolResults(h.model.request(2))[0]["content"].(string)
	assert.Contains(t, r2, "自动修复上限")
	assert.Contains(t, r2, "继续提交")
	r4 := lastToolResults(h.model.request(4))[0]
	assert.Equal(t, true, r4["is_error"])
	assert.Contains(t, r4["content"], "自动修复上限")
	require.NotNil(t, out.Proposal)
	assert.Equal(t, 1, out.Proposal.FixRounds)
	assert.Len(t, out.Proposal.Items, 2)
	assert.Len(t, out.Proposal.Validation.Errors, 1)
}

// 模型以文本结束但候选仍有错误：追加平台说明要求修复（消耗一次续写），之后的修复计为一轮。
func TestTextEndWithErrorsPromptsFix(t *testing.T) {
	bad := codeDiag("expr", "Object", "a", "/spec", "CEL 表达式错误：未定义的字段 'x'")
	h := newHarness(t,
		toolReply("propose_changes", proposeArgs("对象", upsert("Object", "a", objA))),
		textReply("完成了"),
		toolReply("propose_changes", finalArgs("修复", upsert("Object", "a", hintObjectYAML("a", "title", "x")))),
		textReply("已修复"))
	f := &fakeDSL{errsFor: func(n int) []any {
		if n == 0 {
			return []any{bad}
		}
		return nil
	}}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "x"})
	require.NoError(t, err)
	assert.Equal(t, 4, h.model.calls())
	note := lastUserText(h.model.request(2))
	assert.Contains(t, note, "【系统说明】")
	assert.Contains(t, note, "未定义的字段 'x'")
	assert.Contains(t, note, "propose_changes")
	cr := h.sink.byName(EventContinueRound)
	require.Len(t, cr, 1)
	assert.Equal(t, "errors", cr[0]["reason"])
	require.NotNil(t, out.Proposal)
	assert.Equal(t, 1, out.Proposal.FixRounds)
	assert.Empty(t, out.Proposal.Validation.Errors)
	assert.Equal(t, "已修复", out.Reply)
}

// 新建应用：模型以文本结束但应用不完整（对象缺 Form / table 视图 / Navigation）时自动提示继续，补齐后结束。
func TestNewAppIncompleteAutoContinues(t *testing.T) {
	h := newHarness(t,
		toolReply("propose_changes", proposeArgs("对象", upsert("Object", "a", objA))),
		textReply("先到这里"),
		toolReply("propose_changes", finalArgs("界面与权限", upsert("Form", "a_form", formOK), upsert("View", "a_list", viewV),
			upsert("Navigation", "main", navN), upsert("Role", "r", roleR))),
		textReply("完整应用已生成"))
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"source": "apiVersion: paas.example.com/v1\nkind: Application\nmetadata:\n  name: crm\n"})
	f := &fakeDSL{}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "新建一个应用"})
	require.NoError(t, err)
	assert.Equal(t, 4, h.model.calls())
	r1 := lastToolResults(h.model.request(1))[0]["content"].(string)
	assert.Contains(t, r1, `"incomplete"`, "新建应用时每批结果附上尚缺的部分")
	assert.Contains(t, r1, "对象 a 没有 Form")
	note := lastUserText(h.model.request(2))
	assert.Contains(t, note, "新建应用尚不完整")
	assert.Contains(t, note, "对象 a 没有 table 视图")
	assert.Contains(t, note, "没有 Navigation")
	cr := h.sink.byName(EventContinueRound)
	require.Len(t, cr, 1)
	assert.Equal(t, "incomplete", cr[0]["reason"])
	require.NotNil(t, out.Proposal)
	assert.Len(t, out.Proposal.Items, 5)
	assert.Equal(t, 0, out.Proposal.FixRounds)
}

// 自动续写有上限（Limits.MaxContinueRounds）；没有提议的轮次不自动续写。
func TestAutoContinueCapped(t *testing.T) {
	h := newHarness(t, toolReply("propose_changes", proposeArgs("对象", upsert("Object", "a", objA))))
	h.model.fallback = textReply("先到这里")
	h.svc.opts.Limits.MaxContinueRounds = 2
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"source": "apiVersion: paas.example.com/v1\nkind: Application\nmetadata:\n  name: crm\n"})
	f := &fakeDSL{}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "新建一个应用"})
	require.NoError(t, err)
	assert.Equal(t, 4, h.model.calls(), "提交 + 2 次续写 + 最后一次文本")
	assert.Len(t, h.sink.byName(EventContinueRound), 2)
	require.NotNil(t, out.Proposal)

	h = newHarness(t, textReply("你好，我可以帮你设计应用"))
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"source": "apiVersion: paas.example.com/v1\nkind: Application\nmetadata:\n  name: crm\n"})
	_, err = h.chat(t, ChatInput{Message: "你能做什么"})
	require.NoError(t, err)
	assert.Equal(t, 1, h.model.calls())
}

// propose_changes 的输入说明包含可选的 final（完成信号）。
func TestProposeChangesSchemaHasFinal(t *testing.T) {
	var s map[string]any
	require.NoError(t, json.Unmarshal([]byte(proposeChangesSchema), &s))
	props := s["properties"].(map[string]any)
	fin, ok := props["final"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "boolean", fin["type"])
	assert.NotContains(t, s["required"], "final")
	assert.Contains(t, proposeChangesDesc, "final")
}

// propose_changes 的 kind 枚举覆盖全部 DSL kind（含主从单据的 Posting、Conversion，ADR-065、066）；两者归入 "流程" 分组。
func TestProposeChangesKindsCoverPostingConversion(t *testing.T) {
	var s struct {
		Properties struct {
			Changes struct {
				Items struct {
					Properties struct {
						Kind struct {
							Enum []string `json:"enum"`
						} `json:"kind"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"changes"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(proposeChangesSchema), &s))
	enum := s.Properties.Changes.Items.Properties.Kind.Enum
	assert.Contains(t, enum, "Posting")
	assert.Contains(t, enum, "Conversion")
	assert.Equal(t, GroupFlow, GroupOf("Posting"))
	assert.Equal(t, GroupFlow, GroupOf("Conversion"))
}

// M4 新 kind（ADR-081、086、087）：propose_changes 可以提议入站接口、公开表单与打印模板；
// 入站接口归 "集成"，公开表单与打印模板是面向人的界面与输出，归 "界面"（ADR-089）。
func TestProposeChangesKindsCoverM4(t *testing.T) {
	var s struct {
		Properties struct {
			Changes struct {
				Items struct {
					Properties struct {
						Kind struct {
							Enum []string `json:"enum"`
						} `json:"kind"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"changes"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(proposeChangesSchema), &s))
	enum := s.Properties.Changes.Items.Properties.Kind.Enum
	for _, k := range []string{"Inbound", "PublicForm", "PrintTemplate"} {
		assert.Contains(t, enum, k)
		assert.Contains(t, systemPromptKinds, k, "系统提示词列出的资源类型")
	}
	assert.Equal(t, GroupIntegration, GroupOf("Inbound"))
	assert.Equal(t, GroupUI, GroupOf("PublicForm"))
	assert.Equal(t, GroupUI, GroupOf("PrintTemplate"))
}

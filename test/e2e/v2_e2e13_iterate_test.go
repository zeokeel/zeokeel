package e2e

// 第 17.3 节 e2e 13（对话式迭代）：已上线应用中让 AI "增加字段并修改审批条件" → 只接受字段项（依赖项自动勾选）→
// 测试版同步后字段可用、审批未变 → 逐项撤销该字段 → 草稿与正式版一致（草稿被丢弃）。
// 并发：两个标签页分别接受提议，后者得到 "提议已过期"（dsl.draft.save 的 ifContentHash → conflict）。

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

const it13DSL = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: it13, title: 采购}
spec:
  timezone: Asia/Shanghai
---
` + it13Purchase + `---
` + it13Approval

const it13Purchase = `apiVersion: paas.example.com/v1
kind: Object
metadata: {name: purchase, title: 采购单}
spec:
  titleField: subject
  schema:
    type: object
    required: [subject]
    properties:
      subject: {type: string, title: 采购事项}
      amount: {type: number, title: 金额}
      status:
        type: string
        title: 状态
        oneOf:
          - {const: draft, title: 草稿}
          - {const: approved, title: 已批准}
  stateMachine:
    field: status
    initial: draft
    transitions:
      - name: submit
        title: 提交审批
        from: [draft]
        to: approved
        approval:
          name: purchase_approval
`

const it13Approval = `apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: purchase_approval, title: 采购审批}
spec:
  object: purchase
  steps:
    - name: admin
      title: 管理员审批
      when: "self.amount > 1000.0"
      assignees:
        - role: admin
      mode: single
`

// 提议：purchase 增加 urgent 字段；审批条件改为 "金额 > 500 或加急"（引用新字段 → 依赖 Object 项）。
const it13PurchaseNew = `apiVersion: paas.example.com/v1
kind: Object
metadata: {name: purchase, title: 采购单}
spec:
  titleField: subject
  schema:
    type: object
    required: [subject]
    properties:
      subject: {type: string, title: 采购事项}
      amount: {type: number, title: 金额}
      urgent: {type: boolean, title: 加急}
      status:
        type: string
        title: 状态
        oneOf:
          - {const: draft, title: 草稿}
          - {const: approved, title: 已批准}
  stateMachine:
    field: status
    initial: draft
    transitions:
      - name: submit
        title: 提交审批
        from: [draft]
        to: approved
        approval:
          name: purchase_approval
`

const it13ApprovalNew = `apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: purchase_approval, title: 采购审批}
spec:
  object: purchase
  steps:
    - name: admin
      title: 管理员审批
      when: "self.amount > 500.0 || (has(self.urgent) && self.urgent)"
      assignees:
        - role: admin
      mode: single
`

const e2e13Message = "增加字段并修改审批条件：加一个加急字段，加急的采购单都要审批"

func e2e13Script() fakellm.Script {
	return fakellm.Script{Cases: []fakellm.Case{{
		Name: "e2e13", Match: "增加字段并修改审批条件",
		Turns: []fakellm.Turn{
			{ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: proposeArgs("增加加急字段并调整审批条件",
				upsert("Object", "purchase", it13PurchaseNew), upsert("Approval", "purchase_approval", it13ApprovalNew))}}},
			{Text: "已生成提议：新增加急字段，审批条件改为金额超过 500 或加急。"},
		},
	}}}
}

func TestV2E2E13Iterate(t *testing.T) {
	e := setupV2(t, v2Options{AI: true, Script: e2e13Script()})
	const app = "it13"
	e.createApp(e.admin, app, "采购", it13DSL) // 已上线应用（v1 方式创建并发布）
	e.needCaps(t, e.admin, "WP1", app, app+".testenv.sync", app+".testenv.get", app+".dsl.draft.revert")
	e.needInput(t, e.admin, "WP4", app, app+".dsl.draft.save", "ifContentHash", "remove")

	// 已上线应用补建测试环境（test_env_status = none 时 sync 先创建，第 6.20.9 节）。
	e.callOK(e.admin, app+".testenv.sync", map[string]any{})
	e.waitTestEnv(e.admin, app, "创建并就绪", testEnvReady)
	prod := e.callOK(e.admin, app+".dsl.get", map[string]any{})

	code, evs, errOut := e.chat(e.admin, app, map[string]any{"message": e2e13Message})
	require.Equal(t, http.StatusOK, code, "%v", errOut)
	p := proposalOf(t, evs)
	e.requireNoLLMErrors()
	assert.Equal(t, prod["contentHash"], p["baseContentHash"], "无草稿时基线为发布版本")
	obj := itemByName(t, p, "Object", "purchase")
	appr := itemByName(t, p, "Approval", "purchase_approval")
	assert.Equal(t, "modified", obj["change"])
	assert.Contains(t, asSlice(appr["requires"]), obj["id"], "审批条件引用新字段 → 依赖对象项")
	assert.Empty(t, asSlice(obj["requires"]))

	// 只接受字段项（对象项没有依赖，只保存它）。
	code, saved := e.acceptItems(e.admin, app, p, obj["id"].(string))
	require.Equal(t, 200, code, "%v", saved)
	require.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])

	// 测试版同步后字段可用、审批未变。
	e.waitTestEnv(e.admin, app, "同步字段项", testEnvReady)
	rec := e.callTestOK(e.admin, app+".purchase.create", map[string]any{"subject": "加急采购", "amount": 100, "urgent": true}, "")
	e.callTestOK(e.admin, app+".purchase.submit", map[string]any{"id": rec["id"], "row_version": rv(rec)}, "")
	e.eventually(30*time.Second, "金额 100 未达旧审批条件 → 直接通过", func() bool {
		r := e.callTestOK(e.admin, app+".purchase.get", map[string]any{"id": rec["id"]}, "")
		return r["status"] == "approved"
	})
	draft := e.callOK(e.admin, app+".dsl.draft.get", map[string]any{})
	assert.Contains(t, draft["source"], `self.amount > 1000.0`, "审批未变")

	// 逐项撤销该字段 → 草稿与正式版一致，草稿被丢弃（draft.get 返回 not_found）。
	rev := e.callOK(e.admin, app+".dsl.draft.revert", map[string]any{"resources": []string{"Object/purchase"}})
	assert.Equal(t, prod["contentHash"], rev["contentHash"], "%v", rev)
	code, _ = e.call(e.admin, app+".dsl.draft.get", map[string]any{})
	assert.Equal(t, http.StatusNotFound, code, "草稿已丢弃")

	t.Run("两个标签页并发接受", func(t *testing.T) {
		// 同一提议（基线 = 发布版本，撤销后仍有效）：标签页 A 接受对象项成功；标签页 B 随后接受审批项（连带依赖）→ conflict。
		code, a := e.acceptItems(e.admin, app, p, obj["id"].(string))
		require.Equal(t, 200, code, "%v", a)
		code, b := e.acceptItems(e.admin, app, p, appr["id"].(string))
		assert.Equal(t, http.StatusConflict, code, "%v", b)
		assert.Equal(t, "conflict", b["code"])
	})
}

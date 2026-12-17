package e2e

// 第 17.3 节 e2e 12（分步构建）：未配置模型时用分步构建建一个 2 对象、1 角色、1 审批的应用并发布，表单与列表按设计显示。
//
// 分步构建的每个子步骤由设计器保存草稿（draft.save，第 14.7 节）；本用例按子步骤顺序逐次按资源保存草稿，
// 每次保存后测试版自动同步。表单与列表的显示以 ui.manifest 断言；页面渲染在 Playwright 中断言（WP7）。

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const e2e12Objects = `
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: supplier, title: 供应商}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 供应商名称}
      phone: {type: string, title: 电话, x-zeokeel-type: phone}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: purchase, title: 采购单}
spec:
  titleField: subject
  schema:
    type: object
    required: [subject]
    properties:
      subject: {type: string, title: 采购事项}
      supplier: {type: string, format: uuid, title: 供应商, x-zeokeel-ref: {object: supplier}}
      amount: {type: string, title: 金额, x-zeokeel-type: money}
      status:
        type: string
        title: 状态
        oneOf:
          - {const: draft, title: 草稿}
          - {const: approved, title: 已批准}
`

// e2e12Role：子步骤 3 角色权限（权限矩阵只有查看 / 新建 / 编辑 / 删除）。
const e2e12Role = `
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: buyer, title: 采购员}
spec:
  permissions:
    - objects: [supplier, purchase]
      actions: [read, create, update]
`

// e2e12Flow：子步骤 4 流程——状态机向导为采购单加 "提交审批" 流转并新建审批，角色获得该流转的权限。
const e2e12Flow = `
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: purchase, title: 采购单}
spec:
  titleField: subject
  schema:
    type: object
    required: [subject]
    properties:
      subject: {type: string, title: 采购事项}
      supplier: {type: string, format: uuid, title: 供应商, x-zeokeel-ref: {object: supplier}}
      amount: {type: string, title: 金额, x-zeokeel-type: money}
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
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: buyer, title: 采购员}
spec:
  permissions:
    - objects: [supplier, purchase]
      actions: [read, create, update, submit]
`

const e2e12Approval = `
---
apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: purchase_approval, title: 采购审批}
spec:
  object: purchase
  steps:
    - name: admin
      title: 管理员审批
      assignees:
        - role: admin
      mode: single
`

const e2e12Pages = `
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: purchase_table, title: 采购单列表}
spec:
  object: purchase
  type: table
  table:
    columns: [subject, supplier, amount, status]
---
apiVersion: paas.example.com/v1
kind: Form
metadata: {name: purchase_default, title: 采购单}
spec:
  object: purchase
  purpose: [create, edit]
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: '#/properties/subject'}
      - {type: Control, scope: '#/properties/supplier'}
      - {type: Control, scope: '#/properties/amount'}
`

func TestV2E2E12Steps(t *testing.T) {
	e := setupV2(t, v2Options{})
	e.needInput(t, e.admin, "WP5", "", "platform.app.create", "stage")
	_, builder := e.makeBuilder("builder12")
	const app = "buy12"
	e.createDraftApp(builder, app, "采购管理", "", "")
	e.needCaps(t, builder, "WP1", app, app+".testenv.get")

	// 正式版只有空白 Application；分步构建的设计器按资源保存草稿（draft.save {resources}，第 5.17 节），
	// 子步骤顺序同第 14.7 节：1 对象与 2 字段 → 3 角色权限 → 4 流程（状态机 + 审批）→ 5 页面。
	// 每个子步骤保存后草稿都必须有效（不允许引用后续子步骤才创建的资源）。
	steps := []struct{ name, resources string }{
		{"对象与字段", e2e12Objects},
		{"角色权限", e2e12Role},
		{"流程", e2e12Flow + e2e12Approval},
		{"页面", e2e12Pages},
	}
	for _, step := range steps {
		saved := e.callOK(builder, app+".dsl.draft.save", map[string]any{"resources": []string{strings.TrimLeft(step.resources, "-\n")}})
		require.Equal(t, true, saved["valid"], "子步骤 %s：%v", step.name, saved["diagnostics"])
		e.waitTestEnv(builder, app, "同步子步骤草稿："+step.name, testEnvReady)
	}

	// 测试版中表单与列表按设计显示（ui.manifest 的 forms / views）。同步完成后各实例按 NOTIFY 异步加载新快照，
	// 因此轮询到 manifest 含新视图为止。
	var tm map[string]any
	defer func() {
		if t.Failed() && tm != nil {
			t.Logf("测试版 manifest：objects=%v views=%v forms=%v navigation=%v", keysOf(tm["objects"]), keysOf(tm["views"]), keysOf(tm["forms"]), tm["navigation"])
		}
	}()
	e.eventually(30*time.Second, "测试版 manifest 含页面子步骤的视图与表单", func() bool {
		tm = e.callTestOK(builder, app+".ui.manifest", map[string]any{}, "")
		return manifestHas(tm, "purchase_table", "purchase_default")
	})

	e.publishDraft(builder, app)
	e.eventually(30*time.Second, "正式版 manifest 含视图与表单", func() bool {
		return manifestHas(e.callOK(builder, app+".ui.manifest", map[string]any{}), "purchase_table", "purchase_default")
	})

	// 正式版中走通：新建供应商与采购单 → 提交审批 → 另一位应用管理员同意 → 已批准。
	// 发起人不能审批自己的单据（第 11.5.2 节：解析结果去掉发起人），审批步骤 "role: admin" 由另一位管理员处理。
	approverID, approver := e.makeEndUser("approver12")
	e.bindRole(builder, app, "admin", approverID)
	sup := e.callOK(builder, app+".supplier.create", map[string]any{"name": "甲供应商"})
	po := e.callOK(builder, app+".purchase.create", map[string]any{"subject": "办公电脑", "supplier": sup["id"], "amount": "8000.00"})
	e.callOK(builder, app+".purchase.submit", map[string]any{"id": po["id"], "row_version": rv(po)})
	var tasks []map[string]any
	e.eventually(60*time.Second, "审批任务生成", func() bool {
		tasks = e.pendingTasks(approver, app)
		return len(tasks) > 0
	})
	e.callOK(approver, app+".approval.decide", map[string]any{"taskId": tasks[0]["taskId"], "decision": "approve", "comment": "同意"})
	e.eventually(60*time.Second, "采购单已批准", func() bool {
		return e.fetch(builder, app, "purchase", po)["status"] == "approved"
	})
}

// manifestHas 报告 ui.manifest 中是否存在给定名字的视图与表单（第 12.3.1 节：views / forms 以 api_name 为键）。
func manifestHas(m map[string]any, view, form string) bool {
	views, _ := m["views"].(map[string]any)
	forms, _ := m["forms"].(map[string]any)
	_, v := views[view]
	_, f := forms[form]
	return v && f
}

// keysOf 返回 map 的键或数组长度（失败时打印 manifest 摘要用）。
func keysOf(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make([]string, 0, len(x))
		for k := range x {
			out = append(out, k)
		}
		return out
	case []any:
		return len(x)
	}
	return v
}

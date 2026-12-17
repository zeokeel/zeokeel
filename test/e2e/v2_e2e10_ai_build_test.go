package e2e

// 第 17.3 节 e2e 10（描述建应用，AI）：构建者在工作台输入需求 → 向导创建应用（stage: draft）→ 假模型先追问一次、
// 再给出提议（首次提议含一个校验错误，验证自动修复循环把它修好）→ 全部接受 → 预览 → 测试版就绪 → 生成示例数据 →
// 在 /t/<key>/ 新建一条记录 → 发布到正式版 → 终端用户打开 /a/<key>/ 看不到任何测试数据，可以新建记录。
//
// 本文件走能力层（向导与构建工作室调用的同一组能力，第 14.6 节）；"预览四个标签可见" 在 Playwright 中断言（WP7）。

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

const e2e10Requirement = "我需要一个请假管理系统：员工提交请假申请，填写事由与天数"

const leaveObjectBad = `apiVersion: paas.example.com/v1
kind: Object
metadata: {name: leave_request, title: 请假申请}
spec:
  titleField: reason
  schema:
    type: object
    required: [reason]
    properties:
      reason: {type: string, title: 事由}
      days: {type: integer, title: 天数, x-zeokeel-type: no_such_type}
`

const leaveObjectGood = `apiVersion: paas.example.com/v1
kind: Object
metadata: {name: leave_request, title: 请假申请}
spec:
  titleField: reason
  schema:
    type: object
    required: [reason]
    properties:
      reason: {type: string, title: 事由}
      days: {type: integer, title: 天数, minimum: 1}
      start_date: {type: string, format: date, title: 开始日期}
`

const leaveRole = `apiVersion: paas.example.com/v1
kind: Role
metadata: {name: employee, title: 员工}
spec:
  permissions:
    - objects: [leave_request]
      actions: [read, create, update]
      rows:
        - scope: owner
`

// 完整应用（第 14.4 节）还需要表单、列表视图与覆盖全部对象的导航；新建应用缺这些时平台会自动续写（第 14.3.2 节）。
const leaveForm = `apiVersion: paas.example.com/v1
kind: Form
metadata: {name: leave_request_form, title: 请假申请}
spec:
  object: leave_request
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: '#/properties/reason'}
      - {type: Control, scope: '#/properties/days'}
      - {type: Control, scope: '#/properties/start_date'}
`

const leaveTable = `apiVersion: paas.example.com/v1
kind: View
metadata: {name: leave_request_table, title: 请假申请}
spec:
  object: leave_request
  type: table
  table:
    columns: [reason, days, start_date]
`

const leaveNav = `apiVersion: paas.example.com/v1
kind: Navigation
metadata: {name: main, title: 主菜单}
spec:
  items:
    - {view: leave_request_table}
`

func proposeArgs(summary string, changes ...map[string]any) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"summary": summary, "changes": changes})
	return b
}

func upsert(kind, name, yaml string) map[string]any {
	return map[string]any{"op": "upsert", "kind": kind, "name": name, "yaml": yaml}
}

// e2e10Script：第 1 轮追问；第 2 轮给出含错误的提议；修复轮收到校验错误后给出正确的资源并补齐表单、视图与导航（final）；
// 最后以文本结束（提议已是完整应用，不触发自动续写）。
func e2e10Script() fakellm.Script {
	return fakellm.Script{Cases: []fakellm.Case{{
		Name:  "e2e10",
		Match: "请假管理系统",
		Turns: []fakellm.Turn{
			{Text: "开始之前确认一个问题。", ToolCalls: []fakellm.ToolCall{{Name: "ask_user", Arguments: json.RawMessage(
				`{"questions":[{"id":"approval","text":"请假是否需要审批？","options":["需要","不需要"]}]}`)}}},
			{Text: "根据你的回答生成应用。", ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: proposeArgs(
				"新增请假申请对象与员工角色",
				upsert("Object", "leave_request", leaveObjectBad), upsert("Role", "employee", leaveRole))}}},
			{ExpectLast: "error", Text: "修正字段类型并补齐界面。", ToolCalls: []fakellm.ToolCall{{Name: "propose_changes", Arguments: finalProposeArgs(
				"修正天数字段的类型，补齐表单、列表视图与导航", upsert("Object", "leave_request", leaveObjectGood),
				upsert("Form", "leave_request_form", leaveForm), upsert("View", "leave_request_table", leaveTable),
				upsert("Navigation", "main", leaveNav))}}},
			{Text: "提议已生成，请在右侧逐项确认。"},
		},
	}}}
}

func TestV2E2E10AIBuild(t *testing.T) {
	e := setupV2(t, v2Options{AI: true, Script: e2e10Script()})
	e.needInput(t, e.admin, "WP5", "", "platform.app.create", "stage", "description")
	_, builder := e.makeBuilder("builder10")
	_, user := e.makeEndUser("user10")
	const app = "leave"

	// ① 向导创建应用（stage: draft）。
	e.createDraftApp(builder, app, "请假管理", "", e2e10Requirement)
	e.needInput(t, builder, "WP4", app, app+".assistant.chat", "answers")

	// ② 首轮：假模型追问一次（question 事件，与 proposal 互斥）。
	code, evs, errOut := e.chat(builder, app, map[string]any{"message": e2e10Requirement})
	require.Equal(t, http.StatusOK, code, "%v", errOut)
	q := lastEvent(evs, "question")
	require.NotNil(t, q, "首轮应以追问结束：%v", evs)
	assert.Nil(t, lastEvent(evs, "proposal"))
	conv, _ := lastEvent(evs, "conversation")["conversationId"].(string)
	require.NotEmpty(t, conv)

	// 回答追问 → 提议；首次提议有一个校验错误，自动修复循环修好它。
	code, evs, errOut = e.chat(builder, app, map[string]any{"conversationId": conv, "message": "",
		"answers": []any{map[string]any{"questionId": "approval", "choices": []string{"不需要"}}}})
	require.Equal(t, http.StatusOK, code, "%v", errOut)
	assert.Equal(t, 1, countEvents(evs, "fix_round"), "恰好一轮自动修复")
	assert.Equal(t, 0, countEvents(evs, "continue_round"), "提议已是完整应用，不需要自动续写")
	p := proposalOf(t, evs)
	e.requireNoLLMErrors()
	assert.Equal(t, 1.0, p["fixRounds"])
	val, _ := p["validation"].(map[string]any)
	assert.Empty(t, val["errors"], "修复后没有 error：%v", val)
	assert.NotEmpty(t, p["baseContentHash"])
	assert.Equal(t, app+".dsl.publish", p["publishCapability"])
	obj := itemByName(t, p, "Object", "leave_request")
	assert.Equal(t, "added", obj["change"])
	assert.Equal(t, "model", obj["group"])
	role := itemByName(t, p, "Role", "employee")
	assert.Contains(t, asSlice(role["requires"]), obj["id"], "角色引用新对象 → 依赖该对象")

	// 全部接受。
	code, saved := e.acceptItems(builder, app, p)
	require.Equal(t, 200, code, "%v", saved)
	require.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])

	// ③ 预览：前端由 draft.get 的 content 生成（manifestFromDsl）；此处只确认草稿内容完整。
	draft := e.callOK(builder, app+".dsl.draft.get", map[string]any{})
	assert.Contains(t, draft["source"], "leave_request")

	// ④ 测试版就绪 → 生成示例数据 → 在测试版新建一条记录。
	e.needCaps(t, builder, "WP1", app, app+".testenv.get", app+".testenv.seed")
	e.waitTestEnv(builder, app, "就绪并同步草稿", testEnvReady)
	job := e.runAppJob(builder, app+".testenv.seed", map[string]any{"perObject": 20})
	res, _ := job["result"].(map[string]any)
	assert.Equal(t, 20.0, res["created"].(map[string]any)["leave_request"], "%v", res)
	e.callTestOK(builder, app+".leave_request.create", map[string]any{"reason": "测试版中新建", "days": 2}, "")
	st := e.callOK(builder, app+".testenv.get", map[string]any{})
	assert.GreaterOrEqual(t, st["records"].(map[string]any)["leave_request"], 21.0, "%v", st)

	// ⑤ 发布到正式版；launched_at 被设置。
	e.publishDraft(builder, app)
	info := e.callOK(builder, "platform.app.get", map[string]any{"key": app})
	assert.NotEmpty(t, info["launchedAt"], "%v", info)

	// 终端用户：正式版看不到任何测试数据，可以新建记录。
	e.bindRole(builder, app, "employee", e.mustUserID(user))
	e.eventually(30*time.Second, "终端用户获得角色", func() bool {
		code, _ := e.call(user, app+".leave_request.query", map[string]any{})
		return code == 200
	})
	assert.Empty(t, items(t, e.callOK(user, app+".leave_request.query", map[string]any{})), "正式版没有测试数据")
	assert.Empty(t, items(t, e.callOK(builder, app+".leave_request.query", map[string]any{})), "应用管理员在正式版也看不到测试数据")
	e.callOK(user, app+".leave_request.create", map[string]any{"reason": "正式版请假", "days": 1})
	assert.Len(t, items(t, e.callOK(user, app+".leave_request.query", map[string]any{})), 1)
	resp := e.page(user, "/a/"+app+"/", desktopUA)
	assert.Contains(t, []int{http.StatusOK, http.StatusServiceUnavailable}, resp.StatusCode, "站点由 SPA 回退应答")
}

// mustUserID 返回会话用户的 ID。
func (e *env) mustUserID(sid string) string {
	e.t.Helper()
	me := e.callOK(sid, "platform.user.me", map[string]any{})
	id, _ := me["id"].(string)
	require.NotEmpty(e.t, id, "%v", me)
	return id
}

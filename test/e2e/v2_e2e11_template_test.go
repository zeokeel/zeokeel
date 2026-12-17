package e2e

// 第 17.3 节 e2e 11（模板建应用，无 AI）：未配置模型时工作台以模板为主入口 → 选 "费用报销" → 测试版生成示例数据
// （来自 samples/）→ 以 "employee" 角色视角提交报销 → 审批人不是测试成员时由发起人代审批 → 发布 → 正式版中走一遍
// 报销审批。另：12 个模板各有一条 "从模板新建 → 测试版种子数据 → 主流程走通" 的冒烟用例。

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestV2E2E11Template(t *testing.T) {
	e := setupV2(t, v2Options{}) // 不开启助手：模板库 + 分步构建是完整的产品路径（第 14.1 节）
	e.needCaps(t, e.admin, "WP5", "", "platform.template.list", "platform.template.get")
	e.needInput(t, e.admin, "WP5", "", "platform.app.create", "stage")

	// 发起人有直属上级 mgr11；mgr11 不是测试环境成员（第 6.20.4 节：审批改派给发起人）。
	// 报销审批第一步是发起人的部门负责人（claim_approval: departmentLeaderOf），mgr11 是 "报销测试部" 负责人。
	mgrID := e.createUser(e.admin, "mgr11", "经理", endUserPass, "")
	builderID := e.createUser(e.admin, "builder11", "构建者", builderPass, mgrID)
	dept := e.confirm(e.admin, "platform.department.create", map[string]any{"name": "报销测试部", "leaderId": mgrID})
	inDept := []any{map[string]any{"id": dept["id"], "title": "员工"}}
	e.confirm(e.admin, "platform.user.update", map[string]any{"id": builderID, "departments": inDept})
	e.confirm(e.admin, "platform.role.bind", map[string]any{"role": "app_creator", "subjectType": "user", "subjectId": builderID})
	builder := e.login("builder11", builderPass)

	// 未配置模型：工作台以模板为主入口；助手能力不存在。
	tpl := e.callOK(builder, "platform.template.get", map[string]any{"name": "expense"})
	assert.Equal(t, "expense", tpl["name"])
	assert.NotEmpty(t, tpl["scope"], "%v", tpl)

	const app = "exp11"
	e.createDraftApp(builder, app, "费用报销", "expense", "")
	_, out := e.call(builder, app+".assistant.status", map[string]any{})
	assert.NotEqual(t, true, out["configured"], "未配置模型")

	e.needCaps(t, builder, "WP1", app, app+".testenv.get", app+".testenv.seed")
	e.waitTestEnv(builder, app, "就绪", testEnvReady)

	t.Run("示例数据来自 samples", func(t *testing.T) {
		e := e.forT(t)
		job := e.runAppJob(builder, app+".testenv.seed", map[string]any{})
		res, _ := job["result"].(map[string]any)
		require.NotNil(t, res, "%v", job)
		for obj, n := range res["skipped"].(map[string]any) {
			assert.Zero(t, n, "对象 %s 有跳过的记录：%v", obj, res["errors"])
		}
		st := e.callOK(builder, app+".testenv.get", map[string]any{})
		for obj, n := range st["records"].(map[string]any) {
			assert.Positive(t, n, "对象 %s 没有示例数据", obj)
		}
	})

	t.Run("角色视角", func(t *testing.T) {
		e := e.forT(t)
		e.needCaps(t, builder, "WP2", app, app+".ui.manifest")
		// 测试环境 + 应用管理员：按 employee 角色裁剪（第 6.20.3 节）。
		code, m := e.callTest(builder, app+".ui.manifest", map[string]any{}, "employee")
		if code == http.StatusBadRequest {
			t.Skip("等待 WP2：ZeoKeel-Act-As 请求头")
		}
		require.Equal(t, 200, code, "%v", m)
		// 正式版带 ZeoKeel-Act-As → forbidden。
		code, m = e.callH(builder, app+".ui.manifest", map[string]any{}, map[string]string{headerActAs: "employee"})
		assert.Equal(t, http.StatusForbidden, code, "%v", m)
	})

	t.Run("提交与代审批（测试版）", func(t *testing.T) {
		e := e.forT(t)
		// 以 employee 视角新建报销单与明细并提交；提交后模板流程自动进入审批（start_approval）。
		// 差旅费：单笔限额 3000；示例预算（本部门、本年度）批准时占用
		cats := items(t, e.callTestOK(builder, app+".expense_category.query", map[string]any{"limit": 1,
			"filter": map[string]any{"field": "code", "op": "eq", "value": "TRAVEL"}}, "employee"))
		require.NotEmpty(t, cats, "示例数据中的费用类别")
		claim := e.callTestOK(builder, app+".expense_claim.create", map[string]any{"title": "测试版出差报销",
			"payee_name": "构建者", "payee_account": "6222000011112222"}, "employee")
		e.callTestOK(builder, app+".expense_line.create", map[string]any{"claim": claim["id"], "category": cats[0]["id"],
			"summary": "高铁票", "occurred_on": time.Now().Format("2006-01-02"), "amount": "800.00"}, "employee")
		cur := e.callTestOK(builder, app+".expense_claim.get", map[string]any{"id": claim["id"]}, "employee")
		e.callTestOK(builder, app+".expense_claim.submit", map[string]any{"id": claim["id"], "row_version": rv(cur)}, "employee")

		// 部门负责人 mgr11 不是测试成员 → 任务改派给发起人 builder，substitutedFor = mgr11。
		var task map[string]any
		defer func() {
			if task == nil {
				_, c := e.callTest(builder, app+".expense_claim.get", map[string]any{"id": claim["id"]}, "")
				_, ins := e.callTest(builder, app+".approval.list_instances", map[string]any{}, "")
				_, fl := e.callTest(builder, app+".flow.list", map[string]any{}, "")
				t.Logf("报销单：%v\n审批实例：%v\n流程：%v", c, ins, fl)
			}
		}()
		e.eventually(60*time.Second, "代审批任务", func() bool {
			ts := items(t, e.callTestOK(builder, app+".approval.list_tasks", map[string]any{}, ""))
			if len(ts) > 0 {
				task = ts[0]
			}
			return task != nil
		})
		assert.Equal(t, mgrID, task["substitutedFor"], "%v", task)
		assert.Equal(t, builderID, task["assigneeId"], "%v", task)
		e.callTestOK(builder, app+".approval.decide", map[string]any{"taskId": task["taskId"], "decision": "approve", "comment": "代审批"}, "")
		e.eventually(60*time.Second, "报销单已批准（应付 ≤ 5000 不经 CFO）", func() bool {
			return e.callTestOK(builder, app+".expense_claim.get", map[string]any{"id": claim["id"]}, "")["status"] == "approved"
		})
		// 被替代的人不收到通知（第 6.20.4 节）。
		mgr := e.login("mgr11", endUserPass)
		assert.Empty(t, items(t, e.callOK(mgr, "platform.notification.list", map[string]any{})), "mgr11 不应收到测试版通知")
	})

	e.publishDraft(builder, app)
	info := e.callOK(builder, "platform.app.get", map[string]any{"key": app})
	assert.NotEmpty(t, info["launchedAt"])

	t.Run("正式版走一遍报销审批", func(t *testing.T) {
		e := e.forT(t)
		// 正式版：员工 emp11（部门负责人 mgr11）提交 → mgr11 审批 → 已批准 → 应用管理员（财务）付款。
		empID := e.createUser(e.admin, "emp11", "员工", endUserPass, mgrID)
		e.confirm(e.admin, "platform.user.update", map[string]any{"id": empID, "departments": inDept})
		e.bindRole(builder, app, "employee", empID)
		e.bindRole(builder, app, "dept_manager", mgrID)
		emp, mgr := e.login("emp11", endUserPass), e.login("mgr11", endUserPass)
		e.eventually(30*time.Second, "员工获得角色", func() bool {
			code, _ := e.call(emp, app+".expense_claim.query", map[string]any{})
			return code == 200
		})
		assert.Empty(t, items(t, e.callOK(emp, app+".expense_claim.query", map[string]any{})), "正式版没有测试数据")
		cat := e.callOK(builder, app+".expense_category.create", map[string]any{"code": "TRAVEL", "name": "差旅费"})
		// 报销批准时按部门、年度、类别占用预算（未配置预算不能批准）
		e.callOK(builder, app+".budget.create", map[string]any{"department": dept["id"], "year": time.Now().Year(),
			"category": cat["id"], "amount": "10000.00"})
		claim := e.callOK(emp, app+".expense_claim.create", map[string]any{"title": "上海出差报销",
			"payee_name": "员工", "payee_account": "6222000011113333"})
		e.callOK(emp, app+".expense_line.create", map[string]any{"claim": claim["id"], "category": cat["id"],
			"summary": "机票", "occurred_on": time.Now().Format("2006-01-02"), "amount": "1200.00"})
		cur := e.fetch(emp, app, "expense_claim", claim)
		e.callOK(emp, app+".expense_claim.submit", map[string]any{"id": claim["id"], "row_version": rv(cur)})
		var tasks []map[string]any
		e.eventually(60*time.Second, "经理收到审批任务", func() bool {
			tasks = e.pendingTasks(mgr, app)
			return len(tasks) > 0
		})
		assert.Nil(t, tasks[0]["substitutedFor"], "正式版不改派")
		e.callOK(mgr, app+".approval.decide", map[string]any{"taskId": tasks[0]["taskId"], "decision": "approve", "comment": "同意"})
		e.eventually(60*time.Second, "报销单已批准", func() bool {
			return e.fetch(builder, app, "expense_claim", claim)["status"] == "approved"
		})
		cur = e.fetch(builder, app, "expense_claim", claim)
		e.callOK(builder, app+".expense_claim.update", map[string]any{"id": claim["id"], "row_version": rv(cur), "paid_on": time.Now().Format("2006-01-02")})
		cur = e.fetch(builder, app, "expense_claim", claim)
		e.callOK(builder, app+".expense_claim.pay", map[string]any{"id": claim["id"], "row_version": rv(cur)})
		assert.Equal(t, "paid", e.fetch(builder, app, "expense_claim", claim)["status"])
	})
}

// 12 个模板的冒烟：从模板新建（stage: draft）→ 测试版种子数据 → 主流程走通（第 17.3 节 e2e 11 第二段）。
func TestV2E2E11AllTemplates(t *testing.T) {
	e := setupV2(t, v2Options{})
	e.needCaps(t, e.admin, "WP5", "", "platform.template.list")
	e.needInput(t, e.admin, "WP5", "", "platform.app.create", "stage")
	tpls := items(t, e.callOK(e.admin, "platform.template.list", map[string]any{}))
	if len(tpls) < 12 {
		t.Skipf("等待 WP9：模板目录只有 %d 个模板（应为 12 个）", len(tpls))
	}
	org := e.setupFlowOrg(t)
	for i, tp := range tpls {
		name := tp["name"].(string)
		t.Run(name, func(t *testing.T) {
			e := e.forT(t)
			key := fmt.Sprintf("tp%02d", i)
			e.createDraftApp(e.admin, key, tp["title"].(string), name, "")
			e.needCaps(t, e.admin, "WP1", key, key+".testenv.seed")
			e.waitTestEnv(e.admin, key, "就绪", testEnvReady)
			job := e.runAppJob(e.admin, key+".testenv.seed", map[string]any{})
			res, _ := job["result"].(map[string]any)
			for obj, n := range res["skipped"].(map[string]any) {
				assert.Zero(t, n, "%s.%s 跳过：%v", name, obj, res["errors"])
			}
			flow, ok := templateMainFlows[name]
			require.True(t, ok, "模板 %s 没有登记主流程用例（v2_e2e11_flows_test.go）", name)
			runTemplateFlow(t, e, org, key, flow)
		})
	}
}

package e2e

// 第 17.3 节 e2e 11 第二段：12 个模板各一条 "从模板新建 → 测试版种子数据 → 主流程走通" 的冒烟用例。
//
// 每个模板的主流程按其 template.yaml 描述的核心场景（第 14.8.2 节）在测试版中走一遍：建记录 → 状态流转 / 审批 →
// 结果断言（含模板自带自动化流程的结果，例如采购申请批准后自动生成订单）。审批人：测试管理员（平台管理员，
// 正式版应用管理员隐式为测试版应用管理员）的直属上级与部门负责人是 boss，boss 在测试环境中绑定到模板的全部角色，
// 因此按上级、部门负责人与角色解析的审批人都是 boss（发起人不能审批自己，第 11.5.2 节）。

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// flowStep 是主流程中的一步（构造函数见 mk / upd / tr / find / want）。
type flowStep struct {
	kind   string // create | update | transition | find | want
	alias  string
	object string
	fields map[string]any
	// transition：流转名；find：引用字段名；want：字段名
	name  string
	field string // transition / want：状态字段
	value string // transition / want：期望值；find：被引用记录的别名
}

// mk 新建记录并以 alias 记下。fields 中的占位符见 flowRun.resolve。
func mk(alias, object string, fields map[string]any) flowStep {
	return flowStep{kind: "create", alias: alias, object: object, fields: fields}
}

// upd 修改记录（流转的 requiredFields 等）。
func upd(alias string, fields map[string]any) flowStep {
	return flowStep{kind: "update", alias: alias, fields: fields}
}

// tr 执行流转，并处理随之产生的审批（boss 同意）与自动化，直到 field = value。
func tr(alias, transition, field, value string) flowStep {
	return flowStep{kind: "transition", alias: alias, name: transition, field: field, value: value}
}

// find 等待自动化流程生成的记录：object 中 refField 指向 ref 的记录出现，以 alias 记下。
func find(alias, object, refField, ref string) flowStep {
	return flowStep{kind: "find", alias: alias, object: object, name: refField, value: ref}
}

// conv 执行单据转换（ADR-066）：<app>.<from 的对象>.<name>，生成的目标记录以 alias 记下。
func conv(alias, from, name, object string) flowStep {
	return flowStep{kind: "convert", alias: alias, object: object, name: name, value: from}
}

// want 等待记录的字段变为 value（自动化流程的结果）。
func want(alias, field, value string) flowStep {
	return flowStep{kind: "want", alias: alias, field: field, value: value}
}

// templateMainFlows 是各模板在测试版中的主流程（以 ZeoKeel-Env: test 调用）。
var templateMainFlows = map[string][]flowStep{
	// 员工提交 → 部门经理审批（应付 ≤ 5000 不经 CFO）→ 财务付款。
	"expense": {
		mk("claim", "expense_claim", map[string]any{"title": "北京出差报销", "payee_name": "测试员工", "payee_account": "6222000011112222"}),
		// 金额低于示例类别的单笔限额；批准时占用示例预算（本部门、本年度）
		mk("line", "expense_line", map[string]any{"claim": "@claim", "category": "@sample:expense_category", "summary": "市内交通",
			"occurred_on": "%today", "amount": "100.00"}),
		tr("claim", "submit", "status", "approved"),
		upd("claim", map[string]any{"paid_on": "%today"}),
		tr("claim", "pay", "status", "paid"),
	},
	// 申请 → 部门经理审批 → 生成采购订单（带出明细）→ 采购员下单 → 登记到货（全部到货）→ 订单自动完成。
	"purchase": {
		mk("req", "purchase_request", map[string]any{"title": "采购笔记本电脑", "category": "it", "required_date": "%today+14"}),
		mk("line", "request_line", map[string]any{"request": "@req", "item_name": "笔记本电脑", "quantity": 2, "unit_price": "6000.00"}),
		tr("req", "submit", "status", "approved"),
		conv("po", "req", "to_order", "purchase_order"),
		upd("po", map[string]any{"supplier": "@sample:supplier", "order_date": "%today", "expected_date": "%today+7"}),
		tr("po", "issue", "status", "issued"),
		conv("gr", "po", "to_receipt", "goods_receipt"),
		want("po", "status", "completed"),
	},
	// 资产入账 → 领用申请 → 部门负责人与资产管理员审批 → 发放（自动化把资产置为在用）。
	"asset": {
		mk("a", "asset", map[string]any{"name": "E2E 主流程资产", "category": "@sample:asset_category", "purchase_date": "%today",
			"original_value": "8000.00", "useful_life_months": 36}),
		mk("asg", "asset_assignment", map[string]any{"asset": "@a", "reason": "新员工入职领用", "expected_return": "%today+30"}),
		tr("asg", "submit", "status", "approved"),
		tr("asg", "issue", "status", "issued"),
		want("a", "status", "in_use"),
	},
	// 报修 → 按类别自动分派 → 处理 → 解决 → 请求人确认关闭。
	"itsm": {
		mk("cat", "service_category", map[string]any{"name": "E2E 主流程报修类别", "group": "hardware", "sla_hours": 8, "default_assignee": "%boss"}),
		mk("tk", "ticket", map[string]any{"title": "笔记本无法开机", "category": "@cat", "priority": "p3"}),
		want("tk", "status", "assigned"),
		tr("tk", "start", "status", "in_progress"),
		upd("tk", map[string]any{"resolution": "更换电源适配器后恢复"}),
		tr("tk", "resolve", "status", "to_confirm"),
		tr("tk", "confirm", "status", "closed"),
	},
	// 立项（预算 ≥ 20 万经管理层）→ 任务开始 → 提交验收 → 通过。
	"project": {
		mk("p", "project", map[string]any{"name": "官网改版", "manager": "%me", "start_date": "%today", "end_date": "%today+60",
			"budget": "300000.00", "goal": "上线新版官网"}),
		tr("p", "submit", "status", "active"),
		mk("tk", "task", map[string]any{"title": "首页设计", "project": "@p", "assignee": "%me"}),
		tr("tk", "begin", "status", "in_progress"),
		tr("tk", "submit", "status", "review"),
		tr("tk", "accept", "status", "done"),
	},
	// 招聘需求审批 → 候选人筛选、面试 → Offer 审批与接受 → 录用（自动生成入职任务）。
	"recruit": {
		mk("rq", "job_requisition", map[string]any{"position": "Go 工程师", "headcount": 1, "reason": "new",
			"salary_min": "20000.00", "salary_max": "35000.00"}),
		tr("rq", "submit", "status", "open"),
		mk("c", "candidate", map[string]any{"name": "李雷", "requisition": "@rq", "source": "job_board"}),
		tr("c", "screen", "stage", "screening"),
		tr("c", "invite", "stage", "interview"),
		mk("iv", "interview", map[string]any{"candidate": "@c", "round": "first", "interviewer": "%boss", "scheduled_at": "%now"}),
		tr("c", "make_offer", "stage", "offer"),
		mk("of", "offer", map[string]any{"candidate": "@c", "position": "Go 工程师", "monthly_salary": "25000.00", "onboard_date": "%today+30"}),
		tr("of", "submit", "status", "approved"),
		tr("of", "accept", "status", "accepted"),
		upd("c", map[string]any{"onboard_date": "%today+30"}),
		tr("c", "hire", "stage", "hired"),
		find("ob", "onboarding_task", "candidate", "c"),
	},
	// 合同起草 → 法务、财务审批 → 上传签署版生效。
	"contract": {
		mk("cp", "counterparty", map[string]any{"name": "E2E 主流程相对方有限公司", "type": "customer"}),
		mk("ct", "contract", map[string]any{"name": "年度服务合同", "type": "service", "counterparty": "@cp", "amount": "100000.00",
			"start_date": "%today", "end_date": "%today+365", "draft_files": []any{"%file:contract.draft_files"}}),
		tr("ct", "submit", "status", "approved"),
		upd("ct", map[string]any{"sign_date": "%today", "signed_file": "%file:contract.signed_file"}),
		tr("ct", "sign", "status", "active"),
	},
	// 入库确认（同一事务计入库存余额）→ 出库申请 → 部门负责人审批 → 出库确认（扣减库存余额）。
	"inventory": {
		mk("wh", "warehouse", map[string]any{"code": "E2E-WH-1", "name": "E2E 主流程仓库"}),
		mk("it", "item", map[string]any{"name": "E2E 主流程物品", "category": "office", "unit": "box", "purchase_price": "25.00"}),
		mk("si", "stock_in", map[string]any{"warehouse": "@wh", "reason": "purchase", "in_date": "%today"}),
		mk("sil", "stock_in_line", map[string]any{"stock_in": "@si", "item": "@it", "quantity": 100, "unit_price": "25.00"}),
		tr("si", "confirm", "status", "confirmed"),
		find("bal", "stock_balance", "item", "it"),
		want("bal", "qty", "100"),
		mk("so", "stock_out", map[string]any{"warehouse": "@wh", "purpose": "requisition", "reason": "部门领用", "out_date": "%today"}),
		mk("sol", "stock_out_line", map[string]any{"stock_out": "@so", "item": "@it", "quantity": 5}),
		tr("so", "submit", "status", "approved"),
		tr("so", "confirm", "status", "confirmed"),
		want("bal", "qty", "95"),
	},
	// 预约 → 被访人确认 → 前台签到（自动标记到访）→ 签离（自动标记离开）。
	"visitor": {
		mk("v", "visitor", map[string]any{"name": "E2E 访客", "phone": "13912345678"}),
		mk("vs", "visit", map[string]any{"visitor": "@v", "host": "%boss", "expected_at": "%now+2h", "purpose": "business"}),
		tr("vs", "confirm", "status", "confirmed"),
		mk("ci", "check_in", map[string]any{"visit": "@vs", "badge_no": "V-001"}),
		want("vs", "status", "arrived"),
		upd("ci", map[string]any{"checkout_at": "%now+1m"}),
		tr("ci", "sign_out", "status", "out"),
		want("vs", "status", "left"),
	},
	// 巡检计划 → 任务执行 → 不合格自动生成整改单 → 整改 → 复核关闭（质量经理审批）。
	"inspection": {
		mk("pl", "inspection_plan", map[string]any{"name": "每日安全巡检", "area": "一号车间", "frequency": "daily", "inspector": "%me"}),
		mk("ci", "check_item", map[string]any{"plan": "@pl", "name": "消防通道", "standard": "通道无堵塞"}),
		tr("pl", "activate", "status", "active"),
		mk("tk", "inspection_task", map[string]any{"plan": "@pl", "inspector": "%me", "started_at": "%now"}),
		tr("tk", "start", "status", "in_progress"),
		mk("rs", "inspection_result", map[string]any{"task": "@tk", "check_item": "@ci", "result": "fail", "remark": "通道堆放杂物"}),
		find("nc", "nonconformance", "source_result", "rs"),
		upd("nc", map[string]any{"rectifier": "%boss", "due_date": "%today+3"}),
		tr("nc", "dispatch", "status", "rectifying"),
		upd("nc", map[string]any{"root_cause": "现场管理疏忽", "corrective_action": "清理杂物并张贴标识", "rectified_on": "%today"}),
		tr("nc", "submit_review", "status", "pending_review"),
		tr("nc", "close", "status", "closed"),
	},
	// 客户 → 商机推进 → 大额赢单审批（≥ 50 万经上级）→ 自动生成合同。
	"crm": {
		mk("cu", "customer", map[string]any{"name": "E2E 主流程客户有限公司"}),
		mk("op", "opportunity", map[string]any{"name": "平台采购项目", "customer": "@cu", "won_date": "%today",
			"contract_file": "%file:opportunity.contract_file"}),
		mk("ln", "opportunity_line", map[string]any{"opportunity": "@op", "product": "平台许可", "quantity": 1, "unit_price": "600000.00"}),
		tr("op", "qualify", "stage", "requirement"),
		tr("op", "quote", "stage", "quoting"),
		tr("op", "win", "stage", "won"),
		find("ct", "contract", "opportunity", "op"),
	},
	// 请假申请 → 直属上级审批（≤ 3 天）→ 已批准。
	"oa": {
		mk("lv", "leave_request", map[string]any{"leave_type": "annual", "start_date": "%today+7", "end_date": "%today+8", "days": "2",
			"reason": "家中有事"}),
		tr("lv", "submit", "status", "approved"),
	},
}

// flowOrg 是主流程的组织夹具：发起人（平台管理员）的直属上级与部门负责人都是 boss。
type flowOrg struct {
	me, boss   string // 用户 ID
	bossSID    string
	adminSID   string
	pdf        []byte
	pdfEncoded string
}

// setupFlowOrg 新建 boss 与部门，把平台管理员放进该部门并以 boss 为直属上级。
func (e *v2env) setupFlowOrg(t *testing.T) *flowOrg {
	t.Helper()
	const pass = "e2e-boss-password"
	o := &flowOrg{adminSID: e.admin, pdf: []byte("%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n")}
	o.pdfEncoded = base64.StdEncoding.EncodeToString(o.pdf)
	o.me = e.mustUserID(e.admin)
	o.boss = e.createUser(e.admin, "boss11", "部门经理", pass, "")
	dept := e.confirm(e.admin, "platform.department.create", map[string]any{"name": "测试部", "leaderId": o.boss})
	deptID, _ := dept["id"].(string)
	require.NotEmpty(t, deptID, "%v", dept)
	e.confirm(e.admin, "platform.user.update", map[string]any{"id": o.me, "managerId": o.boss,
		"departments": []any{map[string]any{"id": deptID, "title": "员工"}}})
	o.bossSID = e.login("boss11", pass)
	return o
}

// confirmTest 在测试环境中调用需要人工确认的能力（确认后按冻结的环境执行，第 10.6.3 节）。
func (e *env) confirmTest(sid, capability string, args any) map[string]any {
	e.t.Helper()
	code, out := e.callTest(sid, capability, args, "")
	if code == 200 {
		return out
	}
	require.Equal(e.t, "confirmation_required", out["code"], "%s: %v", capability, out)
	res := e.callOK(sid, "platform.confirmation.decide", map[string]any{"id": out["confirmationId"], "decision": "approve"})
	require.Equal(e.t, "executed", res["status"], "%v", res)
	r, _ := res["result"].(map[string]any)
	return r
}

// flowRun 执行一个模板的主流程。
type flowRun struct {
	t   *testing.T
	e   *v2env
	org *flowOrg
	key string
	ids map[string]string // 别名 → 记录 ID
	obj map[string]string // 别名 → 对象
}

func runTemplateFlow(t *testing.T, e *v2env, org *flowOrg, key string, steps []flowStep) {
	// boss 在测试环境中绑定到模板的全部业务角色（成为测试成员，审批不被改派）。
	// 内置角色（负责人、开发者、业务管理员）在测试版中不能单独邀请（ADR-231），跳过。
	for _, r := range asSlice(e.callTestOK(e.admin, key+".role.list", map[string]any{}, "")["roles"]) {
		title, _ := r.(map[string]any)["title"].(string)
		require.NotEmpty(t, title, "角色标题应取 DSL metadata.title：%v", r)
		if builtin, _ := r.(map[string]any)["builtin"].(bool); builtin {
			continue
		}
		if name, _ := r.(map[string]any)["name"].(string); name != "" {
			e.confirmTest(e.admin, key+".role.bind", map[string]any{"role": name, "subjectType": "user", "subjectId": org.boss})
		}
	}
	f := &flowRun{t: t, e: e, org: org, key: key, ids: map[string]string{}, obj: map[string]string{}}
	for i, s := range steps {
		f.step(i+1, s)
	}
}

func (f *flowRun) cap(object, op string) string { return f.key + "." + object + "." + op }

// resolve 换掉占位符：@别名 → 记录 ID；@sample:<对象> → 该对象的一条示例记录；%me / %boss → 用户 ID；
// %today[+N] → 日期；%now[+Nh|+Nm] → 时间；%file:<对象>.<字段> → 上传一个 PDF 得到的文件 ID。
func (f *flowRun) resolve(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, it := range x {
			out[i] = f.resolve(it)
		}
		return out
	case string:
		now := time.Now()
		switch {
		case strings.HasPrefix(x, "@sample:"):
			obj := strings.TrimPrefix(x, "@sample:")
			rows := items(f.t, f.e.callTestOK(f.e.admin, f.cap(obj, "query"), map[string]any{"limit": 1}, ""))
			require.NotEmpty(f.t, rows, "%s 没有示例数据", obj)
			return rows[0]["id"]
		case strings.HasPrefix(x, "@"):
			id, ok := f.ids[x[1:]]
			require.True(f.t, ok, "未定义的别名 %s", x)
			return id
		case x == "%me":
			return f.org.me
		case x == "%boss":
			return f.org.boss
		case strings.HasPrefix(x, "%today"):
			days := 0
			if n := strings.TrimPrefix(x, "%today+"); n != x {
				days, _ = strconv.Atoi(n)
			}
			return now.AddDate(0, 0, days).Format("2006-01-02")
		case strings.HasPrefix(x, "%now"):
			if d := strings.TrimPrefix(x, "%now+"); d != x {
				dur, err := time.ParseDuration(d)
				require.NoError(f.t, err)
				now = now.Add(dur)
			}
			return now.UTC().Format(time.RFC3339)
		case strings.HasPrefix(x, "%file:"):
			object, field, _ := strings.Cut(strings.TrimPrefix(x, "%file:"), ".")
			up := f.e.callTestOK(f.e.admin, f.key+".file.upload", map[string]any{"object": object, "field": field, "name": "附件.pdf",
				"size": len(f.org.pdf), "mime": "application/pdf", "contentBase64": f.org.pdfEncoded}, "")
			return up["fileId"]
		}
	}
	return v
}

func (f *flowRun) args(fields map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range fields {
		out[k] = f.resolve(v)
	}
	return out
}

func (f *flowRun) get(alias string) map[string]any {
	return f.e.callTestOK(f.e.admin, f.cap(f.obj[alias], "get"), map[string]any{"id": f.ids[alias]}, "")
}

func (f *flowRun) step(n int, s flowStep) {
	t := f.t
	where := fmt.Sprintf("第 %d 步", n)
	switch s.kind {
	case "create":
		out := f.e.callTestOK(f.e.admin, f.cap(s.object, "create"), f.args(s.fields), "")
		id, _ := out["id"].(string)
		require.NotEmpty(t, id, "%s 新建 %s：%v", where, s.object, out)
		f.ids[s.alias], f.obj[s.alias] = id, s.object
	case "update":
		args := f.args(s.fields)
		args["id"], args["row_version"] = f.ids[s.alias], rv(f.get(s.alias))
		f.e.callTestOK(f.e.admin, f.cap(f.obj[s.alias], "update"), args, "")
	case "transition":
		args := map[string]any{"id": f.ids[s.alias], "row_version": rv(f.get(s.alias))}
		code, out := f.e.callTest(f.e.admin, f.cap(f.obj[s.alias], s.name), args, "")
		require.Equal(t, http.StatusOK, code, "%s %s.%s：%v", where, f.obj[s.alias], s.name, out)
		f.await(where, s.alias, s.field, s.value)
	case "convert":
		out := f.e.callTestOK(f.e.admin, f.cap(f.obj[s.value], s.name), map[string]any{"id": f.ids[s.value]}, "")
		id, _ := out["id"].(string)
		require.NotEmpty(t, id, "%s %s.%s：%v", where, f.obj[s.value], s.name, out)
		f.ids[s.alias], f.obj[s.alias] = id, s.object
	case "want":
		f.await(where, s.alias, s.field, s.value)
	case "find":
		filter := map[string]any{"filter": map[string]any{"field": s.name, "op": "eq", "value": f.ids[s.value]}, "limit": 1}
		f.e.eventually(90*time.Second, where+" 等待自动生成 "+s.object, func() bool {
			rows := items(t, f.e.callTestOK(f.e.admin, f.cap(s.object, "query"), filter, ""))
			if len(rows) == 0 {
				return false
			}
			f.ids[s.alias], f.obj[s.alias] = rows[0]["id"].(string), s.object
			return true
		})
	default:
		t.Fatalf("未知步骤 %q", s.kind)
	}
}

// await 等待记录字段变为期望值；期间同意 boss 与发起人名下全部待办审批（测试版）。
func (f *flowRun) await(where, alias, field, value string) {
	var last any
	f.e.eventually(120*time.Second, fmt.Sprintf("%s %s.%s = %s", where, f.obj[alias], field, value), func() bool {
		last = f.get(alias)[field]
		if fmt.Sprint(last) == value { // 数值字段按十进制文本比较
			return true
		}
		if last == value {
			return true
		}
		for _, sid := range []string{f.org.bossSID, f.org.adminSID} {
			for _, task := range items(f.t, f.e.callTestOK(sid, f.key+".approval.list_tasks", map[string]any{}, "")) {
				f.e.callTestOK(sid, f.key+".approval.decide", map[string]any{"taskId": task["taskId"], "decision": "approve", "comment": "同意"}, "")
			}
		}
		return false
	})
}

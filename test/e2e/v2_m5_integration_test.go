package e2e

// M5（工作日历与服务时限、统一待办、全局搜索、多公司与分级管理员，ADR-090~096、100）在真实二进制上的走查：
//   - 服务时限：按应用的工作日历计时并写回截止时间与状态；暂停 / 恢复 / 达成；超时（事件与通知）；
//     修改日历（设为放假）后进行中的计时在后台按新日历重算（ADR-100）；
//   - 统一待办：审批产生待办 → platform.todo.list 可见 → 审批后不再是待处理；外部系统 push 待办；
//   - 全局搜索：跨两个应用，只返回用户有权限的应用中的记录；
//   - 分级管理员：在范围内建部门成功，越界被拒；
//   - 多公司：company 行范围只看到本公司的记录。

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const m5wDSL = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: m5w, title: 服务台}
spec:
  timezone: Asia/Shanghai
  calendar: e2e_sla
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: ticket, title: 工单}
spec:
  titleField: title
  search: {fields: [title]}
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 标题}
      status:
        type: string
        title: 状态
        oneOf:
          - {const: new, title: 新建}
          - {const: waiting, title: 等待客户}
          - {const: resolved, title: 已解决}
      assignee: {type: string, format: uuid, title: 处理人, x-zeokeel-type: user}
      due_at: {type: string, format: date-time, title: 解决截止, readOnly: true}
      resolve_sla:
        type: string
        title: 解决时限
        readOnly: true
        oneOf:
          - {const: running, title: 计时中}
          - {const: paused, title: 已暂停}
          - {const: met, title: 按时完成}
          - {const: breached, title: 已超时}
  sla:
    - name: resolve
      title: 解决时限
      pause: "self.status == 'waiting'"
      stop: "self.status == 'resolved'"
      target: "duration('2h')"
      fields: {due: due_at, state: resolve_sla}
    - name: response
      title: 首次响应
      calendar: always
      stop: "has(self.status) && self.status != 'new'"
      target: "duration('1s')"
      onBreach:
        notify: {toField: assignee}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: purchase, title: 采购申请}
spec:
  titleField: title
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 事由}
      status:
        type: string
        title: 状态
        oneOf:
          - {const: draft, title: 草稿}
          - {const: approved, title: 已通过}
  stateMachine:
    field: status
    initial: draft
    transitions:
      - {name: submit, title: 提交审批, from: [draft], to: approved, approval: {name: purchase_approval}}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: contract, title: 合同}
spec:
  titleField: title
  company: {field: company}
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 合同名称}
      company: {type: string, format: uuid, title: 签约公司, x-zeokeel-type: department}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: agent, title: 坐席}
spec:
  permissions:
    - objects: [ticket, purchase]
      actions: [read, create, update, submit]
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: approver, title: 审批人}
spec:
  permissions:
    - objects: [purchase]
      actions: [read]
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: company_staff, title: 公司员工}
spec:
  permissions:
    - objects: [contract]
      actions: [read, create]
      rows:
        - scope: company
---
apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: purchase_approval, title: 采购审批}
spec:
  object: purchase
  steps:
    - name: review
      title: 审核
      assignees:
        - role: approver
      mode: any
`

// 第二个应用：只用于全局搜索按权限返回。
const m5xDSL = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: m5x, title: 知识库}
spec:
  timezone: Asia/Shanghai
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: note, title: 笔记}
spec:
  titleField: title
  search: {fields: [title]}
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 标题}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: reader, title: 读者}
spec:
  permissions:
    - objects: [note]
      actions: [read, create]
`

// tryConfirm 调用能力；需要人工确认时批准，返回最终的成功与否与结果（越界等错误可能在确认前或执行时返回）。
func (e *env) tryConfirm(sid, capability string, args any) (bool, map[string]any) {
	e.t.Helper()
	code, out := e.call(sid, capability, args)
	if code == http.StatusOK {
		return true, out
	}
	if out["code"] != "confirmation_required" {
		return false, out
	}
	code, res := e.call(sid, "platform.confirmation.decide", map[string]any{"id": out["confirmationId"], "decision": "approve"})
	if code != http.StatusOK {
		return false, res
	}
	return res["status"] == "executed", res
}

func slaItem(t *testing.T, out map[string]any, name string) map[string]any {
	t.Helper()
	for _, it := range items(t, out) {
		if it["name"] == name {
			return it
		}
	}
	return nil
}

func TestV2M5IntegrationWalkthrough(t *testing.T) {
	e := setupV2(t, v2Options{})
	sh, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	// 7×24 的工作日历（之后把今天和明天设为放假，验证按新日历重算）
	e.confirm(e.admin, "platform.calendar.create", map[string]any{"name": "e2e_sla", "title": "走查日历", "timezone": "Asia/Shanghai",
		"weekdays": []int{1, 2, 3, 4, 5, 6, 7}, "hours": [][]string{{"00:00", "24:00"}}})
	e.createApp(e.admin, "m5w", "服务台", m5wDSL)
	e.createApp(e.admin, "m5x", "知识库", m5xDSL)

	agentID := e.createUser(e.admin, "m5_agent", "坐席小王", salesPass, "")
	approverID := e.createUser(e.admin, "m5_approver", "审批人老李", salesPass, "")
	e.bindRole(e.admin, "m5w", "agent", agentID)
	e.bindRole(e.admin, "m5w", "approver", approverID)
	agent := e.login("m5_agent", salesPass)
	approver := e.login("m5_approver", salesPass)

	createTicket := func(title string) map[string]any {
		var out map[string]any
		e.eventually(20*time.Second, "坐席获得角色", func() bool {
			var code int
			code, out = e.call(agent, "m5w.ticket.create", map[string]any{"title": title, "status": "new", "assignee": agentID})
			return code == http.StatusOK
		})
		return out
	}
	getTicket := func(id any) map[string]any { return e.callOK(agent, "m5w.ticket.get", map[string]any{"id": id}) }
	update := func(id any, set map[string]any) {
		cur := getTicket(id)
		args := map[string]any{"id": id, "row_version": rv(cur)}
		for k, v := range set {
			args[k] = v
		}
		e.callOK(agent, "m5w.ticket.update", args)
	}

	t.Run("服务时限：营业时间计时、写回、暂停恢复、修改日历后重算、达成", func(t *testing.T) {
		e := e.forT(t)
		tk := createTicket("打印机卡纸")
		id := tk["id"]
		var rec map[string]any
		e.eventually(30*time.Second, "写回截止时间与状态", func() bool {
			rec = getTicket(id)
			return rec["resolve_sla"] == "running" && rec["due_at"] != nil
		})
		created, err := time.Parse(time.RFC3339, rec["created_at"].(string))
		require.NoError(t, err)
		due, err := time.Parse(time.RFC3339, rec["due_at"].(string))
		require.NoError(t, err)
		assert.InDelta(t, (2 * time.Hour).Seconds(), due.Sub(created).Seconds(), 60, "7×24 日历：截止 = 开始 + 2 小时")
		s := slaItem(t, e.callOK(agent, "m5w.sla.get", map[string]any{"object": "ticket", "id": id}), "resolve")
		require.NotNil(t, s)
		assert.Equal(t, "running", s["status"])

		// 今天和明天放假：进行中的计时在后台按新日历重算，截止移到后天 02:00（上海时间）
		now := time.Now().In(sh)
		today := now.Format("2006-01-02")
		tomorrow := now.AddDate(0, 0, 1).Format("2006-01-02")
		dayAfter := time.Date(now.Year(), now.Month(), now.Day()+2, 2, 0, 0, 0, sh)
		e.confirm(e.admin, "platform.calendar.set_days", map[string]any{"name": "e2e_sla", "days": []map[string]any{
			{"date": today, "kind": "holiday", "note": "走查"}, {"date": tomorrow, "kind": "holiday", "note": "走查"}}})
		e.eventually(60*time.Second, "修改日历后重算截止时间", func() bool {
			rec = getTicket(id)
			d, err := time.Parse(time.RFC3339, rec["due_at"].(string))
			return err == nil && d.Equal(dayAfter)
		})

		// 暂停：截止时间清空、状态 paused；恢复：重新计时
		update(id, map[string]any{"status": "waiting"})
		e.eventually(30*time.Second, "暂停", func() bool {
			rec = getTicket(id)
			return rec["resolve_sla"] == "paused" && rec["due_at"] == nil
		})
		update(id, map[string]any{"status": "new"})
		e.eventually(30*time.Second, "恢复", func() bool {
			rec = getTicket(id)
			return rec["resolve_sla"] == "running" && rec["due_at"] != nil
		})
		update(id, map[string]any{"status": "resolved"})
		e.eventually(30*time.Second, "解决后按时完成", func() bool {
			return getTicket(id)["resolve_sla"] == "met"
		})
	})

	t.Run("服务时限超时：sla.breached 事件与站内通知", func(t *testing.T) {
		e := e.forT(t)
		tk := createTicket("网络中断")
		time.Sleep(2 * time.Second) // 首次响应目标 1 秒（always 日历）
		update(tk["id"], map[string]any{"title": "网络中断（加急）"})
		e.eventually(90*time.Second, "首次响应超时", func() bool {
			s := slaItem(t, e.callOK(agent, "m5w.sla.get", map[string]any{"object": "ticket", "id": tk["id"]}), "response")
			return s != nil && s["status"] == "breached"
		})
		e.eventually(30*time.Second, "超时事件写入 outbox", func() bool {
			return e.count(`SELECT count(*) FROM app_m5w_sys.outbox WHERE event->>'type' LIKE '%.sla.breached'`) >= 1
		})
		e.eventually(60*time.Second, "处理人收到超时通知", func() bool {
			for _, title := range e.notificationTitles(agent) {
				if title == "已超时：网络中断（加急）（首次响应）" {
					return true
				}
			}
			return false
		})
	})

	t.Run("统一待办：审批产生待办，审批后不再待处理；外部待办", func(t *testing.T) {
		e := e.forT(t)
		var p map[string]any
		e.eventually(20*time.Second, "建采购申请", func() bool {
			var code int
			code, p = e.call(agent, "m5w.purchase.create", map[string]any{"title": "采购显示器"})
			return code == http.StatusOK
		})
		cur := e.callOK(agent, "m5w.purchase.get", map[string]any{"id": p["id"]})
		e.callOK(agent, "m5w.purchase.submit", map[string]any{"id": p["id"], "row_version": rv(cur)})
		var todo map[string]any
		e.eventually(30*time.Second, "审批人的待办", func() bool {
			for _, it := range items(t, e.callOK(approver, "platform.todo.list", map[string]any{})) {
				if it["source"] == "approval" && it["app"] == "m5w" {
					todo = it
					return true
				}
			}
			return false
		})
		assert.NotEmpty(t, todo["title"], "%v", todo)
		cnt := e.callOK(approver, "platform.todo.count", map[string]any{})
		assert.EqualValues(t, 1, cnt["open"], "%v", cnt)

		tasks := e.pendingTasks(approver, "m5w")
		require.Len(t, tasks, 1)
		e.callOK(approver, "m5w.approval.decide", map[string]any{"taskId": tasks[0]["taskId"], "decision": "approve", "comment": "同意"})
		e.eventually(30*time.Second, "审批后待办关闭", func() bool {
			return len(items(t, e.callOK(approver, "platform.todo.list", map[string]any{}))) == 0
		})
		done := items(t, e.callOK(approver, "platform.todo.list", map[string]any{"status": "done"}))
		assert.Contains(t, names(done, "id"), todo["id"], "审批后的待办在已处理中")

		// 外部系统推送待办（平台管理员）
		out := e.callOK(e.admin, "platform.todo.push", map[string]any{"system": "erp", "items": []map[string]any{
			{"externalId": "PO-1", "user": "m5_approver", "title": "ERP 采购订单待确认", "url": "https://erp.example.com/po/1", "status": "open"},
			{"externalId": "PO-2", "user": "nobody_here", "title": "找不到的人", "url": "https://erp.example.com/po/2", "status": "open"}}})
		assert.EqualValues(t, 1, out["accepted"], "%v", out)
		assert.Len(t, asSlice(out["skipped"]), 1)
		ext := items(t, e.callOK(approver, "platform.todo.list", map[string]any{}))
		require.Len(t, ext, 1)
		assert.Equal(t, "external", ext[0]["source"])
		e.callOK(approver, "platform.todo.dismiss", map[string]any{"id": ext[0]["id"]})
		assert.Empty(t, items(t, e.callOK(approver, "platform.todo.list", map[string]any{})))
	})

	t.Run("全局搜索：跨应用，只返回有权限的应用", func(t *testing.T) {
		e := e.forT(t)
		readerID := e.createUser(e.admin, "m5_reader", "知识库读者", salesPass, "")
		e.bindRole(e.admin, "m5x", "reader", readerID)
		reader := e.login("m5_reader", salesPass)
		createTicket("服务器机房巡检")
		e.eventually(20*time.Second, "读者获得角色", func() bool {
			code, _ := e.call(reader, "m5x.note.create", map[string]any{"title": "服务器机房巡检手册"})
			return code == http.StatusOK
		})
		apps := func(sid string) map[string]bool {
			out := e.callOK(sid, "platform.search", map[string]any{"query": "机房巡检"})
			got := map[string]bool{}
			for _, h := range items2(out, "results") {
				got[h["app"].(string)] = true
			}
			return got
		}
		e.eventually(60*time.Second, "管理员在两个应用中都能搜到", func() bool {
			got := apps(e.admin)
			return got["m5w"] && got["m5x"]
		})
		got := apps(agent)
		assert.True(t, got["m5w"], "坐席搜到服务台的工单：%v", got)
		assert.False(t, got["m5x"], "坐席没有知识库权限：%v", got)
		got = apps(reader)
		assert.True(t, got["m5x"], "%v", got)
		assert.False(t, got["m5w"], "%v", got)
	})

	t.Run("多公司行范围与分级管理员越界", func(t *testing.T) {
		e := e.forT(t)
		group := e.confirm(e.admin, "platform.department.create", map[string]any{"name": "走查集团"})["id"].(string)
		compA := e.confirm(e.admin, "platform.department.create", map[string]any{"name": "A 公司", "parentId": group})["id"].(string)
		compB := e.confirm(e.admin, "platform.department.create", map[string]any{"name": "B 公司", "parentId": group})["id"].(string)
		for _, d := range []string{compA, compB} {
			e.confirm(e.admin, "platform.company.set", map[string]any{"departmentId": d, "isCompany": true})
		}
		user := func(name, dept string) (string, string) {
			id := e.createUser(e.admin, name, name, salesPass, "")
			e.confirm(e.admin, "platform.user.update", map[string]any{"id": id, "departments": []map[string]any{{"id": dept, "isPrimary": true}}})
			e.bindRole(e.admin, "m5w", "company_staff", id)
			return id, e.login(name, salesPass)
		}
		_, ua := user("m5_ua", compA)
		uhID, uh := user("m5_uh", compA)
		_, ub := user("m5_ub", compB)
		create := func(sid, title string) string {
			var out map[string]any
			e.eventually(20*time.Second, "员工获得角色", func() bool {
				var code int
				code, out = e.call(sid, "m5w.contract.create", map[string]any{"title": title})
				return code == http.StatusOK
			})
			return out["id"].(string)
		}
		a := create(ua, "A 公司的合同")
		b := create(ub, "B 公司的合同")
		ra := e.callOK(ua, "m5w.contract.get", map[string]any{"id": a})
		assert.Equal(t, compA, ra["company"], "新建时取创建者的主公司")
		seen := names(items(t, e.callOK(ua, "m5w.contract.query", map[string]any{"limit": 100})), "id")
		assert.Contains(t, seen, a)
		assert.NotContains(t, seen, b, "看不到其他公司的合同")
		code, _ := e.call(ua, "m5w.contract.get", map[string]any{"id": b})
		assert.NotEqual(t, http.StatusOK, code)

		// 分级管理员：管理范围 A 公司；在范围内建部门成功，在 B 公司下建部门被拒
		e.confirm(e.admin, "platform.role.bind", map[string]any{"role": "org_admin", "subjectType": "user", "subjectId": uhID, "scopeDepartmentId": compA})
		ok, out := e.tryConfirm(uh, "platform.department.create", map[string]any{"name": "A 公司销售部", "parentId": compA})
		assert.True(t, ok, "范围内：%v", out)
		ok, out = e.tryConfirm(uh, "platform.department.create", map[string]any{"name": "越界部门", "parentId": compB})
		assert.False(t, ok, "越界应被拒：%v", out)
		assert.Contains(t, mustJSON(out), "超出你的管理范围")
		code, _ = e.call(uh, "platform.settings.update", map[string]any{"key": "ratelimit.read_rps", "value": 10})
		assert.Equal(t, http.StatusForbidden, code, "分级管理员不能改平台设置")
	})
}

// items2 取输出中 key 对应的对象数组。
func items2(out map[string]any, key string) []map[string]any {
	var res []map[string]any
	for _, x := range asSlice(out[key]) {
		if m, ok := x.(map[string]any); ok {
			res = append(res, m)
		}
	}
	return res
}

package e2e

// M3 组织与审批（ADR-070～079）在真实部署（PG 19）中的端到端覆盖：
//   - 审批委托：委托期间新到的待办直接交给受托人（delegatedFrom），委托人在 "我委托的" 中可见；
//   - 审批人填写字段：必填字段缺失时不能同意，同意时填写的值写入记录；
//   - 退回任意已完成步骤（return_to），退回后被作废的任务保留，重新审批；
//   - 抄送：实例通过时抄送，抄送人在 "抄送我的" 中看到；
//   - 按部门授予的角色 + departmentField 数据范围：只看到授权部门（含下级）的记录；
//   - 离职交接：停用员工 → 交接给接收人（负责的记录、待办审批、应用角色复制），接收人能继续审批。

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const orgAppDSL = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: orgx, title: 组织审批}
spec:
  timezone: Asia/Shanghai
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: claim, title: 报销}
spec:
  titleField: title
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 事由}
      dept: {type: string, format: uuid, title: 部门, x-zeokeel-type: department}
      pay_date: {type: string, format: date, title: 付款日期}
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
      - name: submit
        title: 提交审批
        from: [draft]
        to: approved
        approval: {name: claim_approval}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: staff, title: 员工}
spec:
  permissions:
    - objects: [claim]
      actions: [read, create, update, submit, history]
      rows:
        - scope: owner
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: reviewer, title: 审核}
spec:
  permissions:
    - objects: [claim]
      actions: [read, history]
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: finance, title: 财务}
spec:
  permissions:
    - objects: [claim]
      actions: [read, history]
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: dept_viewer, title: 部门查看}
spec:
  scopedByDepartment: true
  permissions:
    - objects: [claim]
      actions: [read]
      rows:
        - {scope: departmentField, field: dept, includeChildren: true}
---
apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: claim_approval, title: 报销审批}
spec:
  object: claim
  steps:
    - name: review
      title: 审核
      assignees:
        - role: reviewer
      mode: any
    - name: pay
      title: 财务付款
      assignees:
        - role: finance
      mode: any
      editableFields: [pay_date]
      approverRequired: [pay_date]
      cc:
        - role: reviewer
      ccOn: approved
  onReject: {to: any_previous}
  allowDelegate: true
`

func TestM3OrgApproval(t *testing.T) {
	e := setup(t)
	admin := e.login("admin", adminPass)
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}
	const app = "orgx"
	e.createApp(admin, app, "组织审批", orgAppDSL)

	user := func(name string) (string, string) {
		id := e.createUser(admin, name, name, salesPass, "")
		return id, e.login(name, salesPass)
	}
	empID, emp := user("o_emp")
	revID, rev := user("o_rev")
	rev2ID, rev2 := user("o_rev2")
	finID, fin := user("o_fin")
	leaverID, leaver := user("o_leaver")
	newbieID, newbie := user("o_newbie")
	viewerID, viewer := user("o_viewer")
	for u, roles := range map[string][]string{empID: {"staff"}, revID: {"reviewer"}, finID: {"finance"}, leaverID: {"staff", "reviewer"}} {
		for _, r := range roles {
			e.bindRole(admin, app, r, u)
		}
	}
	deptA := e.confirm(admin, "platform.department.create", map[string]any{"name": "华东区"})["id"].(string)
	deptA1 := e.confirm(admin, "platform.department.create", map[string]any{"name": "上海分公司", "parentId": deptA})["id"].(string)
	deptB := e.confirm(admin, "platform.department.create", map[string]any{"name": "华南区"})["id"].(string)
	// 按部门授予：o_viewer 只负责华东区（含下级）
	e.confirm(admin, app+".role.bind", map[string]any{"role": "dept_viewer", "subjectType": "user", "subjectId": viewerID,
		"scopeDepartment": deptA, "scopeIncludeChildren": true})

	create := func(sid, title, dept string) string {
		var out map[string]any
		e.eventually(15*time.Second, "员工获得角色", func() bool {
			var code int
			code, out = e.call(sid, app+".claim.create", map[string]any{"title": title, "dept": dept})
			return code == http.StatusOK
		})
		return out["id"].(string)
	}
	submit := func(sid, id string) {
		cur := e.callOK(sid, app+".claim.get", map[string]any{"id": id})
		e.callOK(sid, app+".claim.submit", map[string]any{"id": id, "row_version": rv(cur)})
	}
	waitTask := func(sid, what string, args map[string]any, pred func(map[string]any) bool) map[string]any {
		var got map[string]any
		e.eventually(20*time.Second, what, func() bool {
			for _, tk := range items(t, e.callOK(sid, app+".approval.list_tasks", args)) {
				if pred == nil || pred(tk) {
					got = tk
					return true
				}
			}
			return false
		})
		return got
	}

	t.Run("委托、填写字段、退回任意步骤与抄送", func(t *testing.T) {
		// 管理员替 o_rev 设置委托（o_rev 休假）：期间新到的审核待办直接交给 o_rev2
		now := time.Now().UTC()
		d := e.callOK(admin, "platform.delegate.set", map[string]any{"userId": revID, "delegateId": rev2ID,
			"startsAt": now.Add(-time.Minute).Format(time.RFC3339), "endsAt": now.Add(24 * time.Hour).Format(time.RFC3339), "reason": "年假"})
		require.NotEmpty(t, d["id"])

		c1 := create(emp, "差旅报销", deptA)
		submit(emp, c1)
		task := waitTask(rev2, "受托人收到审核待办", nil, func(tk map[string]any) bool { return tk["recordId"] == c1 })
		assert.Equal(t, revID, task["delegatedFrom"], "委托改派：%v", task)
		assert.Empty(t, filterRecord(items(t, e.callOK(rev, app+".approval.list_tasks", map[string]any{})), c1), "委托人本人不再收到待办")
		mine := items(t, e.callOK(rev, app+".approval.list_tasks", map[string]any{"delegated": true, "status": "pending"}))
		assert.NotEmpty(t, filterRecord(mine, c1), "委托人在 我委托的 中看到被代办的任务")
		e.callOK(rev2, app+".approval.decide", map[string]any{"taskId": task["taskId"], "decision": "approve", "comment": "代审同意"})

		// 财务：付款日期必填，未填写不能同意
		pay := waitTask(fin, "财务收到待办", nil, func(tk map[string]any) bool { return tk["recordId"] == c1 })
		code, out := e.call(fin, app+".approval.decide", map[string]any{"taskId": pay["taskId"], "decision": "approve"})
		assert.NotEqual(t, http.StatusOK, code, "必填的审批人字段缺失时应拒绝：%v", out)

		// 退回到已完成的 "审核" 步骤（任意已完成步骤）
		inst := e.callOK(fin, app+".approval.get", map[string]any{"id": pay["instanceId"]})
		var targets []string
		for _, x := range asSlice(inst["returnTargets"]) {
			targets = append(targets, fmt.Sprint(x.(map[string]any)["step"]))
		}
		assert.Contains(t, targets, "review", "可退回的步骤：%v", inst["returnTargets"])
		assert.Contains(t, targets, "initiator")
		e.callOK(fin, app+".approval.return_to", map[string]any{"taskId": pay["taskId"], "step": "review", "comment": "请补充发票"})
		again := waitTask(rev2, "退回后重新审核", nil, func(tk map[string]any) bool { return tk["recordId"] == c1 && tk["taskId"] != task["taskId"] })
		e.callOK(rev2, app+".approval.decide", map[string]any{"taskId": again["taskId"], "decision": "approve", "comment": "已补充"})

		pay2 := waitTask(fin, "财务再次收到待办", nil, func(tk map[string]any) bool { return tk["recordId"] == c1 && tk["taskId"] != pay["taskId"] })
		e.callOK(fin, app+".approval.decide", map[string]any{"taskId": pay2["taskId"], "decision": "approve", "comment": "已付款",
			"fieldValues": map[string]any{"pay_date": "2027-01-15"}})
		e.eventually(20*time.Second, "报销通过", func() bool {
			r := e.callOK(emp, app+".claim.get", map[string]any{"id": c1})
			return r["status"] == "approved"
		})
		r := e.callOK(emp, app+".claim.get", map[string]any{"id": c1})
		assert.Equal(t, "2027-01-15", r["pay_date"], "审批人填写的字段写入记录")

		// 历史：被退回作废的任务保留
		got := e.callOK(admin, app+".approval.get", map[string]any{"id": pay["instanceId"]})
		superseded := 0
		for _, x := range asSlice(got["tasks"]) {
			if x.(map[string]any)["superseded"] == true {
				superseded++
			}
		}
		assert.GreaterOrEqual(t, superseded, 1, "退回作废的任务保留在历史中：%v", got["tasks"])

		// 抄送：实例通过时抄送审核角色（o_rev 与 o_leaver）
		cc := waitTask(rev, "通过后抄送审核人", map[string]any{"kind": "cc"}, func(tk map[string]any) bool { return tk["recordId"] == c1 })
		assert.Equal(t, "cc", cc["kind"])
		e.callOK(admin, "platform.delegate.revoke", map[string]any{"id": d["id"]})
	})

	t.Run("按部门授予的角色只看到授权部门的记录", func(t *testing.T) {
		a := create(emp, "华东报销", deptA)
		a1 := create(emp, "上海报销", deptA1)
		b := create(emp, "华南报销", deptB)
		var seen []string
		e.eventually(15*time.Second, "部门查看角色生效", func() bool {
			code, out := e.call(viewer, app+".claim.query", map[string]any{"limit": 100})
			if code != http.StatusOK {
				return false
			}
			seen = names(items(t, out), "id")
			return len(seen) > 0
		})
		assert.Contains(t, seen, a)
		assert.Contains(t, seen, a1, "含下级部门")
		assert.NotContains(t, seen, b, "其他部门不可见")
		code, _ := e.call(viewer, app+".claim.get", map[string]any{"id": b})
		assert.NotEqual(t, http.StatusOK, code)
		members := roleMembers(t, e.callOK(admin, app+".role.members", map[string]any{"role": "dept_viewer"}))
		require.Len(t, members, 1)
		assert.Equal(t, deptA, members[0]["scopeDepartmentId"])
	})

	t.Run("离职交接：记录、待办与角色转给接收人", func(t *testing.T) {
		own := create(leaver, "离职人员的报销", deptB)
		c2 := create(emp, "待审核的报销", deptA)
		submit(emp, c2)
		waitTask(leaver, "离职人员有待办", nil, func(tk map[string]any) bool { return tk["recordId"] == c2 })

		dis := e.confirm(admin, "platform.user.disable", map[string]any{"id": leaverID})
		assert.Equal(t, true, dis["handoverSuggested"], "%v", dis)
		pv := e.callOK(admin, "platform.handover.preview", map[string]any{"userId": leaverID, "apps": []any{app}})
		pa := asSlice(pv["apps"])
		require.Len(t, pa, 1, "%v", pv)
		assert.EqualValues(t, 1, pa[0].(map[string]any)["records"])
		assert.EqualValues(t, 1, pa[0].(map[string]any)["tasks"])

		h := e.confirm(admin, "platform.user.handover", map[string]any{"userId": leaverID, "toUserId": newbieID, "apps": []any{app},
			"scope": map[string]any{"owner": true, "tasks": true, "shares": true, "roleBindings": true}})
		hid, _ := h["id"].(string)
		require.NotEmpty(t, hid, "%v", h)
		var report map[string]any
		e.eventually(60*time.Second, "交接完成", func() bool {
			report = e.callOK(admin, "platform.handover.get", map[string]any{"id": hid})
			if report["status"] == "failed" {
				t.Fatalf("交接失败：%v", report)
			}
			return report["status"] == "succeeded"
		})
		ra := asSlice(report["report"].(map[string]any)["apps"])
		require.Len(t, ra, 1, "%v", report)
		r0 := ra[0].(map[string]any)
		assert.EqualValues(t, 1, r0["tasks"], "%v", r0)
		assert.EqualValues(t, 2, r0["roleBindings"], "复制 staff 与 reviewer：%v", r0)

		// 接收人：拥有复制的角色、成为记录负责人、收到转交的待办并能继续审批
		rec := e.callOK(admin, app+".claim.get", map[string]any{"id": own})
		assert.Equal(t, newbieID, rec["owner_id"], "负责人转给接收人")
		for _, role := range []string{"staff", "reviewer"} {
			ms := roleMembers(t, e.callOK(admin, app+".role.members", map[string]any{"role": role}))
			assert.Contains(t, names(ms, "subjectId"), newbieID, "角色 %s 复制给接收人", role)
		}
		tk := waitTask(newbie, "接收人收到转交的待办", nil, func(tk map[string]any) bool { return tk["recordId"] == c2 })
		e.callOK(newbie, app+".approval.decide", map[string]any{"taskId": tk["taskId"], "decision": "approve", "comment": "接手审核"})
		waitTask(fin, "转交后流程继续", nil, func(tk map[string]any) bool { return tk["recordId"] == c2 })
	})
}

// filterRecord 返回 recordId 为 id 的任务。
func filterRecord(ts []map[string]any, id string) []map[string]any {
	var out []map[string]any
	for _, tk := range ts {
		if tk["recordId"] == id {
			out = append(out, tk)
		}
	}
	return out
}

// roleMembers 取 <app>.role.members 输出中的成员列表。
func roleMembers(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	raw, ok := out["members"].([]any)
	require.True(t, ok, "缺少 members：%v", out)
	var res []map[string]any
	for _, it := range raw {
		res = append(res, it.(map[string]any))
	}
	return res
}

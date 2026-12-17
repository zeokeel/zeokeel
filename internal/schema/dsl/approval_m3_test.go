package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

// 组织审批人、并行分支、抄送、可填字段、onReject 对象写法（ADR-072～074）。

const bigDealStep = "    - {name: d, title: 总监, assignees: [{role: sales}, {field: sales}]}\n"

func m3Approval(steps string) string {
	return replace(fullApp(), bigDealStep, steps)
}

const m3Steps = `    - name: line
      title: 逐级
      assignees: [{managerChain: {of: self.owner_id, untilLevel: 5, maxLevels: 4}}]
    - name: meet
      title: 会审
      join: any
      parallel:
        - {name: dept, assignees: [{departmentLeader: {department: "self.name"}}]}
        - {name: fin, mode: any, assignees: [{roleInDepartment: {role: sales, department: "self.name"}}]}
      cc: [{field: sales}]
      ccOn: finished
    - name: cfo
      title: CFO
      assignees: [{position: {code: CFO}}, {leaderChain: {untilLevel: "has(self.amount) && self.amount > 100.0 ? 7 : 5"}}]
      editableFields: [close_date]
      approverRequired: [close_date]
  onReject: {to: any_previous, resubmit: to_returner}
  dedupe: adjacent
  selfApprove: skip
`

func TestApprovalM3Valid(t *testing.T) {
	src := m3Approval(strings.Replace(m3Steps, ", {leaderChain: {untilLevel: \"has(self.amount) && self.amount > 100.0 ? 7 : 5\"}}", "", 1))
	var calls []ExprRequest
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{calls: &calls}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	ap := r.App.Approvals[0]
	if ap.Spec.OnReject == nil || ap.Spec.OnReject.To != "any_previous" || ap.Spec.Steps[0].Assignees[0].ManagerChain.UntilLevel != "5" {
		t.Fatalf("解析：%+v", ap.Spec)
	}
	kinds := map[string]string{}
	for _, c := range calls {
		kinds[c.Expr] = string(c.Kind) + ":" + c.Result
	}
	if kinds["self.owner_id"] != "assignee_user:string" || kinds["self.name"] != "assignee_dept:string" {
		t.Fatalf("表达式检查：%v", kinds)
	}
	// 字符串写法仍可用，往返输出保持
	b, _ := json.Marshal(OnReject{Value: "terminate"})
	if string(b) != `"terminate"` {
		t.Fatal(string(b))
	}
}

func TestApprovalM3UntilLevelExpr(t *testing.T) {
	src := m3Approval(`    - name: line
      title: 逐级
      assignees: [{leaderChain: {untilLevel: "has(self.amount) && self.amount > 100.0 ? 7 : 5"}}]
`)
	var calls []ExprRequest
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{calls: &calls}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	found := false
	for _, c := range calls {
		found = found || (c.Kind == ExprChainLevel && c.Result == "int")
	}
	if !found {
		t.Fatalf("untilLevel 按 int 检查：%+v", calls)
	}
}

func TestApprovalM3Errors(t *testing.T) {
	cases := []struct {
		name, steps, path, msg string
	}{
		{"assignees 与 parallel 同时", `    - {name: a, title: A, assignees: [{role: sales}], parallel: [{name: x, assignees: [{role: sales}]}, {name: y, assignees: [{role: sales}]}]}
`, "/spec/steps/0", "二选一"},
		{"都没有", `    - {name: a, title: A}
`, "/spec/steps/0", "二选一"},
		{"链式与其他审批人混用", `    - {name: a, title: A, assignees: [{managerChain: {}}, {role: sales}]}
`, "/spec/steps/0/assignees", "链式"},
		{"分支重名", `    - {name: a, title: A, parallel: [{name: x, assignees: [{role: sales}]}, {name: x, assignees: [{role: sales}]}]}
`, "/spec/steps/0/parallel/1/name", "重名"},
		{"按部门角色不存在", `    - {name: a, title: A, assignees: [{roleInDepartment: {role: nope}}]}
`, "/spec/steps/0/assignees/0/roleInDepartment/role", "nope"},
		{"可填字段不存在", `    - {name: a, title: A, assignees: [{role: sales}], editableFields: [nope]}
`, "/spec/steps/0/editableFields/0", "nope"},
		{"状态字段不能填写", `    - {name: a, title: A, assignees: [{role: sales}], editableFields: [stage]}
`, "/spec/steps/0/editableFields/0", "不能由审批人填写"},
		{"必填不在可填字段中", `    - {name: a, title: A, assignees: [{role: sales}], editableFields: [close_date], approverRequired: [name]}
`, "/spec/steps/0/approverRequired/0", "editableFields"},
		{"抄送过多", "    - {name: a, title: A, assignees: [{role: sales}], cc: [" + strings.Repeat("{role: sales}, ", 20) + "{role: sales}]}\n",
			"/spec/steps/0/cc", "最多 20"},
		{"onReject 目标不存在", `    - {name: a, title: A, assignees: [{role: sales}]}
  onReject: {to: nope}
`, "/spec/onReject/to", "nope"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := validate(t, m3Approval(c.steps), Options{Features: FeaturesAll, Expr: fakeExpr{}})
			found := false
			for _, d := range r.Diagnostics {
				if d.Path == c.path && strings.Contains(d.Message, c.msg) {
					found = true
				}
			}
			if !found {
				t.Fatalf("未找到 %s %q：\n%s", c.path, c.msg, r.Diagnostics.Error())
			}
		})
	}
}

// 组织审批的新键在 M5 及完整规格中支持（第 18 章）。
func TestApprovalM3Feature(t *testing.T) {
	src := m3Approval(`    - {name: a, title: A, parallel: [{name: x, assignees: [{role: sales}]}, {name: y, assignees: [{role: sales}]}]}
`)
	r := validate(t, src, Options{Features: FeaturesM4, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeUnsupported, "/spec/steps/0/parallel", "M5")
	r = validate(t, m3Approval(`    - {name: a, title: A, assignees: [{position: {code: CFO}}]}
`), Options{Features: FeaturesM4, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeUnsupported, "/spec/steps/0/assignees/0/position", "M5")
}

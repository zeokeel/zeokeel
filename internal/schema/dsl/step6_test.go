package dsl

import (
	"strings"
	"testing"
)

const celObject = `---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: deal, title: 交易}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, maxLength: 100, x-zeokeel-validations: [{rule: "size(self) > 1", message: 太短}]}
      amount: {type: string, title: 金额, x-zeokeel-type: money}
      total: {type: string, title: 合计, readOnly: true, x-zeokeel-type: money, x-zeokeel-formula: "self.amount * 2.0"}
      stage: {type: string, title: 阶段, enum: [a, b]}
      owner2: {type: string, format: uuid, title: 负责人2, x-zeokeel-type: user}
    x-zeokeel-validations:
      - {rule: "self.amount == oldSelf.amount", message: 不能改金额}
      - {rule: "!oldSelf.hasValue() || true", message: m, optionalOldSelf: true, messageExpression: "'x'"}
  stateMachine:
    field: stage
    initial: a
    transitions:
      - name: go
        title: 前进
        from: [a]
        to: b
        guard: "self.amount > 0.0 && input.why != ''"
        guardMessage: 金额为 0
        input: {type: object, properties: {why: {type: string, title: 原因}}}
        approval: {name: deal_apv, when: "self.amount > 100.0"}
---
apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: deal_apv, title: 审批}
spec:
  object: deal
  steps:
    - {name: s1, title: 一, when: "self.amount > 1.0", assignees: [{managerOf: self.owner_id}, {expr: "[self.owner2]"}]}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: viewer, title: 查看}
spec:
  permissions:
    - objects: [deal]
      actions: [read]
      rows: [{filter: "self.stage == 'a'"}]
    - objects: [deal]
      actions: [go]
      when: "user.hasRole('x')"
`

func TestStep6Collects(t *testing.T) {
	var calls []ExprRequest
	r := validate(t, m1App+celObject, Options{Features: FeaturesAll, Expr: fakeExpr{calls: &calls}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	kinds := map[ExprKind]ExprRequest{}
	for _, c := range calls {
		kinds[c.Kind] = c
	}
	for _, k := range []ExprKind{ExprValidation, ExprMessageExpression, ExprFormula, ExprGuard, ExprApprovalWhen,
		ExprStepWhen, ExprAssigneeUser, ExprAssigneeList, ExprRowFilter, ExprPermissionWhen} {
		if _, ok := kinds[k]; !ok {
			t.Errorf("未检查 %s", k)
		}
	}
	if !kinds[ExprRowFilter].Translatable || kinds[ExprGuard].Translatable {
		t.Error("只有行级条件与汇总过滤要求可翻译")
	}
	if f := kinds[ExprFormula]; f.Result != "double" || f.Self["amount"].Type != "double" || f.Self["owner_id"].Type != "string" {
		t.Errorf("formula: %+v", f)
	}
	if g := kinds[ExprGuard]; g.Input["why"].Type != "string" || g.Result != "bool" {
		t.Errorf("guard: %+v", g)
	}
	for _, c := range calls {
		if c.Kind == ExprValidation && c.SelfType == "string" && c.Self != nil {
			t.Error("字段级规则的 self 是字段值")
		}
		if c.Kind == ExprValidation && strings.Contains(c.Expr, "hasValue") && !c.OptionalOldSelf {
			t.Error("optionalOldSelf")
		}
		if c.Expr == "size(self) > 1" && (c.SelfType != "string" || c.Self["name"].MaxLength != 0) {
			t.Errorf("字段级: %+v", c)
		}
	}
	if kinds[ExprFormula].Self["name"].MaxLength != 100 {
		t.Error("maxLength 作为成本上界")
	}
}

func TestStep6Errors(t *testing.T) {
	base := m1App + celObject
	cases := []struct {
		old, new, code, path, msg string
	}{
		{`"self.amount * 2.0"`, `"ERR"`, CodeExpr, "/spec/schema/properties/total/x-zeokeel-formula", "ERR"},
		{`rows: [{filter: "self.stage == 'a'"}]`, `rows: [{filter: "self.name.matches('a')"}]`, CodeExpr, "/spec/permissions/0/rows/0/filter", "可翻译"},
		{`message: 不能改金额}`, `message: 不能改金额, when: create}`, CodeExprCombo, "/spec/schema/x-zeokeel-validations/0", "永远不会执行"},
		{`"!oldSelf.hasValue() || true"`, `"true"`, CodeExprCombo, "/spec/schema/x-zeokeel-validations/1/optionalOldSelf", "oldSelf"},
		{"      actions: [read]\n      rows", "      actions: [read]\n      when: \"true\"\n      rows", CodeExpr, "/spec/permissions/0/when", "read"},
		{`"self.amount > 1.0"`, `"` + strings.Repeat("a", 2049) + `"`, CodeExpr, "/spec/steps/0/when", "2048"},
	}
	for _, c := range cases {
		r := validate(t, replace(base, c.old, c.new), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 6, c.code, c.path, c.msg)
	}
}

func TestStep6NoChecker(t *testing.T) {
	r := validate(t, m1App+celObject, Options{Features: FeaturesAll})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	expectDiag(t, r, 6, CodeExprUnchecked, "", "ExprChecker")
	if len(r.Diagnostics.Warnings()) != 1 {
		t.Fatalf("只给一条警告：%v", r.Diagnostics)
	}
	// 没有表达式时不警告
	r = validate(t, m1App, Options{})
	if len(r.Diagnostics) != 0 {
		t.Fatal(r.Diagnostics.Error())
	}
}

func TestStep6CapabilityApprovalNoSelf(t *testing.T) {
	src := fullApp() + extraKinds
	src = replace(src, "  steps: [{name: a, title: 管理员, assignees: [{role: sales}]}]", "  steps: [{name: a, title: 管理员, when: \"self.x\", assignees: [{role: sales}]}]")
	var calls []ExprRequest
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{calls: &calls}})
	expectDiag(t, r, 6, CodeExpr, "/spec/steps/0/when", "self")
}

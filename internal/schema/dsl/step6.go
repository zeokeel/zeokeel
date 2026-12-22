package dsl

import (
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// sysColumnCEL 是系统列在 CEL 中的类型（_calc_rev 不对 DSL 可见）。
// bounded: 只读常量表，初始化后不再写入。
var sysColumnCEL = map[string]string{"id": "string", "created_at": "timestamp", "created_by": "string",
	"updated_at": "timestamp", "updated_by": "string", "owner_id": "string", "row_version": "int",
	"deleted_at": "timestamp", "deleted_by": "string"}

// CELField 返回字段在 CEL 环境中的类型与成本上界。
func CELField(s *Schema) Field {
	lt, _ := s.LogicalType()
	f := Field{Type: LogicalTypes[lt].CELType, Logical: string(lt)}
	if f.Type == "" {
		f.Type = "dyn"
	}
	if s.MaxLength != nil {
		f.MaxLength = *s.MaxLength
	}
	if s.MaxItems != nil {
		f.MaxItems = *s.MaxItems
	}
	return f
}

// RecordFields 返回记录在 CEL 中的字段类型：系统列 + 全部字段。
func RecordFields(o *Object) map[string]Field {
	out := map[string]Field{}
	for _, c := range naming.SystemColumns {
		if t, ok := sysColumnCEL[c]; ok {
			out[c] = Field{Type: t}
		}
	}
	for _, p := range o.Spec.Schema.Properties {
		out[p.Name] = CELField(p.Schema)
	}
	return out
}

// paramFields 返回参数 Schema 的字段类型。
func paramFields(s *Schema) map[string]Field {
	if s == nil {
		return nil
	}
	out := map[string]Field{}
	for _, p := range s.Properties {
		out[p.Name] = CELField(p.Schema)
	}
	return out
}

// step6：CEL 表达式（第 5.16 节第 6 步），含 Workflow 中的 ${ … } 表达式。
func (v *validator) step6() {
	v.step = 6
	a := v.app
	n := 0
	check := func(d *Document, ptr string, req ExprRequest) (ExprInfo, bool) {
		n++
		if len(req.Expr) > MaxExprLength {
			v.errorf(CodeExpr, d, ptr, "表达式长度 %d 超过 2048 字符", len(req.Expr))
			return ExprInfo{}, false
		}
		if v.opts.Expr == nil {
			return ExprInfo{}, false
		}
		info, err := v.opts.Expr.CheckExpr(req)
		if err != nil {
			v.errorf(CodeExpr, d, ptr, "CEL 表达式错误：%v", err)
			return ExprInfo{}, false
		}
		return info, true
	}
	// 未注入 ExprChecker 时要统计跳过的表达式个数（全局警告），不走缓存。
	each := func(d *Document, name string, fn func()) {
		if v.opts.Expr == nil {
			fn()
			return
		}
		v.each(d, name, "", fn)
	}
	for _, o := range a.Objects {
		d := v.doc(o)
		each(d, "s6.object", func() { v.objectExprs(d, o, check) })
	}
	for _, r := range a.Roles {
		d := v.doc(r)
		each(d, "s6.role", func() { n += v.roleExprs(d, r, check) })
	}
	for _, ap := range a.Approvals {
		d := v.doc(ap)
		each(d, "s6.approval", func() { v.approvalExprs(d, ap, check) })
	}
	for _, f := range a.Forms {
		d := v.doc(f)
		each(d, "s6.form", func() { v.formExprs(d, f, check) })
	}
	v.checkDocumentExprs(check)
	for _, w := range a.Workflows {
		d := v.doc(w)
		each(d, "s6.workflow", func() { v.workflowExprs(d, w, check) })
	}
	v.checkIntegrationExprs(check) // 入站接口与公开表单（validate_integration.go）
	v.checkComputed(check)         // 多来源仪表盘部件的计算列（validate_views_m4.go）
	v.checkSLAExprs(check)         // 对象服务时限（validate_sla.go）
	if n > 0 && v.opts.Expr == nil {
		v.warnf(CodeExprUnchecked, nil, "", "未注入 ExprChecker，跳过了 %d 个 CEL 表达式的编译与类型检查", n)
	}
}

type exprCheck = func(d *Document, ptr string, req ExprRequest) (ExprInfo, bool)

var recVars = []string{"self", "user", "now"}

func (v *validator) objectExprs(d *Document, o *Object, check exprCheck) {
	a := v.app
	{
		self := RecordFields(o)
		cross := v.crossOf(o)
		// 校验规则可用 ref、parent（明细中）、children（单据中），第 5.15.1 节表
		crossCheck := func(d *Document, ptr string, req ExprRequest) (ExprInfo, bool) {
			return check(d, ptr, cross.withCross(req, true))
		}
		root := "/spec/schema"
		v.checkRules(d, root+"/x-zeokeel-validations", o.Spec.Schema.XValidations, self, nil, crossCheck)
		for _, p := range o.Spec.Schema.Properties {
			fp := root + "/properties/" + escapePtr(p.Name)
			f := p.Schema
			cf := CELField(f)
			v.checkRules(d, fp+"/x-zeokeel-validations", f.XValidations, nil, &cf, crossCheck)
			if f.XFormula != "" {
				check(d, fp+"/x-zeokeel-formula", ExprRequest{Expr: f.XFormula, Kind: ExprFormula, Result: CELField(f).Type,
					Vars: recVars, Self: self})
			}
			if ru := f.XRollup; ru != nil && ru.Filter != "" {
				var child map[string]Field
				if rel, ok := o.Spec.Relations[ru.Relation]; ok {
					if co := a.Object(rel.Object); co != nil {
						child = RecordFields(co)
					}
				}
				check(d, fp+"/x-zeokeel-rollup/filter", ExprRequest{Expr: ru.Filter, Kind: ExprRollupFilter, Result: "bool",
					Translatable: true, Vars: []string{"child"}, Child: child})
			}
		}
		if sm := o.Spec.StateMachine; sm != nil {
			for i, t := range sm.Transitions {
				tp := fmt.Sprintf("/spec/stateMachine/transitions/%d", i)
				vars := []string{"self", "user", "now", "input"}
				in := paramFields(t.Input)
				if t.Guard != "" {
					crossCheck(d, tp+"/guard", ExprRequest{Expr: t.Guard, Kind: ExprGuard, Result: "bool", Vars: vars, Self: self, Input: in})
				}
				if t.Approval != nil && t.Approval.When != "" {
					crossCheck(d, tp+"/approval/when", ExprRequest{Expr: t.Approval.When, Kind: ExprApprovalWhen, Result: "bool", Vars: vars, Self: self, Input: in})
				}
			}
		}
	}
}

// roleExprs 检查角色的行级 filter 与 when；返回在 check 之外直接编译的表达式个数（逐对象检查时）。
func (v *validator) roleExprs(d *Document, r *Role, check exprCheck) (n int) {
	a := v.app
	{
		for i, p := range r.Spec.Permissions {
			pp := fmt.Sprintf("/spec/permissions/%d", i)
			var self map[string]Field
			if objs := p.Objects; len(objs) == 1 && objs[0] != "*" {
				if o := a.Object(objs[0]); o != nil {
					self = RecordFields(o)
				}
			}
			targets := v.objectsOf(p.Objects)
			for j, row := range p.Rows {
				if row.Filter == "" {
					continue
				}
				fp := fmt.Sprintf("%s/rows/%d/filter", pp, j)
				// 行级 filter 对每个目标对象分别翻译为 SQL（第 8.6 节）：逐个对象检查，任一不可翻译即报错。
				for _, o := range targets {
					req := ExprRequest{Expr: row.Filter, Kind: ExprRowFilter, Result: "bool", Translatable: true, Vars: recVars, Self: RecordFields(o)}
					if len(targets) == 1 {
						check(d, fp, req)
						continue
					}
					n++
					if v.opts.Expr == nil || len(req.Expr) > MaxExprLength {
						check(d, fp, req)
						continue
					}
					if _, err := v.opts.Expr.CheckExpr(req); err != nil {
						v.errorf(CodeExpr, d, fp, "CEL 表达式错误（对象 %s）：%v", o.Metadata.Name, err)
					}
				}
			}
			if p.When != "" {
				if contains(p.Actions, "read") || contains(p.Actions, "*") {
					v.errorf(CodeExpr, d, pp+"/when", "不能对 read 动作设置 when（读权限必须能翻译成 SQL，第 8.7 节）")
				}
				// 与行级 filter 相同：作用于多个对象时逐个对象检查（第 8.7 节：when 对每个目标对象编译）。
				wvars := []string{"self", "user", "now", "input"}
				if len(targets) <= 1 {
					var cross *crossFields
					if self != nil && len(targets) == 1 {
						cross = v.crossOf(targets[0])
					}
					check(d, pp+"/when", cross.withCross(ExprRequest{Expr: p.When, Kind: ExprPermissionWhen, Result: "bool", Vars: wvars, Self: self}, true))
				} else {
					for _, o := range targets {
						req := v.crossOf(o).withCross(ExprRequest{Expr: p.When, Kind: ExprPermissionWhen, Result: "bool", Vars: wvars, Self: RecordFields(o)}, true)
						n++
						if v.opts.Expr == nil || len(req.Expr) > MaxExprLength {
							check(d, pp+"/when", req)
							continue
						}
						if _, err := v.opts.Expr.CheckExpr(req); err != nil {
							v.errorf(CodeExpr, d, pp+"/when", "CEL 表达式错误（对象 %s）：%v", o.Metadata.Name, err)
						}
					}
				}
			}
		}
	}
	return n
}

func (v *validator) approvalExprs(d *Document, ap *Approval, check exprCheck) {
	a := v.app
	{
		vars := []string{"user", "now"}
		var self map[string]Field
		var cross *crossFields
		if o := a.Object(ap.Spec.Object); o != nil && !strings.HasPrefix(ap.Metadata.Name, naming.CapabilityApprovalPrefix) {
			vars = recVars
			self = RecordFields(o)
			cross = v.crossOf(o)
		}
		check := func(d *Document, ptr string, req ExprRequest) (ExprInfo, bool) {
			return check(d, ptr, cross.withCross(req, true))
		}
		for i, s := range ap.Spec.Steps {
			sp := fmt.Sprintf("/spec/steps/%d", i)
			if s.When != "" {
				check(d, sp+"/when", ExprRequest{Expr: s.When, Kind: ExprStepWhen, Result: "bool", Vars: vars, Self: self})
			}
			checkList := func(ptr string, list []Assignee) {
				for j, as := range list {
					ap := fmt.Sprintf("%s/%d", ptr, j)
					for key, e := range map[string]string{"managerOf": as.ManagerOf, "departmentLeaderOf": as.DepartmentLeaderOf} {
						if e != "" {
							check(d, ap+"/"+key, ExprRequest{Expr: e, Kind: ExprAssigneeUser, Result: "string", Vars: vars, Self: self})
						}
					}
					if as.Expr != "" {
						check(d, ap+"/expr", ExprRequest{Expr: as.Expr, Kind: ExprAssigneeList, Result: "list(string)", Vars: vars, Self: self})
					}
					for _, e := range assigneeOrgExprs(as) {
						req := ExprRequest{Expr: e.expr, Kind: e.kind, Result: e.result, Vars: vars, Self: self}
						check(d, ap+"/"+e.ptr, req)
					}
				}
			}
			checkList(sp+"/assignees", s.Assignees)
			checkList(sp+"/cc", s.CC)
			for k, b := range s.Parallel {
				bp := fmt.Sprintf("%s/parallel/%d", sp, k)
				if b.When != "" {
					check(d, bp+"/when", ExprRequest{Expr: b.When, Kind: ExprStepWhen, Result: "bool", Vars: vars, Self: self})
				}
				checkList(bp+"/assignees", b.Assignees)
			}
		}
	}
}

func (v *validator) formExprs(d *Document, f *Form, check exprCheck) {
	a := v.app
	{
		var self map[string]Field
		if o := a.Object(f.Spec.Object); o != nil {
			self = RecordFields(o)
		}
		var walk func(ptr string, e *UIElement)
		var cond func(ptr string, c *UICondition)
		cond = func(ptr string, c *UICondition) {
			if c.Type == "x-zeokeel-cel" && c.Expression != "" {
				check(d, ptr+"/expression", ExprRequest{Expr: c.Expression, Kind: ExprFormCondition, Result: "bool",
					Vars: []string{"self", "user"}, Self: self})
			}
			for i := range c.Conditions {
				cond(fmt.Sprintf("%s/conditions/%d", ptr, i), &c.Conditions[i])
			}
		}
		walk = func(ptr string, e *UIElement) {
			if e.Rule != nil {
				cond(ptr+"/rule/condition", &e.Rule.Condition)
			}
			for i := range e.Elements {
				walk(fmt.Sprintf("%s/elements/%d", ptr, i), &e.Elements[i])
			}
		}
		walk("/spec/uischema", &f.Spec.UISchema)
	}
}

func (v *validator) workflowExprs(d *Document, w *Workflow, check exprCheck) {
	{
		spec, _ := lookup(d.Value, "/spec").(map[string]any)
		if spec == nil || w.Spec.Evaluate == nil || w.Spec.Evaluate.Language != "cel" {
			return
		}
		bools := workflowBoolExprs(spec)
		hasEvent := eventTriggered(spec)
		scope := v.triggerScope(spec)
		walkStrings(spec, "/spec", func(ptr, s string) {
			src, ok := workflowExpr(s)
			if !ok {
				return
			}
			res := "dyn"
			if bools[ptr] {
				res = "bool"
			}
			info, ok := check(d, ptr, ExprRequest{Expr: src, Kind: ExprWorkflow, Result: res, Vars: workflowVars})
			if ok && !hasEvent && contains(info.Vars, "event") {
				v.errorf(CodeExpr, d, ptr, "流程不是事件触发（没有 schedule.on），表达式中不存在变量 event（第 5.7 节）")
			}
			if ok && hasEvent {
				v.checkEventPaths(d, ptr, scope, info.Paths)
			}
		})
	}
}

// checkRules 检查 x-zeokeel-validations；self 为 nil 时为字段级规则，field 为该字段在 CEL 中的类型与上界。
func (v *validator) checkRules(d *Document, ptr string, rules []ValidationRule, self map[string]Field, field *Field,
	check func(*Document, string, ExprRequest) (ExprInfo, bool)) {
	var selfType, selfLogical string
	var maxLen, maxItems int
	if field != nil {
		selfType, selfLogical, maxLen, maxItems = field.Type, field.Logical, field.MaxLength, field.MaxItems
	}
	for i, r := range rules {
		rp := fmt.Sprintf("%s/%d", ptr, i)
		opt := r.OptionalOldSelf != nil && *r.OptionalOldSelf
		info, ok := check(d, rp+"/rule", ExprRequest{Expr: r.Rule, Kind: ExprValidation, Result: "bool",
			Vars: []string{"self", "oldSelf", "user", "now"}, Self: self, SelfType: selfType, SelfLogical: selfLogical,
			SelfMaxLength: maxLen, SelfMaxItems: maxItems, OptionalOldSelf: opt})
		if r.MessageExpression != "" {
			check(d, rp+"/messageExpression", ExprRequest{Expr: r.MessageExpression, Kind: ExprMessageExpression, Result: "string",
				Vars: []string{"self", "oldSelf", "user", "now"}, Self: self, SelfType: selfType, SelfLogical: selfLogical,
				SelfMaxLength: maxLen, SelfMaxItems: maxItems, OptionalOldSelf: opt})
		}
		if !ok {
			continue
		}
		usesOld := contains(info.Vars, "oldSelf")
		switch {
		case opt && !usesOld:
			v.errorf(CodeExprCombo, d, rp+"/optionalOldSelf", "规则未引用 oldSelf，不能设置 optionalOldSelf")
		case usesOld && !opt && r.When == "create":
			v.errorf(CodeExprCombo, d, rp, "引用 oldSelf 且未设置 optionalOldSelf 的规则新建时不执行，when: create 时永远不会执行")
		}
	}
}

// orgExpr 是组织审批人中的一个 CEL（ADR-072）。
type orgExpr struct {
	ptr, expr, result string
	kind              ExprKind
}

// assigneeOrgExprs 返回组织审批人的表达式：of 为用户（string），department 为部门（string），untilLevel 非整数时为 int。
func assigneeOrgExprs(as Assignee) []orgExpr {
	var out []orgExpr
	add := func(ptr, e string, kind ExprKind, result string) {
		if e != "" {
			out = append(out, orgExpr{ptr: ptr, expr: e, result: result, kind: kind})
		}
	}
	level := func(ptr string, x LevelExpr) {
		if x != "" && !x.IsLiteral() {
			add(ptr, string(x), ExprChainLevel, "int")
		}
	}
	if c := as.ManagerChain; c != nil {
		add("managerChain/of", c.Of, ExprAssigneeUser, "string")
		level("managerChain/untilLevel", c.UntilLevel)
	}
	if c := as.LeaderChain; c != nil {
		add("leaderChain/department", c.Department, ExprAssigneeDept, "string")
		level("leaderChain/untilLevel", c.UntilLevel)
	}
	if c := as.DepartmentLeader; c != nil {
		add("departmentLeader/department", c.Department, ExprAssigneeDept, "string")
	}
	if c := as.Position; c != nil {
		add("position/department", c.Department, ExprAssigneeDept, "string")
	}
	if c := as.RoleInDepartment; c != nil {
		add("roleInDepartment/department", c.Department, ExprAssigneeDept, "string")
	}
	return out
}

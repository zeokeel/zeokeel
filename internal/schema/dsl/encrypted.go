package dsl

import (
	"fmt"
	"slices"
	"strconv"
)

// 敏感字段加密（x-zeokeel-encrypted，第 5.5.10 节）的校验。
// 已有字段开启 / 关闭加密、修改加密字段的类型在迁移计划的差异计算中拒绝（需要与当前版本比较）。

// encryptableTypes 是允许加密的逻辑类型。
var encryptableTypes = []LogicalType{TypeText, TypeLongtext, TypeEmail, TypePhone, TypeURL}

// checkEncrypted 执行第 3 步的字段级规则。
func (v *validator) checkEncrypted(d *Document, fp string, s *Schema, lt LogicalType) {
	if !s.IsEncrypted() {
		return
	}
	p := fp + "/x-zeokeel-encrypted"
	if v.unsupported(FeatureEncrypted, d, p) {
		return
	}
	if !s.IsSensitive() {
		v.errorf(CodeFieldType, d, p, "x-zeokeel-encrypted 必须与 x-zeokeel-sensitive: true 同时使用")
	}
	if !slices.Contains(encryptableTypes, lt) {
		v.errorf(CodeFieldType, d, p, "x-zeokeel-encrypted 只能用于 text、longtext、email、phone、url，不能用于 %s", lt)
	}
	if s.XFormula != "" || s.XRollup != nil || s.XAutonumber != nil {
		v.errorf(CodeFieldType, d, p, "计算字段（公式、汇总、自动编号）不能加密")
	}
	if s.Default != nil {
		v.errorf(CodeFieldType, d, fp+"/default", "加密字段不能有 default")
	}
}

func encryptedField(o *Object, name string) bool {
	f := o.Field(name)
	return f != nil && f.IsEncrypted()
}

// checkEncryptedRefs 执行第 5 步：加密字段不能出现在 titleField、索引、全文检索、bi.includeSensitive、
// 状态机字段中；汇总的 field 与 filter 不能引用子对象的加密字段（汇总在 SQL 中计算）。
func (v *validator) checkEncryptedRefs(o *Object) {
	d := v.doc(o)
	sp := o.Spec
	bad := func(ptr, name, use string) {
		v.refErr(d, ptr, "加密字段 %s 不能用于%s（第 5.5.10 节）", name, use)
	}
	if encryptedField(o, sp.TitleField) {
		bad("/spec/titleField", sp.TitleField, " titleField")
	}
	for i, ix := range sp.Indexes {
		for j, n := range ix.Fields {
			if encryptedField(o, n) {
				bad(fmt.Sprintf("/spec/indexes/%d/fields/%d", i, j), n, "索引（等值查询自动使用盲索引）")
			}
		}
	}
	if sp.Search != nil {
		for i, n := range sp.Search.Fields {
			if encryptedField(o, n) {
				bad("/spec/search/fields/"+strconv.Itoa(i), n, "全文检索")
			}
		}
	}
	if sp.BI != nil {
		for i, n := range sp.BI.IncludeSensitive {
			if encryptedField(o, n) {
				bad("/spec/bi/includeSensitive/"+strconv.Itoa(i), n, " BI 视图")
			}
		}
	}
	if sm := sp.StateMachine; sm != nil {
		if encryptedField(o, sm.Field) {
			bad("/spec/stateMachine/field", sm.Field, "状态机")
		}
		for i, tr := range sm.Transitions {
			if tr.Approval != nil {
				v.encryptedInApproval(d, o, fmt.Sprintf("/spec/stateMachine/transitions/%d/approval/when", i), tr.Approval.When)
			}
		}
	}
	if sp.Schema == nil {
		return
	}
	for _, p := range sp.Schema.Properties {
		ru := p.Schema.XRollup
		if ru == nil {
			continue
		}
		rel, ok := sp.Relations[ru.Relation]
		if !ok {
			continue
		}
		child := v.app.Object(rel.Object)
		if child == nil {
			continue
		}
		fp := "/spec/schema/properties/" + escapePtr(p.Name) + "/x-zeokeel-rollup"
		if ru.Field != "" && encryptedField(child, ru.Field) {
			bad(fp+"/field", rel.Object+"."+ru.Field, "汇总")
		}
		for _, n := range exprRefs(ru.Filter, reChild) {
			if encryptedField(child, n) {
				bad(fp+"/filter", rel.Object+"."+n, "汇总过滤")
				break
			}
		}
	}
}

// checkEncryptedRoleRefs 拒绝在 Role 的行过滤（翻译为 SQL 与 RLS）中引用加密字段。
func (v *validator) checkEncryptedRoleRefs(r *Role) {
	d := v.doc(r)
	for i, pm := range r.Spec.Permissions {
		var objs []*Object
		if slices.Contains(pm.Objects, "*") {
			objs = v.app.Objects
		} else {
			for _, n := range pm.Objects {
				if o := v.app.Object(n); o != nil {
					objs = append(objs, o)
				}
			}
		}
		for j, row := range pm.Rows {
			if row.Filter == "" {
				continue
			}
			for _, n := range exprRefs(row.Filter, reSelfField) {
				if slices.ContainsFunc(objs, func(o *Object) bool { return encryptedField(o, n) }) {
					v.refErr(d, fmt.Sprintf("/spec/permissions/%d/rows/%d/filter", i, j), "行过滤不能引用加密字段 %s（第 5.5.10 节）", n)
					break
				}
			}
		}
	}
}

// encryptedInApproval 拒绝审批条件引用加密字段：审批实例保存的记录快照中加密字段为 "***"，条件会得到错误的结果。
func (v *validator) encryptedInApproval(d *Document, o *Object, ptr, expr string) {
	for _, n := range exprRefs(expr, reSelfField) {
		if encryptedField(o, n) {
			v.refErr(d, ptr, "审批条件不能引用加密字段 %s：审批保存的记录快照中加密字段为 \"***\"（第 5.5.10 节）", n)
			return
		}
	}
}

// checkEncryptedApprovalRefs 检查 Approval 步骤的 when 与审批人表达式（managerOf、departmentLeaderOf、expr）。
func (v *validator) checkEncryptedApprovalRefs(ap *Approval) {
	o := v.app.Object(ap.Spec.Object)
	if o == nil {
		return
	}
	d := v.doc(ap)
	for i, st := range ap.Spec.Steps {
		p := fmt.Sprintf("/spec/steps/%d", i)
		v.encryptedInApproval(d, o, p+"/when", st.When)
		for j, as := range st.Assignees {
			ap := fmt.Sprintf("%s/assignees/%d/", p, j)
			v.encryptedInApproval(d, o, ap+"managerOf", as.ManagerOf)
			v.encryptedInApproval(d, o, ap+"departmentLeaderOf", as.DepartmentLeaderOf)
			v.encryptedInApproval(d, o, ap+"expr", as.Expr)
			for _, e := range assigneeOrgExprs(as) {
				v.encryptedInApproval(d, o, ap+e.ptr, e.expr)
			}
		}
	}
}

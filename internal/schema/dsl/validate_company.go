package dsl

import "fmt"

// 组织内多公司（ADR-095）：Object.spec.company 与 rows.scope: company 的引用校验（第 5 步）。

// checkCompanyRefs 校验 spec.company.field 是本对象的 department 字段。
func (v *validator) checkCompanyRefs(o *Object) {
	c := o.Spec.Company
	if c == nil {
		return
	}
	lt := LogicalType("")
	if f := o.Field(c.Field); f != nil {
		lt, _ = f.LogicalType()
	}
	if lt != TypeDepartment {
		v.refErr(v.doc(o), "/spec/company/field", "spec.company.field %q 必须是本对象的 department 字段", c.Field)
	}
}

// checkRoleCompanyRefs 校验 scope: company：不能给出 field（字段取对象的 spec.company）；明确列出的对象必须声明
// spec.company；objects 为 "*" 时至少一个对象声明 company（未声明的对象该项不授予任何记录）。
func (v *validator) checkRoleCompanyRefs(r *Role) {
	d := v.doc(r)
	for i, p := range r.Spec.Permissions {
		for j, row := range p.Rows {
			if row.Scope != "company" {
				continue
			}
			rp := fmt.Sprintf("/spec/permissions/%d/rows/%d", i, j)
			if row.Field != "" {
				// 第 3 步已报告（只有 field / departmentField 才能给出 field）
				continue
			}
			objs := v.objectsOf(p.Objects)
			if contains(p.Objects, "*") {
				any := false
				for _, o := range objs {
					any = any || o.Spec.Company != nil
				}
				if !any {
					v.refErr(d, rp+"/scope", "scope: company 要求对象声明 spec.company，但没有任何对象声明")
				}
				continue
			}
			for _, o := range objs {
				if o.Spec.Company == nil {
					v.refErr(d, rp+"/scope", "scope: company 要求对象 %s 声明 spec.company", o.Metadata.Name)
				}
			}
		}
	}
}

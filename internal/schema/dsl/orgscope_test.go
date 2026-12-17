package dsl

import "testing"

// M3（ADR-071、077）：scope: departmentField 的字段须是 department 字段，includeChildren 只能用于 departmentField；
// scopedByDepartment 为 Role 的开关；两者在 M1–M4 功能集合中未支持。
func TestRoleDepartmentField(t *testing.T) {
	deptField := "      stage: {type: string, title: 阶段, enum: [lead, won, lost], x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E419}\n" +
		"      cost_dept: {type: string, format: uuid, title: 费用部门, x-zeokeel-type: department, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4A1}\n"
	base := replace(fullApp(), "      stage: {type: string, title: 阶段, enum: [lead, won, lost], x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E419}\n", deptField)
	base = replace(base, "  permissions:\n    - objects: [customer, opportunity]", "  scopedByDepartment: true\n  permissions:\n    - objects: [opportunity]")
	ok := replace(base, "        - scope: owner", "        - {scope: departmentField, field: cost_dept, includeChildren: true}")
	r := validate(t, ok, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	if !r.App.Role("sales").Spec.ScopedByDepartment || !r.App.Role("sales").Spec.Permissions[0].Rows[0].IncludeChildren {
		t.Fatalf("%+v", r.App.Role("sales").Spec)
	}
	r = validate(t, replace(base, "        - scope: owner", "        - {scope: departmentField, field: sales}"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeReference, "/spec/permissions/0/rows/0/field", "department")
	r = validate(t, replace(base, "        - scope: owner", "        - {scope: departmentField}"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeSemantic, "/spec/permissions/0/rows/0", "field")
	r = validate(t, replace(base, "        - scope: owner", "        - {scope: owner, includeChildren: true}"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeSemantic, "/spec/permissions/0/rows/0/includeChildren", "departmentField")
	// 早期里程碑未支持
	r = validate(t, ok, Options{Features: FeaturesM4, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeUnsupported, "/spec/permissions/0/rows/0/scope", "M5")
	expectDiag(t, r, 3, CodeUnsupported, "/spec/scopedByDepartment", "M5")
}

package dsl

import "testing"

// 组织内多公司（ADR-095）：Object.spec.company 指向 department 字段；rows.scope: company 要求对象声明 company，
// includeSubsidiaries 只能用于 scope: company；早期里程碑未支持。
func TestObjectCompany(t *testing.T) {
	stage := "      stage: {type: string, title: 阶段, enum: [lead, won, lost], x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E419}\n"
	withField := replace(fullApp(), stage, stage+
		"      corp: {type: string, format: uuid, title: 签约主体, x-zeokeel-type: department, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4A2}\n")
	declared := replace(withField, "spec:\n  titleField: name\n  schema:\n    type: object\n    required: [name, customer]",
		"spec:\n  titleField: name\n  company: {field: corp, default: primary}\n  schema:\n    type: object\n    required: [name, customer]")
	base := replace(declared, "  permissions:\n    - objects: [customer, opportunity]", "  permissions:\n    - objects: [opportunity]")
	ok := replace(base, "        - scope: owner", "        - {scope: company, includeSubsidiaries: false}")
	r := validate(t, ok, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	o := r.App.Object("opportunity")
	if o.Spec.Company == nil || o.Spec.Company.Field != "corp" || o.Spec.Company.Default != "primary" {
		t.Fatalf("%+v", o.Spec.Company)
	}
	if row := r.App.Role("sales").Spec.Permissions[0].Rows[0]; row.Scope != "company" || row.IncludeSubsidiaries == nil || *row.IncludeSubsidiaries {
		t.Fatalf("%+v", row)
	}
	// default: none 合法
	if r := validate(t, replace(ok, "default: primary", "default: none"), Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}

	// company.field 必须是 department 字段
	r = validate(t, replace(ok, "company: {field: corp", "company: {field: sales"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeReference, "/spec/company/field", "department")
	r = validate(t, replace(ok, "company: {field: corp", "company: {field: nope"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeReference, "/spec/company/field", "department")

	// rows.scope: company 要求对象声明 company
	noDecl := replace(replace(withField, "  permissions:\n    - objects: [customer, opportunity]", "  permissions:\n    - objects: [opportunity]"),
		"        - scope: owner", "        - scope: company")
	r = validate(t, noDecl, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeReference, "/spec/permissions/0/rows/0/scope", "company")
	// scope: company 不能给出 field；includeSubsidiaries 只能用于 company
	r = validate(t, replace(ok, "{scope: company, includeSubsidiaries: false}", "{scope: company, field: corp}"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeSemantic, "/spec/permissions/0/rows/0/field", "field")
	r = validate(t, replace(ok, "{scope: company, includeSubsidiaries: false}", "{scope: owner, includeSubsidiaries: true}"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeSemantic, "/spec/permissions/0/rows/0/includeSubsidiaries", "company")

	// 早期里程碑未支持
	r = validate(t, ok, Options{Features: FeaturesM4, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeUnsupported, "/spec/permissions/0/rows/0/scope", "M5")
	expectDiag(t, r, 3, CodeUnsupported, "/spec/company", "M5")
}

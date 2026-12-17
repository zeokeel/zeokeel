package dsl

import "testing"

// 加密字段（x-zeokeel-encrypted，第 5.5.10 节）的校验规则。

const encWon = `{type: string, title: x, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}`

func TestEncryptedFieldValid(t *testing.T) {
	for _, def := range []string{
		encWon,
		`{type: string, title: x, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}`,
		`{type: string, title: x, x-zeokeel-type: longtext, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}`,
		`{type: string, format: email, title: x, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}`,
		`{type: string, format: uri, title: x, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}`,
		`{type: string, title: x, x-zeokeel-sensitive: true, x-zeokeel-encrypted: false}`,
	} {
		r := validate(t, withField(def), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		if r.Diagnostics.HasErrors() {
			t.Errorf("%s 应通过：\n%s", def, r.Diagnostics.Error())
		}
	}
	r := validate(t, withField(encWon), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if f := r.App.Object("opportunity").Field("won"); f == nil || !f.IsEncrypted() {
		t.Fatal("IsEncrypted 应为 true")
	}
}

func TestEncryptedFieldRules(t *testing.T) {
	bad := []struct{ def, path, msg string }{
		{`{type: string, title: x, x-zeokeel-encrypted: true}`, wonPath + "/x-zeokeel-encrypted", "x-zeokeel-sensitive"},
		{`{type: integer, title: x, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}`, wonPath + "/x-zeokeel-encrypted", "只能用于"},
		{`{type: string, title: x, x-zeokeel-type: richtext, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}`, wonPath + "/x-zeokeel-encrypted", "只能用于"},
		{`{type: string, title: x, default: a, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}`, wonPath + "/default", "default"},
		{`{type: string, title: x, readOnly: true, x-zeokeel-formula: "self.name", x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}`, wonPath + "/x-zeokeel-encrypted", "计算字段"},
	}
	for _, c := range bad {
		r := validate(t, withField(c.def), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 3, CodeFieldType, c.path, c.msg)
	}
}

func TestEncryptedUnsupportedBeforeM5(t *testing.T) {
	for _, f := range []*Features{FeaturesM1, FeaturesM2, FeaturesM3, FeaturesM4} {
		r := validate(t, withField(encWon), Options{Features: f, Expr: fakeExpr{}})
		expectDiag(t, r, 3, CodeUnsupported, wonPath+"/x-zeokeel-encrypted", "尚未支持")
	}
}

func TestEncryptedFieldReferences(t *testing.T) {
	src := withField(encWon)
	cases := []struct{ src, path, msg string }{
		{replace(src, "  titleField: name\n  schema:\n    type: object\n    required: [name, customer]", "  titleField: won\n  schema:\n    type: object\n    required: [name, customer]"),
			"/spec/titleField", "加密字段"},
		{replace(src, "{id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E421, fields: [name], unique: true}", "{id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E421, fields: [won], unique: true}"),
			"/spec/indexes/1/fields/0", "加密字段"},
		{replace(src, "  indexes:\n", "  search: {fields: [name, won]}\n  indexes:\n"), "/spec/search/fields/1", "加密字段"},
		{replace(src, "  indexes:\n", "  bi: {includeSensitive: [won]}\n  indexes:\n"), "/spec/bi/includeSensitive/0", "加密字段"},
		{replace(src, "        - scope: owner", "        - filter: \"self.won == 'x'\""), "/spec/permissions/0/rows/0/filter", "加密字段"},
	}
	for _, c := range cases {
		r := validate(t, c.src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 5, CodeReference, c.path, c.msg)
	}
}

func TestEncryptedRollupReferences(t *testing.T) {
	// customer 汇总 opportunity：filter 与 field 都不能引用加密字段。
	src := replace(withField(encWon), "  titleField: name\n  schema:\n    $schema", "  titleField: name\n  relations:\n    opps: {object: opportunity, field: customer}\n  schema:\n    $schema")
	src = replace(src, "        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E403\n",
		"        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E403\n      n_opps: {type: integer, title: 数量, readOnly: true, x-zeokeel-rollup: {relation: opps, aggregate: count, filter: \"child.won == 'x'\"}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E404}\n      max_won: {type: string, title: 最大, readOnly: true, x-zeokeel-rollup: {relation: opps, aggregate: max, field: won}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E405}\n")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeReference, "/spec/schema/properties/n_opps/x-zeokeel-rollup/filter", "加密字段")
	expectDiag(t, r, 5, CodeReference, "/spec/schema/properties/max_won/x-zeokeel-rollup/field", "加密字段")
}

// 审批条件（流转 approval.when、Approval 步骤 when 与审批人表达式）不能引用加密字段：
// 审批实例保存的记录快照中加密字段为 "***"，条件会得到错误的结果（第 5.5.10 节）。
func TestEncryptedApprovalConditions(t *testing.T) {
	src := replace(fullApp(), "      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}", "      won: "+encWon)
	opts := Options{Features: FeaturesAll, Expr: fakeExpr{}}
	if r := validate(t, src, opts); !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	cases := []struct{ old, new, path string }{
		{"approval: {name: big_deal}", `approval: {name: big_deal, when: "self.won == 'x'"}`, "/spec/stateMachine/transitions/0/approval/when"},
		{"    - {name: d, title: 总监, assignees", `    - {name: d, title: 总监, when: "self.won != ''", assignees`, "/spec/steps/0/when"},
		{"assignees: [{role: sales}, {field: sales}]", `assignees: [{role: sales}, {expr: "self.won == 'x' ? [self.owner_id] : []"}]`, "/spec/steps/0/assignees/1/expr"},
		{"assignees: [{role: sales}, {field: sales}]", `assignees: [{role: sales}, {managerOf: "self.won"}]`, "/spec/steps/0/assignees/1/managerOf"},
	}
	for _, c := range cases {
		r := validate(t, replace(src, c.old, c.new), opts)
		expectDiag(t, r, 5, CodeReference, c.path, "审批")
	}
}

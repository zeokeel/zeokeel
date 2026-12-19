package dsl

import (
	"strings"
	"testing"
)

// field 把 opportunity 的 won 字段替换为给定的 YAML 流映射。
func withField(def string) string {
	return replace(m1App, "won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}", "won: "+def)
}

const wonPath = "/spec/schema/properties/won"

func TestStep3ForbiddenKeywords(t *testing.T) {
	cases := map[string]string{
		"$ref":                 `{type: string, title: x, $ref: "#/a"}`,
		"if":                   `{type: string, title: x, if: {}}`,
		"patternProperties":    `{type: object, title: x, patternProperties: {}}`,
		"additionalProperties": `{type: object, title: x, additionalProperties: true}`,
		"dependentSchemas":     `{type: object, title: x, dependentSchemas: {}}`,
		"$dynamicRef":          `{type: string, title: x, $dynamicRef: "#a"}`,
	}
	for kw, def := range cases {
		r := validate(t, withField(def), Options{})
		expectDiag(t, r, 3, CodeKeyword, wonPath+"/"+strings.ReplaceAll(kw, "/", "~1"), "禁止使用")
	}
	r := validate(t, withField(`{type: string, title: x, maxLenght: 3}`), Options{})
	expectDiag(t, r, 3, CodeKeyword, wonPath+"/maxLenght", "不允许的关键字")
	r = validate(t, withField(`{type: string, title: x, x-zeokeel-foo: 1}`), Options{})
	expectDiag(t, r, 3, CodeKeyword, wonPath+"/x-zeokeel-foo", "未知的扩展关键字")
	r = validate(t, replace(m1App, "    required: [name, customer]", "    required: [name, customer]\n    additionalProperties: false"), Options{})
	expectDiag(t, r, 3, CodeKeyword, "/spec/schema/additionalProperties", "由平台设置")
	r = validate(t, replace(m1App, "      oneOf:\n          - {const: A, title: 重点}", "      oneOf:\n          - {const: A, title: 重点, type: string}"), Options{})
	expectDiag(t, r, 3, CodeKeyword, "/spec/schema/properties/level/oneOf/0/type", "oneOf 的每一项只允许")
}

func TestStep3RootSchema(t *testing.T) {
	r := validate(t, replace(m1App, "    $schema: https://json-schema.org/draft/2020-12/schema\n", "    $schema: http://json-schema.org/draft-07/schema#\n"), Options{})
	expectDiag(t, r, 3, CodeEmbedded, "/spec/schema/$schema", "2020-12")
	r = validate(t, replace(m1App, "    required: [name, customer]", "    type: array\n    required: [name, customer]"), Options{})
	// 重复键 type 在第 1 步报错
	expectDiag(t, r, 1, CodeSyntax, "", "YAML 语法错误")
	r = validate(t, replace(m1App, "    required: [name]\n", "    required: [name, nope]\n"), Options{})
	expectDiag(t, r, 3, CodeEmbedded, "/spec/schema/required/1", "nope")
}

func TestStep3MetaSchema(t *testing.T) {
	r := validate(t, withField(`{type: string, title: x, maxLength: -1}`), Options{})
	expectDiag(t, r, 2, CodeStructure, wonPath+"/maxLength", "最小值")
	r = validate(t, withField(`{type: string, title: x, pattern: "("}`), Options{})
	expectDiag(t, r, 3, CodeEmbedded, wonPath+"/pattern", "正则")
	r = validate(t, withField(`{type: string, title: x, pattern: "(?=a)"}`), Options{})
	expectDiag(t, r, 3, CodeEmbedded, wonPath+"/pattern", "RE2")
	r = validate(t, withField(`{type: boolean, title: x, default: 3}`), Options{})
	expectDiag(t, r, 3, CodeEmbedded, wonPath+"/default", "默认值")
	r = validate(t, withField(`{type: string, format: date, title: x, default: "2026-13-01"}`), Options{})
	expectDiag(t, r, 3, CodeEmbedded, wonPath+"/default", "默认值")
}

func TestStep3FieldTypes(t *testing.T) {
	cases := []struct {
		def, path, msg string
	}{
		{`{type: string}`, wonPath, "title"},
		{`{title: x}`, wonPath, "type"},
		{`{type: string, format: uuid, title: x}`, wonPath, "x-zeokeel-type"},
		{`{type: array, title: x}`, wonPath, "x-zeokeel-type"},
		{`{type: string, title: x, x-zeokeel-type: nope}`, wonPath + "/x-zeokeel-type", "未知的逻辑类型"},
		{`{type: integer, title: x, x-zeokeel-type: money}`, wonPath + "/type", "money"},
		{`{type: string, title: x, x-zeokeel-type: user}`, wonPath + "/format", "uuid"},
		{`{type: string, title: x, x-zeokeel-type: text, enum: [a]}`, wonPath, "枚举"},
		{`{type: string, title: x, x-zeokeel-type: enum}`, wonPath, "oneOf"},
		{`{type: string, title: x, enum: [a, a]}`, wonPath + "/enum", "重复"},
		{`{type: string, title: x, oneOf: [{const: 1}]}`, wonPath + "/oneOf/0/const", "字符串"},
		{`{type: string, title: x, enum: [a], oneOf: [{const: a}]}`, wonPath, "只能"},
		{`{type: string, title: x, x-zeokeel-precision: 3}`, wonPath + "/x-zeokeel-precision", "decimal"},
		{`{type: string, title: x, x-zeokeel-type: money, x-zeokeel-precision: 4, x-zeokeel-scale: 5}`, wonPath + "/x-zeokeel-scale", "精度"},
		{`{type: string, title: x, x-zeokeel-ref: {object: customer}}`, wonPath + "/x-zeokeel-ref", "ref"},
		{`{type: string, format: uuid, title: x, x-zeokeel-type: ref}`, wonPath, "x-zeokeel-ref"},
		{`{type: string, title: x, x-zeokeel-db: {column: c}}`, wonPath + "/x-zeokeel-db/column", "禁止使用"},
		{`{type: string, title: x, minimum: 1}`, wonPath + "/minimum", "数值"},
		{`{type: integer, title: x, maxLength: 1}`, wonPath + "/maxLength", "字符串"},
		{`{type: integer, title: x, items: {type: string}}`, wonPath + "/items", "数组"},
	}
	for _, c := range cases {
		r := validate(t, withField(c.def), Options{})
		expectDiag(t, r, 3, CodeFieldType, c.path, c.msg)
	}
}

func TestStep3FieldTypesAll(t *testing.T) {
	ok := []string{
		`{type: string, title: x, x-zeokeel-type: longtext}`,
		`{type: number, title: x, x-zeokeel-type: percent, minimum: 0, maximum: 1}`,
		`{type: string, format: date-time, title: x}`,
		`{type: string, format: time, title: x}`,
		`{type: array, title: x, x-zeokeel-type: multienum, items: {type: string, enum: [a, b]}}`,
		`{type: array, title: x, x-zeokeel-type: multiuser, items: {type: string, format: uuid}}`,
		`{type: string, format: uuid, title: x, x-zeokeel-type: department}`,
		`{type: array, title: x, x-zeokeel-type: multiref, items: {type: string, format: uuid}, x-zeokeel-ref: {object: customer}}`,
		`{type: string, format: uuid, title: x, x-zeokeel-type: file, x-zeokeel-file: {accept: [application/pdf], maxSize: 20MiB}}`,
		`{type: array, title: x, x-zeokeel-type: multifile, items: {type: string, format: uuid}, x-zeokeel-file: {maxCount: 5}}`,
		`{type: string, format: email, title: x}`,
		`{type: string, title: x, x-zeokeel-type: phone, x-zeokeel-sensitive: true}`,
		`{type: string, format: uri, title: x}`,
		`{type: object, title: x}`,
		`{type: string, title: x, readOnly: true, x-zeokeel-type: autonumber, x-zeokeel-autonumber: {format: "W-{seq:4}"}}`,
		`{type: string, title: x, readOnly: true, x-zeokeel-type: money, x-zeokeel-formula: "self.amount * 2.0"}`,
	}
	for _, def := range ok {
		r := validate(t, withField(def), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		if r.Diagnostics.HasErrors() {
			t.Errorf("%s 应通过：\n%s", def, r.Diagnostics.Error())
		}
	}
	bad := []struct{ def, path, msg string }{
		{`{type: array, title: x, x-zeokeel-type: multiuser, items: {type: string}}`, wonPath + "/items", "uuid"},
		{`{type: array, title: x, x-zeokeel-type: multienum, items: {type: string}}`, wonPath + "/items", "枚举"},
		{`{type: array, title: x, x-zeokeel-type: multiuser}`, wonPath, "items"},
		{`{type: string, format: uuid, title: x, x-zeokeel-type: file, x-zeokeel-file: {maxSize: 20XB}}`, wonPath + "/x-zeokeel-file/maxSize", "maxSize"},
		{`{type: string, format: uuid, title: x, x-zeokeel-type: file, x-zeokeel-file: {maxCount: 2}}`, wonPath + "/x-zeokeel-file/maxCount", "multifile"},
		{`{type: string, title: x, x-zeokeel-file: {}}`, wonPath + "/x-zeokeel-file", "file"},
		{`{type: string, title: x, x-zeokeel-formula: "1"}`, wonPath + "/readOnly", "readOnly"},
		{`{type: string, title: x, x-zeokeel-type: autonumber, readOnly: true}`, wonPath, "x-zeokeel-autonumber"},
		{`{type: string, title: x, x-zeokeel-autonumber: {format: "{seq:3}"}, readOnly: true}`, wonPath + "/x-zeokeel-autonumber", "autonumber"},
		{`{type: string, title: x, readOnly: true, x-zeokeel-formula: "1", x-zeokeel-rollup: {relation: r, aggregate: count}}`, wonPath, "只能"},
		{`{type: string, title: x, readOnly: true, x-zeokeel-formula: "1", default: "a"}`, wonPath + "/default", "计算字段"},
		{`{type: string, title: x, x-zeokeel-type: money, readOnly: true, x-zeokeel-rollup: {relation: r, aggregate: sum}}`, wonPath + "/x-zeokeel-rollup", "field"},
		{`{type: string, format: uuid, title: x, x-zeokeel-ref: {object: customer, app: hr, onDelete: restrict}}`, wonPath + "/x-zeokeel-ref/onDelete", "跨应用"},
		{`{type: array, title: x, x-zeokeel-type: multiref, items: {type: string, format: uuid}, x-zeokeel-ref: {object: customer, app: hr}}`, wonPath + "/x-zeokeel-ref/app", "跨应用引用只适用于 ref"},
	}
	for _, c := range bad {
		r := validate(t, withField(c.def), Options{Features: FeaturesAll})
		expectDiag(t, r, 3, CodeFieldType, c.path, c.msg)
	}
}

func TestStep3UnsupportedInM1(t *testing.T) {
	cases := []struct{ def, path, msg string }{
		{`{type: string, title: x, x-zeokeel-type: longtext}`, wonPath + "/x-zeokeel-type", "longtext 尚未支持"},
		{`{type: string, format: date-time, title: x}`, wonPath, "datetime 尚未支持"},
		{`{type: string, title: x, readOnly: true, x-zeokeel-type: money, x-zeokeel-formula: "1.0"}`, wonPath + "/x-zeokeel-formula", "x-zeokeel-formula 尚未支持"},
		{`{type: string, title: x, x-zeokeel-sensitive: true}`, wonPath + "/x-zeokeel-sensitive", "尚未支持"},
		{`{type: string, title: x, x-zeokeel-validations: [{rule: "true", message: m}]}`, wonPath + "/x-zeokeel-validations", "尚未支持"},
	}
	for _, c := range cases {
		r := validate(t, withField(c.def), Options{})
		expectDiag(t, r, 3, CodeUnsupported, c.path, c.msg)
	}
	r := validate(t, replace(m1App, "  indexes:\n", "  stateMachine: {field: stage, initial: lead}\n  indexes:\n"), Options{})
	expectDiag(t, r, 3, CodeUnsupported, "/spec/stateMachine", "尚未支持")
	r = validate(t, replace(m1App, "    stage: readonly", "    stage: readonly\n  bi: {enabled: true}"), Options{})
	expectDiag(t, r, 3, CodeUnsupported, "/spec/bi", "尚未支持")
	r = validate(t, replace(m1App, "        - scope: owner", "        - scope: department"), Options{})
	expectDiag(t, r, 3, CodeUnsupported, "/spec/permissions/0/rows/0/scope", "尚未支持")
}

func TestStep3InputSchemas(t *testing.T) {
	src := replace(m1App, "  indexes:\n", `  stateMachine:
    field: stage
    initial: lead
    transitions:
      - name: lose
        title: 输单
        from: ["*"]
        to: lost
        input:
          type: object
          required: [lost_reason]
          properties:
            lost_reason: {type: string, title: 输单原因, maxLength: 500, x-zeokeel-formula: "x"}
  indexes:
`)
	r := validate(t, src, Options{Features: FeaturesAll})
	expectDiag(t, r, 3, CodeKeyword, "/spec/stateMachine/transitions/0/input/properties/lost_reason/x-zeokeel-formula", "不允许")
	src2 := replace(src, `, x-zeokeel-formula: "x"}`, `}`)
	src2 = replace(src2, "required: [lost_reason]", "required: [lost_reason, other]")
	r = validate(t, src2, Options{Features: FeaturesAll})
	expectDiag(t, r, 3, CodeEmbedded, "/spec/stateMachine/transitions/0/input/required/1", "other")
}

func TestStep3Script(t *testing.T) {
	base := m1App + `---
apiVersion: zeokeel.com/v1
kind: Script
metadata: {name: pricing, title: 报价, id: scr_01JF8Z6X3T8ZK4MNT9Q2W7E440}
spec:
  language: javascript
  source: |
    SRC
`
	ok := strings.Replace(base, "SRC", "async function main(ctx, input) { return 1; }", 1)
	r := validate(t, ok, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	for _, d := range r.Diagnostics.Errors() {
		if d.Kind == KindScript {
			t.Fatalf("合法脚本：%s", d)
		}
	}
	cases := map[string]string{
		"function main( {":                      "语法错误",
		"import x from 'y'; function main() {}": "语法错误",
		"function helper() {}":                  "main",
		"var main = 1;":                         "main",
		"export function main() {}":             "语法错误",
	}
	for src, msg := range cases {
		r := validate(t, strings.Replace(base, "SRC", src, 1), Options{Features: FeaturesAll})
		expectDiag(t, r, 3, CodeEmbedded, "/spec/source", msg)
	}
	r = validate(t, strings.Replace(base, "  source: |\n    SRC\n", "  sourceFile: pricing.js\n", 1), Options{Features: FeaturesAll})
	expectDiag(t, r, 3, CodeEmbedded, "/spec/sourceFile", "sourceFile")
}

func TestStep3Form(t *testing.T) {
	src := m1App + `---
apiVersion: zeokeel.com/v1
kind: Form
metadata: {name: opp_form, title: 表单, id: frm_01JF8Z6X3T8ZK4MNT9Q2W7E450}
spec:
  object: opportunity
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control}
      - type: Group
        label: g
      - type: Category
        label: c
        elements: []
      - type: Control
        scope: "#/properties/name"
        rule:
          effect: HIDE
          condition: {type: x-zeokeel-cel}
`
	r := validate(t, src, Options{Features: FeaturesAll})
	expectDiag(t, r, 3, CodeEmbedded, "/spec/uischema/elements/0", "scope")
	expectDiag(t, r, 3, CodeEmbedded, "/spec/uischema/elements/1", "elements")
	expectDiag(t, r, 3, CodeEmbedded, "/spec/uischema/elements/2", "Categorization")
	expectDiag(t, r, 3, CodeEmbedded, "/spec/uischema/elements/3/rule/condition", "expression")
}

func TestStep3Workflow(t *testing.T) {
	src := m1App + `---
apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: on_won, title: 赢单, id: flw_01JF8Z6X3T8ZK4MNT9Q2W7E460}
spec:
  document: {dsl: '1.1.0', namespace: hr, name: on-wonx, version: 'v1'}
  do:
    - a:
        call: grpc
`
	r := validate(t, src, Options{Features: FeaturesAll})
	expectDiag(t, r, 3, CodeEmbedded, "/spec/document/namespace", "应用 key")
	expectDiag(t, r, 3, CodeEmbedded, "/spec/document/name", "on-won")
	expectDiag(t, r, 3, CodeEmbedded, "/spec/document/version", "语义化版本")
	expectDiag(t, r, 3, CodeEmbedded, "/spec/evaluate", "cel")
	expectDiag(t, r, 3, CodeEmbedded, "/spec/do/0/a/call", "grpc")
}

// 汇总字段 mode: async 暂不支持（第 5.5.6 节，ADR-473）：校验明确报 unsupported，不再静默按 sync 执行。
func TestStep3RollupAsyncUnsupported(t *testing.T) {
	def := `{type: integer, title: x, readOnly: true, x-zeokeel-rollup: {relation: r, aggregate: count, mode: async}}`
	r := validate(t, withField(def), Options{Features: FeaturesAll})
	expectDiag(t, r, 3, CodeUnsupported, wonPath+"/x-zeokeel-rollup/mode", "mode: async 暂不支持")
	for _, mode := range []string{"", ", mode: sync"} {
		def := `{type: integer, title: x, readOnly: true, x-zeokeel-rollup: {relation: r, aggregate: count` + mode + `}}`
		r := validate(t, withField(def), Options{Features: FeaturesAll})
		for _, dg := range r.Diagnostics {
			if strings.HasSuffix(dg.Path, "/mode") {
				t.Errorf("%s 不应报 mode 错误：%v", def, dg)
			}
		}
	}
}

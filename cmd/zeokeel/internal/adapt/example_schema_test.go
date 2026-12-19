package adapt

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// exampleCaseApp 把一个对象定义（spec 下的 YAML，缩进 2 格）组装为应用 DSL，分配 ID 后转换为数据模型。
func exampleCaseApp(t *testing.T, spec string) *model.App {
	t.Helper()
	src := []byte(`apiVersion: zeokeel.com/v1
kind: Application
metadata:
  name: exs
  title: 示例校验
spec:
  timezone: Asia/Shanghai
---
apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: item
  title: 条目
spec:
` + spec)
	src, _, ds := dsl.AssignIDs(src)
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: "exs", Features: dsl.FeaturesAll, Expr: newChecker()})
	if !r.OK() {
		t.Fatalf("DSL 不合法：%s", r.Diagnostics.Errors().Error())
	}
	docs, ds := dsl.Parse(src)
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	m, err := physical.Compile(r.App, physical.Options{Key: "exs", Content: dsl.Content(docs), Policies: &PolicyCompiler{Engine: newChecker().Engine}})
	if err != nil {
		t.Fatal(err)
	}
	app, err := DataModel(r.App, m, 1, dsl.ExampleAPIGroup, "dep_1")
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// 自动生成的能力示例必须满足各自的 inputSchema（第 10.1.1 节）：DataModel → AppCapabilities → registry.Build
// 对各字段类型与约束组合全部通过；对象没有可批量修改的字段时不生成 bulk_update（第 10.4.1 节，ADR-468）。
func TestGeneratedExamplesSatisfySchema(t *testing.T) {
	cases := []struct {
		name   string
		spec   string
		noBulk bool // 不应生成 bulk_update
	}{
		{name: "multienum 必填且 minItems", spec: `  titleField: tags
  schema:
    type: object
    required: [tags]
    properties:
      tags:
        type: array
        title: 标签
        x-zeokeel-type: multienum
        minItems: 2
        uniqueItems: true
        items: {type: string, oneOf: [{const: a, title: 甲}, {const: b, title: 乙}, {const: c, title: 丙}]}
`},
		{name: "json 必填", spec: `  titleField: meta
  schema:
    type: object
    required: [meta]
    properties:
      meta: {type: object, title: 元数据}
`},
		{name: "text minLength", spec: `  titleField: code
  schema:
    type: object
    required: [code]
    properties:
      code: {type: string, title: 编码, minLength: 12}
`},
		{name: "text maxLength 1", spec: `  titleField: flag
  schema:
    type: object
    required: [flag]
    properties:
      flag: {type: string, title: 标记, maxLength: 1}
`},
		{name: "integer multipleOf", spec: `  titleField: qty
  schema:
    type: object
    required: [qty]
    properties:
      qty: {type: integer, title: 数量, minimum: 3, multipleOf: 5}
`},
		{name: "number multipleOf", spec: `  titleField: ratio
  schema:
    type: object
    required: [ratio]
    properties:
      ratio: {type: number, title: 比例, minimum: 0.3, maximum: 10, multipleOf: 0.25}
`},
		{name: "multiuser minItems uniqueItems", spec: `  titleField: members
  schema:
    type: object
    required: [members]
    properties:
      members:
        type: array
        title: 成员
        x-zeokeel-type: multiuser
        minItems: 2
        uniqueItems: true
        items: {type: string, format: uuid}
`},
		{name: "email maxLength", spec: `  titleField: mail
  schema:
    type: object
    required: [mail]
    properties:
      mail: {type: string, format: email, title: 邮箱, maxLength: 12}
`},
		{name: "只有只读字段", noBulk: true, spec: `  titleField: note
  schema:
    type: object
    properties:
      note: {type: string, title: 备注, readOnly: true}
`},
		{name: "只有状态机字段", noBulk: true, spec: `  titleField: state
  schema:
    type: object
    properties:
      state:
        type: string
        title: 状态
        oneOf: [{const: open, title: 打开}, {const: done, title: 完成}]
  stateMachine:
    field: state
    initial: open
    transitions:
      - {name: finish, title: 完成, from: [open], to: done}
`},
		{name: "流转必填字段与输入", spec: `  titleField: title
  schema:
    type: object
    properties:
      title: {type: string, title: 标题, minLength: 10}
      meta: {type: object, title: 元数据}
      tags:
        type: array
        title: 标签
        x-zeokeel-type: multienum
        minItems: 1
        items: {type: string, oneOf: [{const: a, title: 甲}, {const: b, title: 乙}]}
      state:
        type: string
        title: 状态
        oneOf: [{const: open, title: 打开}, {const: done, title: 完成}]
  stateMachine:
    field: state
    initial: open
    transitions:
      - name: finish
        title: 完成
        from: [open]
        to: done
        requiredFields: [meta, tags]
        input:
          type: object
          required: [reasons, level, memo]
          properties:
            reasons: {type: array, title: 原因, minItems: 2, items: {type: string, minLength: 3}}
            level: {type: integer, title: 级别, minimum: 2, multipleOf: 2}
            memo: {type: string, title: 说明, minLength: 8}
`},
	}
	svc := data.New(data.Deps{})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			app := exampleCaseApp(t, c.spec)
			specs, err := svc.AppCapabilities(app)
			if err != nil {
				t.Fatal(err)
			}
			hasBulk := false
			for _, sp := range specs {
				if strings.HasSuffix(sp.ID, ".bulk_update") {
					hasBulk = true
				}
				if _, err := registry.Build(sp); err != nil {
					t.Errorf("%s：%v", sp.ID, err)
				}
			}
			if hasBulk == c.noBulk {
				t.Errorf("bulk_update 生成 = %v，期望 %v", hasBulk, !c.noBulk)
			}
		})
	}
}

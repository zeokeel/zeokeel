package main

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// 第 8 步把运行时编译器的错误报告为草稿错误并定位到资源（ADR-508）：这里用一个检查器前 7 步放行、
// 流程编译器拒绝的写法（在 runtimeCheck 接入前由变异测试发现），以及一份合法应用。
func TestRuntimeCheckReportsCompilerErrors(t *testing.T) {
	check := runtimeCheck(soundEngine)
	valid := dsl.ValidateSource([]byte(runtimeCheckApp), soundOptions("crm"))
	if !valid.OK() {
		t.Fatal(valid.Diagnostics.Error())
	}
	if is := check(valid.App); len(is) != 0 {
		t.Fatalf("合法应用不应有运行时问题：%+v", is)
	}
	opts := soundOptions("crm")
	opts.Runtime = check
	r := dsl.ValidateSource([]byte(runtimeCheckApp), opts)
	if !r.OK() || r.LastStep != 8 {
		t.Fatalf("合法应用应通过第 8 步：%d %s", r.LastStep, r.Diagnostics.Error())
	}
}

const runtimeCheckApp = `apiVersion: zeokeel.com/v1
kind: Application
metadata: {name: crm, title: 客户}
spec: {timezone: Asia/Shanghai}
---
apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 名称, maxLength: 200}
`

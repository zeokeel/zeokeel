package dsl

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// wfApp 返回 m1App 加一个流程；body 是 spec 中 document 与 evaluate 之后的部分（缩进两格）。
func wfApp(body string) string {
	return m1App + `---
apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: flow, title: 流程}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: flow, version: '1.0.0'}
  evaluate: {language: cel}
` + body
}

const wfValid = `  schedule:
    on:
      one:
        with:
          type: com.zeokeel.record.transitioned
          subject: crm/opportunity
          data: {transition: win}
  do:
    - pick:
        switch:
          - big:
              when: ${ event.data.record.amount > 100.0 }
              then: loop
          - other:
              then: end
    - loop:
        for: {each: line, at: i, in: '${ context.lines }'}
        do:
          - mark:
              if: ${ task.i > 0 }
              set:
                x: ${ task.line.qty }
                y: 固定值
    - guard:
        try:
          - inner: {set: {a: 1}}
        catch:
          as: err
          when: ${ has(task.err.status) }
          do:
            - log: {set: {msg: '${ "失败：" + string(task.err.status) }'}}
        export: {as: '${ {"done": true} }'}
`

func TestWorkflowValidPasses(t *testing.T) {
	r := validate(t, wfApp(wfValid), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}

// 用官方 SDK 解析校验整份文档，错误定位到最内层出错的任务（第 5.16 节第 3 步）。
func TestWorkflowSDK(t *testing.T) {
	cases := []struct{ body, path, msg string }{
		{"  do:\n    - a: {wait: bad}\n", "/spec/do/0/a", "Open Workflow"},
		{"  do:\n    - a: {foo: 1}\n", "/spec/do/0/a", "Open Workflow"},
		{"  do:\n    - a:\n        for: {in: '${ input.x }'}\n        do:\n          - ok: {set: {a: 1}}\n          - b: {set: 3}\n", "/spec/do/0/a/do/1/b", "Open Workflow"},
		{"  do:\n    - a:\n        try:\n          - b: {wait: bad}\n        catch: {do: [{c: {set: {a: 1}}}]}\n", "/spec/do/0/a/try/0/b", "Open Workflow"},
		{"  schedule: {on: {all: 3}}\n  do:\n    - a: {set: {a: 1}}\n", "/spec/schedule", "Open Workflow"},
		{"  do:\n    - a: {raise: {error: {type: x}}}\n", "/spec/do/0/a/raise/error", "status"},
		{"  timeout: {after: bad}\n  do:\n    - a: {set: {a: 1}}\n", "/spec/timeout", "Open Workflow"},
	}
	for _, c := range cases {
		r := validate(t, wfApp(c.body), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 3, CodeEmbedded, c.path, c.msg)
	}
}

// 同一问题的多条 SDK 错误（具体任务类型的包装层）只报告一次。
func TestWorkflowSDKDedup(t *testing.T) {
	r := validate(t, wfApp("  do:\n    - a: {raise: {error: {type: x}}}\n"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if n := len(r.Diagnostics.Errors()); n != 1 {
		t.Fatalf("应只有 1 条错误：\n%s", r.Diagnostics.Error())
	}
}

// 平台已报告的问题（document 标识、不支持的调用）不再重复给出 SDK 的诊断。
func TestWorkflowSDKNoDuplicates(t *testing.T) {
	src := replace(wfApp("  do:\n    - a: {call: grpc}\n"), "version: '1.0.0'", "version: 'v1'")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeEmbedded, "/spec/document/version", "语义化版本")
	expectDiag(t, r, 3, CodeEmbedded, "/spec/do/0/a/call", "grpc")
	if n := len(r.Diagnostics.Errors()); n != 2 {
		t.Fatalf("应只有 2 条错误：\n%s", r.Diagnostics.Error())
	}
}

// 事件过滤只支持相等 / 子集匹配：运行时表达式与正则匹配校验失败（第 5.7 节第 5 条、第 11.3 节）。
func TestWorkflowEventFilter(t *testing.T) {
	on := "  schedule:\n    on:\n      one:\n        with: %s\n  do:\n    - a: {set: {a: 1}}\n"
	listen := "  do:\n    - w:\n        listen:\n          to:\n            any:\n              - with: {type: com.zeokeel.approval.completed}\n              - with: %s\n"
	cases := []struct{ body, path, msg string }{
		{fmtBody(on, `{type: x, subject: '${ "crm/" + "a" }'}`), "/spec/schedule/on/one/with/subject", "运行时表达式"},
		{fmtBody(on, `{type: x, data: '${ input.x }'}`), "/spec/schedule/on/one/with/data", "运行时表达式"},
		{fmtBody(on, `{type: x, data: {record: {stage: '${ input.x }'}}}`), "/spec/schedule/on/one/with/data/record/stage", "运行时表达式"},
		{fmtBody(on, `{type: 'com\.example\..*'}`), "/spec/schedule/on/one/with/type", "正则"},
		{fmtBody(listen, `{subject: '^crm/(a|b)$'}`), "/spec/do/0/w/listen/to/any/1/with/subject", "正则"},
	}
	for _, c := range cases {
		r := validate(t, wfApp(c.body), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 3, CodeEmbedded, c.path, c.msg)
	}
	// data 中的值按字面量比较，不当作正则
	r := validate(t, wfApp(fmtBody(on, `{type: com.zeokeel.record.created, source: 'zeokeel://d1/crm', data: {record: {name: 'a+b (c)'}}}`)),
		Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}

func fmtBody(tpl, with string) string { return fmt.Sprintf(tpl, with) }

// 文档中平台约定的其他限制：触发方式、cron 段数、task 变量保留名、strict 模式的表达式写法。
func TestWorkflowConventions(t *testing.T) {
	cases := []struct{ body, path, msg string }{
		{"  schedule: {cron: '0 0 9 * * *'}\n  do:\n    - a: {set: {a: 1}}\n", "/spec/schedule/cron", "5 个字段"},
		{"  schedule: {cron: '0 25 * * *'}\n  do:\n    - a: {set: {a: 1}}\n", "/spec/schedule/cron", "5 个字段"},
		{"  schedule: {every: PT1H}\n  do:\n    - a: {set: {a: 1}}\n", "/spec/schedule/every", "on 与 cron"},
		{"  do:\n    - a:\n        for: {each: input, in: '${ context.x }'}\n        do: [{b: {set: {a: 1}}}]\n", "/spec/do/0/a/for/each", "保留名"},
		{"  do:\n    - a:\n        for: {at: name, in: '${ context.x }'}\n        do: [{b: {set: {a: 1}}}]\n", "/spec/do/0/a/for/at", "保留名"},
		{"  do:\n    - a:\n        try: [{b: {set: {a: 1}}}]\n        catch: {as: output}\n", "/spec/do/0/a/catch/as", "保留名"},
		{"  do:\n    - a: {if: 'context.x', set: {a: 1}}\n", "/spec/do/0/a/if", "${"},
		{"  do:\n    - a:\n        switch:\n          - x: {when: 'context.x', then: end}\n", "/spec/do/0/a/switch/0/x/when", "${"},
		{"  do:\n    - a:\n        for: {in: 'context.x'}\n        do: [{b: {set: {a: 1}}}]\n", "/spec/do/0/a/for/in", "${"},
		{"  do:\n    - a: {set: {a: 1}, export: {as: 'context'}}\n", "/spec/do/0/a/export/as", "${"},
	}
	for _, c := range cases {
		r := validate(t, wfApp(c.body), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 3, CodeEmbedded, c.path, c.msg)
	}
}

// Workflow 中的 ${ … } 表达式按流程变量做类型检查（第 5.16 节第 6 步、第 11.4.2 节）。
func TestStep6Workflow(t *testing.T) {
	var calls []ExprRequest
	r := validate(t, wfApp(wfValid), Options{Features: FeaturesAll, Expr: fakeExpr{calls: &calls}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	got := map[string]ExprRequest{}
	for _, c := range calls {
		if c.Kind != ExprWorkflow {
			continue
		}
		got[c.Expr] = c
		for _, v := range []string{"input", "context", "output", "workflow", "task", "runtime", "event", "user", "now"} {
			if !slices.Contains(c.Vars, v) {
				t.Errorf("%q 缺少变量 %s：%v", c.Expr, v, c.Vars)
			}
		}
		if slices.Contains(c.Vars, "self") || c.Translatable {
			t.Errorf("%q：%+v", c.Expr, c)
		}
	}
	want := map[string]string{
		"event.data.record.amount > 100.0": "bool",
		"task.i > 0":                       "bool",
		"has(task.err.status)":             "bool",
		"context.lines":                    "dyn",
		"task.line.qty":                    "dyn",
		`"失败：" + string(task.err.status)`:  "dyn",
		`{"done": true}`:                   "dyn",
	}
	for e, res := range want {
		c, ok := got[e]
		if !ok {
			t.Errorf("未检查 %q；实际：%v", e, keys(got))
			continue
		}
		if c.Result != res {
			t.Errorf("%q 的结果类型 %q，应为 %q", e, c.Result, res)
		}
	}
	if len(got) != len(want) {
		t.Errorf("检查了 %d 个流程表达式，应为 %d：%v", len(got), len(want), keys(got))
	}
}

func keys(m map[string]ExprRequest) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestStep6WorkflowErrors(t *testing.T) {
	cases := []struct{ old, new, path, msg string }{
		{"x: ${ task.line.qty }", "x: ${ ERR }", "/spec/do/1/loop/do/0/mark/set/x", "ERR"},
		{"if: ${ task.i > 0 }", "if: ${ ERR }", "/spec/do/1/loop/do/0/mark/if", "ERR"},
		{"x: ${ task.line.qty }", "x: '${ " + repeatA(2049) + " }'", "/spec/do/1/loop/do/0/mark/set/x", "2048"},
	}
	for _, c := range cases {
		r := validate(t, wfApp(replace(wfValid, c.old, c.new)), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 6, CodeExpr, c.path, c.msg)
	}
	// 未注入检查器时流程表达式计入警告
	r := validate(t, wfApp(wfValid), Options{Features: FeaturesAll})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	expectDiag(t, r, 6, CodeExprUnchecked, "", "7 个")
}

func repeatA(n int) string { return strings.Repeat("a", n) }

// 执行器不支持的 all、until、for.while 在第 3 步报 "尚未支持"（第 5.7.1 节）。
func TestWorkflowUnsupportedConstructs(t *testing.T) {
	cases := []struct{ body, path string }{
		{"  schedule:\n    on:\n      all:\n        - with: {type: a}\n        - with: {type: b}\n  do:\n    - a: {set: {a: 1}}\n", "/spec/schedule/on/all"},
		{"  schedule:\n    on:\n      any: [{with: {type: a}}]\n      until: '${ true }'\n  do:\n    - a: {set: {a: 1}}\n", "/spec/schedule/on/until"},
		{"  do:\n    - w:\n        listen:\n          to:\n            all: [{with: {type: a}}]\n", "/spec/do/0/w/listen/to/all"},
		{"  do:\n    - a:\n        for: {in: '${ context.x }'}\n        while: '${ task.index < 3 }'\n        do: [{b: {set: {a: 1}}}]\n", "/spec/do/0/a/while"},
	}
	for _, c := range cases {
		r := validate(t, wfApp(c.body), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 3, CodeUnsupported, c.path, "尚未支持")
	}
}

// 单个流程文档的任务数上限 200（第 11.4.3 节），嵌套任务计入。
func TestWorkflowMaxTasks(t *testing.T) {
	inner := strings.Repeat("          - x: {set: {a: 1}}\n", 199)
	ok := "  do:\n    - a:\n        do:\n" + inner
	if r := validate(t, wfApp(ok), Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	r := validate(t, wfApp(ok+"          - y: {set: {a: 1}}\n"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeEmbedded, "/spec/do", "201")
}

// 非事件触发（没有 schedule.on）的流程中 event 不存在，引用时静态报错（第 5.7 节第 2 条）。
func TestStep6WorkflowEventVar(t *testing.T) {
	body := "  schedule: {cron: '0 9 * * *'}\n  do:\n    - a: {set: {x: '${ event.data }', y: '${ context.n }'}}\n"
	r := validate(t, wfApp(body), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 6, CodeExpr, "/spec/do/0/a/set/x", "event")
	if n := len(r.Diagnostics.Errors()); n != 1 {
		t.Fatalf("应只有 1 条错误：\n%s", r.Diagnostics.Error())
	}
	// 没有 schedule（被 Action 或其他流程调用）同样不存在
	r = validate(t, wfApp("  do:\n    - a: {set: {x: '${ event.data }'}}\n"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 6, CodeExpr, "/spec/do/0/a/set/x", "event")
}

// call 只接受平台支持的取值（zeokeel 简写与规范形式、http、mcp）；其余取值运行时编译会失败，保存时就要拒绝（ADR-508）。
func TestWorkflowCallAllowlist(t *testing.T) {
	for _, call := range []string{"read", "zeokeel:2.0.0@default", "zeokeel:1.0.0@other", "Zeokeel", ""} {
		r := validate(t, wfApp("  do:\n    - a: {call: '"+call+"', with: {capability: crm.customer.query}}\n"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 3, CodeEmbedded, "/spec/do/0/a/call", "不支持的调用")
	}
	for _, call := range []string{"zeokeel", "zeokeel:1.0.0@default"} {
		r := validate(t, wfApp("  do:\n    - a: {call: '"+call+"', with: {capability: crm.customer.query, args: {}}}\n"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		if !r.OK() {
			t.Fatalf("%s 应通过：%s", call, r.Diagnostics.Error())
		}
	}
}

// call: zeokeel 必须给出 with.capability（字符串）；缺少时运行时编译失败，保存时就要拒绝（ADR-508）。
func TestWorkflowCallNeedsCapability(t *testing.T) {
	for _, task := range []string{"{call: zeokeel}", "{call: zeokeel, with: {}}", "{call: zeokeel, with: {args: {}}}", "{call: zeokeel, with: {capability: 3}}"} {
		r := validate(t, wfApp("  do:\n    - a: "+task+"\n"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 5, CodeReference, "/spec/do/0/a/with/capability", "capability")
	}
}

// schedule.on 与 listen.to 必须给出 one 或非空的 any；否则运行时编译失败（缺少事件过滤器，ADR-508）。
func TestWorkflowEventStrategyNeedsFilter(t *testing.T) {
	for _, c := range []struct{ body, path string }{
		{"  schedule: {on: {}}\n  do:\n    - a: {set: {a: 1}}\n", "/spec/schedule/on"},
		{"  schedule: {on: {any: []}}\n  do:\n    - a: {set: {a: 1}}\n", "/spec/schedule/on"},
		{"  do:\n    - w: {listen: {to: {}}}\n", "/spec/do/0/w/listen/to"},
	} {
		r := validate(t, wfApp(c.body), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiagAny(t, r, 3, c.path, "事件过滤器")
	}
}

// then 只能是 continue / exit / end 或同一任务列表中的任务名；指向别处时运行到这里才失败，保存时就要拒绝（ADR-508）。
func TestWorkflowThenTarget(t *testing.T) {
	cases := []struct{ body, path string }{
		{"  do:\n    - a: {set: {x: 1}, then: nowhere}\n", "/spec/do/0/a/then"},
		{"  do:\n    - a:\n        switch:\n          - x: {when: '${ true }', then: nowhere}\n    - b: {set: {x: 1}}\n", "/spec/do/0/a/switch/0/x/then"},
		// 跳到外层列表的任务也不行：then 只在所在的任务列表中查找
		{"  do:\n    - outer: {set: {x: 1}}\n    - loop:\n        for: {each: v, in: '${ [1] }'}\n        do:\n          - inner: {set: {y: 1}, then: outer}\n", "/spec/do/1/loop/do/0/inner/then"},
	}
	for _, c := range cases {
		r := validate(t, wfApp(c.body), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiagAny(t, r, 3, c.path, "then")
	}
	ok := "  do:\n    - a: {set: {x: 1}, then: c}\n    - b:\n        switch:\n          - x: {when: '${ true }', then: a}\n          - y: {then: exit}\n    - c: {set: {x: 2}, then: end}\n"
	if r := validate(t, wfApp(ok), Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}

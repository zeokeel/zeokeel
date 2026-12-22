package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

// scriptApp 是 fullApp 加一个脚本；src 为 main 的函数体。
func scriptApp(body string) string {
	return fullApp() + "---\napiVersion: zeokeel.com/v1\nkind: Script\nmetadata: {name: probe, title: 探测}\nspec:\n  language: javascript\n  source: |\n    async function main(ctx, input) {\n" +
		indentLines(body, "      ") + "    }\n"
}

func indentLines(s, pre string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		b.WriteString(pre + l + "\n")
	}
	return b.String()
}

// 脚本 ctx.call 写死的能力 ID 必须存在，写死的参数按能力定义检查（与流程 call: zeokeel 一致，ADR-509）。
func TestScriptCtxCall(t *testing.T) {
	own := func(*App) map[string]json.RawMessage {
		return map[string]json.RawMessage{"crm.customer.query": json.RawMessage(`{"type":"object","additionalProperties":false,
			"properties":{"limit":{"type":"integer","maximum":200},"filter":{"type":"object"}}}`)}
	}
	opts := Options{Features: FeaturesAll, Expr: fakeExpr{}, OwnCapabilities: own}
	cases := []struct{ body, code, msg string }{
		{`return await ctx.call("crm.client.query", {});`, CodeReference, "crm.client.query"},
		{`return await ctx.call('crm.customer.query', {limit: 5000});`, CodeCallArgs, "limit"},
		{"return await ctx.call(`crm.customer.query`, {top: 3});", CodeCallArgs, "top"},
		{`return await ctx.call("crm.customer.query", 5);`, CodeCallArgs, "对象"},
		{`return await ctx.call();`, CodeReference, "能力 ID"},
	}
	for _, c := range cases {
		r := validate(t, scriptApp(c.body), opts)
		found := false
		for _, d := range r.Diagnostics.Errors() {
			if d.Kind == KindScript && d.Name == "probe" && d.Code == c.code && strings.Contains(d.Message, c.msg) && d.Line > 0 {
				found = true
			}
		}
		if !found {
			t.Errorf("%s：没有 %s %q 的错误（带行号）；实际：\n%s", c.body, c.code, c.msg, r.Diagnostics.Error())
		}
	}
	// 行号指向 ctx.call 所在的行（整个输入中的行号），多行脚本中也一样。
	src := scriptApp("const a = 1;\nconst b = 2;\nreturn await ctx.call(\"crm.client.query\", {});")
	want := strings.Count(src[:strings.Index(src, "return await ctx.call")], "\n") + 1
	r := validate(t, src, opts)
	if es := r.Diagnostics.Errors(); len(es) != 1 || es[0].Line != want || !strings.Contains(es[0].Message, "第 4 行") {
		t.Fatalf("应定位到第 %d 行（脚本第 4 行，第 1 行是 main）：%s %+v", want, r.Diagnostics.Error(), es)
	}
	// 运行时计算的 ID 与参数、合法调用不报错。
	for _, ok := range []string{
		`const id = "crm." + input.obj + ".query"; return await ctx.call(id, {});`,
		`return await ctx.call("crm.customer.query", {limit: input.n, filter: {field: "name", op: "eq", value: input.q}});`,
		`return await ctx.call("crm.customer.query", {limit: 10});`,
		`return await ctx.call("crm.opportunity.win", {id: input.id});`,
	} {
		if r := validate(t, scriptApp(ok), opts); !r.OK() {
			t.Fatalf("%s 应通过：%s", ok, r.Diagnostics.Error())
		}
	}
}

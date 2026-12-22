package adapt

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// ADR-505：DraftInputSchemas 按草稿生成本应用能力的 inputSchema（与运行时注册同源：physical → 数据模型 → 能力），
// 保存时据此检查流程调用本应用能力的参数。
func TestDraftInputSchemasCatchTemplateLimit(t *testing.T) {
	src, err := templates.Source("asset")
	if err != nil {
		t.Fatal(err)
	}
	src, _, ds := dsl.AssignIDs(src)
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	src = []byte(strings.Replace(string(src), "limit: 200", "limit: 500", 1)) // 模板修好后仍能复现
	if !strings.Contains(string(src), "limit: 500") {
		t.Fatal("测试替换未命中")
	}
	r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: "asset", Features: dsl.FeaturesAll,
		Expr: newChecker(), OwnCapabilities: DraftInputSchemas})
	var hit bool
	for _, d := range r.Diagnostics.Errors() {
		if d.Code == dsl.CodeCallArgs && strings.HasSuffix(d.Path, "/with/args/limit") && strings.Contains(d.Message, "200") {
			hit = true
		}
	}
	if !hit {
		t.Fatalf("应报告 limit 超过 200：\n%s", r.Diagnostics.Error())
	}
}

// 每个内置模板按自身能力定义检查参数都通过（模板里的流程参数必须在保存时就合法）。
func TestTemplatesFlowArgsValid(t *testing.T) {
	for _, name := range templates.Names() {
		t.Run(name, func(t *testing.T) {
			src, err := templates.Source(name)
			if err != nil {
				t.Fatal(err)
			}
			src, _, ds := dsl.AssignIDs(src)
			if ds.HasErrors() {
				t.Fatal(ds.Error())
			}
			r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: name, Features: dsl.FeaturesAll,
				Expr: newChecker(), OwnCapabilities: DraftInputSchemas})
			for _, d := range r.Diagnostics.Errors() {
				t.Errorf("%s/%s %s：%s", d.Kind, d.Name, d.Path, d.Message)
			}
		})
	}
}

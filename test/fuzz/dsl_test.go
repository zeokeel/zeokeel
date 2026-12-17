package fuzz

import (
	"bytes"
	"testing"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

const fuzzGroup = "paas.example.com"

// dslSeeds 是模糊种子：夹具与若干边界输入。内置模板（30 KB 级）单次校验约 1 秒，作为种子会让变异几乎停滞，
// 因此只在 TestTemplatesSurviveInvariants 中按同样的不变式检查一次。
func dslSeeds() [][]byte {
	out := [][]byte{
		[]byte(st.Application),
		[]byte(st.Join(st.Application, st.Customer)),
		[]byte(st.Join(st.Application, st.Customer, st.Opportunity)),
		[]byte(st.Join(st.Application, st.Customer, st.Opportunity, st.RoleSales)),
		[]byte("apiVersion: paas.example.com/v1\nkind: Object\nmetadata: {name: x, title: X}\nspec: {schema: {type: object, properties: {a: {type: string}}}}\n"),
		[]byte("---\n---\n"),
		[]byte("{\"apiVersion\":\"paas.example.com/v1\",\"kind\":\"Application\",\"metadata\":{\"name\":\"crm\",\"title\":\"C\"}}"),
		[]byte("a: &x [*x]\n"),
		[]byte("apiVersion: paas.example.com/v1\nkind: Role\nmetadata: {name: r, title: R}\nspec:\n  permissions:\n    - {objects: ['*'], actions: [read], rows: [{scope: field, field: owner_id, filter: \"self.a == 'x'\"}]}\n"),
	}
	return out
}

// FuzzDSLParse：任意字节作为 DSL 源码（多文档 YAML / JSON）。不变式：
//  1. Parse、ValidateSource（全部功能集合）不崩溃，同一输入的规范化内容（dsl.Content）确定；
//  2. AssignIDs 成功时幂等：对其输出再执行一次不再分配 ID、文本不变，且输出仍能无语法错误地解析；
//  3. RewriteAPIGroup 成功时幂等，且改写后的资源全部使用新组名（第 5.2.4 节）。
func FuzzDSLParse(f *testing.F) {
	for _, s := range dslSeeds() {
		f.Add(s)
	}
	opts := dsl.Options{APIGroup: fuzzGroup, Features: dsl.FeaturesAll}
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 16<<10 {
			return
		}
		checkDSLInvariants(t, src, opts)
	})
}

// checkDSLInvariants 检查 FuzzDSLParse 的不变式。
func checkDSLInvariants(t *testing.T, src []byte, opts dsl.Options) {
	t.Helper()
	docs, diags := dsl.Parse(src)
	docs2, _ := dsl.Parse(src)
	if !bytes.Equal(dsl.Content(docs), dsl.Content(docs2)) {
		t.Fatalf("规范化内容不确定：%q", src)
	}
	_ = dsl.ValidateSource(src, opts)
	parseOK := len(diags.Errors()) == 0

	if out, _, ds := dsl.AssignIDs(src); len(ds.Errors()) == 0 && parseOK {
		again, ids, ds2 := dsl.AssignIDs(out)
		if len(ds2.Errors()) != 0 || len(ids) != 0 || !bytes.Equal(again, out) {
			t.Fatalf("AssignIDs 不幂等：再次分配 %d 个，诊断 %v\n输入：%q\n第一次：%q\n第二次：%q", len(ids), ds2, src, out, again)
		}
		if _, pd := dsl.Parse(out); len(pd.Errors()) != 0 {
			t.Fatalf("AssignIDs 的输出无法解析：%v\n输入：%q\n输出：%q", pd, src, out)
		}
	}

	if out, ds := dsl.RewriteAPIGroup(src, "other.example.org"); len(ds.Errors()) == 0 && parseOK {
		again, ds2 := dsl.RewriteAPIGroup(out, "other.example.org")
		if len(ds2.Errors()) != 0 || !bytes.Equal(again, out) {
			t.Fatalf("RewriteAPIGroup 不幂等：%v\n输入：%q\n第一次：%q\n第二次：%q", ds2, src, out, again)
		}
		rd, pd := dsl.Parse(out)
		if len(pd.Errors()) != 0 {
			t.Fatalf("改写后无法解析：%v\n输入：%q\n输出：%q", pd, src, out)
		}
		for _, d := range rd {
			if g, _, ok := dsl.ParseAPIVersion(d.APIVersion()); ok && g != "other.example.org" {
				t.Fatalf("改写后仍有组名 %q：\n输入：%q\n输出：%q", g, src, out)
			}
		}
	}
}

// TestDSLSeedsValid 防止模糊目标空转：夹具种子能通过解析。
func TestDSLSeedsValid(t *testing.T) {
	for i, s := range dslSeeds()[:4] {
		if _, d := dsl.Parse(s); len(d.Errors()) != 0 {
			t.Fatalf("种子 %d 解析失败：%v", i, d)
		}
	}
}

// TestTemplatesSurviveInvariants：内置模板满足 FuzzDSLParse 的不变式，且通过结构校验。
func TestTemplatesSurviveInvariants(t *testing.T) {
	opts := dsl.Options{APIGroup: fuzzGroup, Features: dsl.FeaturesAll}
	for _, name := range templates.Names() {
		src, err := templates.Source(name)
		if err != nil {
			t.Fatal(err)
		}
		checkDSLInvariants(t, src, opts)
		if r := dsl.ValidateSource(src, opts); r.App == nil {
			t.Fatalf("模板 %s 未通过结构校验：%v", name, r.Diagnostics.Errors())
		}
	}
}

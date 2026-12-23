package dsl

import (
	"strings"
	"testing"
)

// 大应用的按需读取（ADR-511）：大纲、读资源 / 路径、依赖签名、搜索。
func TestOutlineReadSearch(t *testing.T) {
	src := fullApp() + extraKinds
	docs, ds := Parse([]byte(src))
	if ds.HasErrors() {
		t.Fatal(ds)
	}
	items := Outline(docs)
	var cust *OutlineItem
	for i := range items {
		if items[i].Kind == KindObject && items[i].Name == "customer" {
			cust = &items[i]
		}
	}
	if cust != nil && cust.EndLine != cust.StartLine+cust.Lines-1 {
		t.Fatalf("endLine = %d，应为起始行 %d 加行数 %d 减 1（第 5.17 节）", cust.EndLine, cust.StartLine, cust.Lines)
	}
	if cust == nil || cust.Title == "" || cust.Hash == "" || cust.Lines <= 0 || cust.StartLine <= 0 || !strings.Contains(cust.Summary, "name") {
		t.Fatalf("大纲：%+v", cust)
	}

	d := FindDocument(docs, "Object/opportunity")
	if d == nil {
		t.Fatal("按 Kind/name 找不到资源")
	}
	if FindDocument(docs, d.ID()) != d && d.ID() != "" {
		t.Fatal("按稳定 ID 找不到资源")
	}
	snip, from, to, err := ReadPath(d, "/spec/stateMachine")
	if err != nil || !strings.Contains(snip, "transitions") || from <= 0 || to < from {
		t.Fatalf("读路径：%v %d-%d\n%s", err, from, to, snip)
	}
	if _, _, _, err := ReadPath(d, "/spec/nope"); err == nil {
		t.Fatal("路径不存在应报错")
	}

	// 依赖签名：opportunity 引用 customer，签名列出字段与类型。
	app, _ := appOf(t, src)
	sigs := DependencySignatures(app, d)
	var got string
	for _, s := range sigs {
		if s.Kind == KindObject && s.Name == "customer" {
			got = s.Signature
		}
	}
	if !strings.Contains(got, "name: text") {
		t.Fatalf("依赖签名：%+v", sigs)
	}

	hits := Search(docs, "商机名称", SearchOptions{})
	if len(hits) == 0 || hits[0].Kind != KindObject || hits[0].Name != "opportunity" || hits[0].Path == "" || hits[0].Line <= 0 {
		t.Fatalf("搜索：%+v", hits)
	}
	if h := Search(docs, "stage", SearchOptions{Kind: KindView}); len(h) == 0 || h[0].Kind != KindView {
		t.Fatalf("按 kind 搜索：%+v", h)
	}
	if h := Search(docs, "^name$", SearchOptions{Regexp: true, Keys: true}); len(h) == 0 {
		t.Fatal("按键名正则搜索没有结果")
	}
}

func appOf(t *testing.T, src string) (*App, *Result) {
	t.Helper()
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if r.App == nil {
		t.Fatalf("没有应用：%s", r.Diagnostics.Error())
	}
	return r.App, r
}

package dsl

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

// brandingApp 在 m1App 的 Application 中加入 branding，并追加一个视图 deals（供 home 引用）。
func brandingApp(branding string) string {
	src := replace(m1App, "  mcp:\n    stage: readonly\n", "  branding:\n"+branding+"  mcp:\n    stage: readonly\n")
	return src + `
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: deals, title: 商机列表}
spec:
  object: opportunity
  type: table
  table: {columns: [name]}
`
}

func dataURI(mediaType string, n int) string {
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", n)))
}

func TestBrandingValid(t *testing.T) {
	src := brandingApp("    title: 销售管理\n    logo: " + dataURI("image/svg+xml", 100) + "\n    primaryColor: '#1A7F4B'\n" +
		"    navLayout: top\n    home: deals\n    density: compact\n    footer: 由信息部维护\n")
	r := validate(t, src, Options{Expr: fakeExpr{}, Features: FeaturesAll})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	if len(r.Diagnostics.Warnings()) != 0 {
		t.Fatalf("不应有警告：%s", r.Diagnostics.Error())
	}
	b := r.App.Application.Spec.Branding
	if b == nil || b.Title != "销售管理" || b.NavLayout != "top" || b.Home != "deals" || b.Density != "compact" {
		t.Fatalf("branding = %+v", b)
	}
	// home 的其他合法值
	for _, home := range []string{"auto", "todo"} {
		r := validate(t, brandingApp("    home: "+home+"\n"), Options{Expr: fakeExpr{}, Features: FeaturesAll})
		if !r.OK() {
			t.Fatalf("home=%s: %s", home, r.Diagnostics.Error())
		}
	}
	// 每种允许的媒体类型；48 KB 恰好通过
	for _, mt := range []string{"image/png", "image/webp", "image/svg+xml"} {
		r := validate(t, brandingApp("    logo: "+dataURI(mt, 48*1024)+"\n"), Options{Expr: fakeExpr{}, Features: FeaturesAll})
		if !r.OK() {
			t.Fatalf("%s: %s", mt, r.Diagnostics.Error())
		}
	}
}

func TestBrandingStructureErrors(t *testing.T) {
	cases := []struct{ branding, path string }{
		{"    title: ''\n", "/spec/branding/title"},
		{"    title: " + strings.Repeat("长", 41) + "\n", "/spec/branding/title"},
		{"    logo: " + dataURI("image/gif", 10) + "\n", "/spec/branding/logo"},
		{"    logo: " + dataURI("image/jpeg", 10) + "\n", "/spec/branding/logo"},
		{"    logo: https://example.com/a.png\n", "/spec/branding/logo"},
		{"    logo: 'data:image/png;base64,ab cd'\n", "/spec/branding/logo"},
		{"    logo: " + dataURI("image/png", 60*1024) + "\n", "/spec/branding/logo"}, // 超过 maxLength 70000
		{"    primaryColor: '#12345'\n", "/spec/branding/primaryColor"},
		{"    primaryColor: red\n", "/spec/branding/primaryColor"},
		{"    navLayout: bottom\n", "/spec/branding/navLayout"},
		{"    home: Deals\n", "/spec/branding/home"},
		{"    density: tiny\n", "/spec/branding/density"},
		{"    footer: " + strings.Repeat("a", 201) + "\n", "/spec/branding/footer"},
		{"    css: 'body{}'\n", "/spec/branding"},
	}
	for _, c := range cases {
		r := validate(t, brandingApp(c.branding), Options{Expr: fakeExpr{}, Features: FeaturesAll})
		expectDiag(t, r, 2, CodeStructure, c.path, "")
	}
}

// 解码后 > 48 KB 但 base64 长度未超过 70000 时，第 2 步按解码后大小报错。
func TestBrandingLogoDecodedSize(t *testing.T) {
	r := validate(t, brandingApp("    logo: "+dataURI("image/png", 48*1024+1)+"\n"), Options{Expr: fakeExpr{}, Features: FeaturesAll})
	expectDiag(t, r, 2, CodeStructure, "/spec/branding/logo", "48 KB")
	// 填充不合法（pattern 允许但无法解码）
	r = validate(t, brandingApp("    logo: 'data:image/png;base64,abcde='\n"), Options{Expr: fakeExpr{}, Features: FeaturesAll})
	expectDiag(t, r, 2, CodeStructure, "/spec/branding/logo", "base64")
}

func TestBrandingHomeReference(t *testing.T) {
	r := validate(t, brandingApp("    home: nope\n"), Options{Expr: fakeExpr{}, Features: FeaturesAll})
	expectDiag(t, r, 5, CodeReference, "/spec/branding/home", "nope")
}

func TestBrandingContrastWarning(t *testing.T) {
	r := validate(t, brandingApp("    primaryColor: '#FFD666'\n"), Options{Expr: fakeExpr{}, Features: FeaturesAll})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	ws := r.Diagnostics.Warnings()
	if len(ws) != 1 || ws[0].Path != "/spec/branding/primaryColor" || ws[0].Code != CodeSemantic || !strings.Contains(ws[0].Message, "对比度") {
		t.Fatalf("warnings = %s", r.Diagnostics.Error())
	}
}

func TestContrastRatio(t *testing.T) {
	cases := []struct {
		a, b string
		want float64
	}{
		{"#000000", "#FFFFFF", 21},
		{"#FFFFFF", "#FFFFFF", 1},
		{"#3358D4", "#FFFFFF", 6.02},
		{"#ffffff", "#000000", 21},
	}
	for _, c := range cases {
		got, err := ContrastRatio(c.a, c.b)
		if err != nil || math.Abs(got-c.want) > 0.02 {
			t.Errorf("%s/%s = %v, %v; want %v", c.a, c.b, got, err, c.want)
		}
	}
	if _, err := ContrastRatio("red", "#FFFFFF"); err == nil {
		t.Fatal("非法颜色应报错")
	}
}

func TestResolveBranding(t *testing.T) {
	app := &Application{}
	app.Metadata.Name = "crm"
	app.Metadata.Title = "客户关系管理"
	got := app.ResolveBranding()
	want := Branding{Title: "客户关系管理", PrimaryColor: DefaultPrimaryColor, NavLayout: "sidebar", Home: "auto", Density: "comfortable"}
	if got != want {
		t.Fatalf("got %+v", got)
	}
	app.Spec.Branding = &Branding{Title: "销售", Logo: "data:image/png;base64,AA==", PrimaryColor: "#1A7F4B", NavLayout: "top", Home: "todo", Density: "compact", Footer: "f"}
	if got := app.ResolveBranding(); got != *app.Spec.Branding {
		t.Fatalf("got %+v", got)
	}
	// 没有 title 时退回 key
	app.Metadata.Title = ""
	app.Spec.Branding = nil
	if got := app.ResolveBranding(); got.Title != "crm" {
		t.Fatalf("title = %q", got.Title)
	}
	// JSON 输出：logo、footer 为空时省略
	b, _ := json.Marshal(Branding{Title: "a"})
	if strings.Contains(string(b), "logo") || strings.Contains(string(b), "footer") {
		t.Fatalf("json = %s", b)
	}
}

// 生成的 JSON Schema 与第 5.4 节的规范性摘录一致。
func TestBrandingJSONSchema(t *testing.T) {
	b, err := KindSchema(KindApplication, ExampleAPIGroup)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Defs map[string]map[string]any `json:"$defs"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	s := m.Defs["Branding"]
	if s == nil || s["additionalProperties"] != false {
		t.Fatalf("Branding = %v", s)
	}
	props := s["properties"].(map[string]any)
	logo := props["logo"].(map[string]any)
	if logo["pattern"] != `^data:image/(png|webp|svg\+xml);base64,[A-Za-z0-9+/]+={0,2}$` || logo["maxLength"] != float64(70000) {
		t.Fatalf("logo = %v", logo)
	}
	home := props["home"].(map[string]any)
	if home["pattern"] != `^(auto|todo|[a-z][a-z0-9]*(_[a-z0-9]+)*)$` || home["default"] != "auto" {
		t.Fatalf("home = %v", home)
	}
	if pc := props["primaryColor"].(map[string]any); pc["pattern"] != `^#[0-9A-Fa-f]{6}$` {
		t.Fatalf("primaryColor = %v", pc)
	}
	if nl := props["navLayout"].(map[string]any); nl["default"] != "sidebar" || len(nl["enum"].([]any)) != 2 {
		t.Fatalf("navLayout = %v", nl)
	}
	if d := props["density"].(map[string]any); d["default"] != "comfortable" {
		t.Fatalf("density = %v", d)
	}
	if ti := props["title"].(map[string]any); ti["minLength"] != float64(1) || ti["maxLength"] != float64(40) {
		t.Fatalf("title = %v", ti)
	}
	if f := props["footer"].(map[string]any); f["maxLength"] != float64(200) {
		t.Fatalf("footer = %v", f)
	}
}

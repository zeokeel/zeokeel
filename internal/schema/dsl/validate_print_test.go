package dsl

import (
	"fmt"
	"strings"
	"testing"
)

// m4Print 是打印模板的合法示例（ADR-087）：商机带组成明细 lines。
const m4Print = `---
apiVersion: paas.example.com/v1
kind: PrintTemplate
metadata: {name: opp_print, title: 商机单}
spec:
  object: opportunity
  mode: record
  paper: {size: A4, orientation: portrait, margin: "12mm 10mm"}
  expand: [customer]
  lines: [lines]
  roles: [sales]
  watermark: "{{.user.name}} {{date .now}}"
  css: |
    h1 { text-align: center; }
    .logo { background: url(data:image/png;base64,AAAA); }
  body: |
    <h1>商机单</h1>
    <p>{{.record.name}} {{.record.customer.name}} {{money .record.amount}}（{{rmb .record.amount}}）</p>
    {{range $i, $l := .lines.lines}}<tr><td>{{seq $i}}</td><td>{{$l.product}}</td></tr>{{end}}
    {{if gt (len .lines.lines) 0}}{{pagebreak}}{{end}}
---
apiVersion: paas.example.com/v1
kind: PrintTemplate
metadata: {name: opp_label, title: 标签}
spec:
  object: opportunity
  mode: list
  paper: {size: 60x40mm, margin: 2mm}
  body: |
    {{range .records}}<div>{{qrcode (link .)}}<b>{{.name}}</b></div>{{pagebreak}}{{end}}
`

func m4PrintApp() string {
	src := replace(fullApp(), "lines: {object: line, field: opportunity, title: 明细}", "lines: {object: line, field: opportunity, title: 明细, composition: true}")
	src = replace(src, "x-zeokeel-ref: {object: opportunity}}\n---", "x-zeokeel-ref: {object: opportunity, onDelete: cascade}}\n---")
	return src + m4Print
}

func TestPrintTemplateValid(t *testing.T) {
	r := validate(t, m4PrintApp(), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	if len(r.App.PrintTemplates) != 2 || r.App.PrintTemplates[1].Spec.PrintMode() != "list" ||
		r.App.PrintTemplates[0].Spec.Paper.Size != "A4" {
		t.Fatalf("PrintTemplates = %+v", r.App.PrintTemplates)
	}
	for _, d := range r.Diagnostics {
		if d.Severity == SeverityWarning && d.Kind == KindPrintTemplate {
			t.Fatalf("不应有警告：%v", d)
		}
	}
}

func TestPrintTemplateRefs(t *testing.T) {
	cases := []struct {
		old, new, path, msg string
	}{
		{"object: opportunity\n  mode: record", "object: nope\n  mode: record", "/spec/object", "nope"},
		{"expand: [customer]", "expand: [name]", "/spec/expand/0", "ref"},
		{"lines: [lines]", "lines: [zz]", "/spec/lines/0", "zz"},
		{"      - name: lose\n", "      - name: print\n", "/spec/object", "print"},
		{"roles: [sales]\n  watermark", "roles: [zz]\n  watermark", "/spec/roles/0", "zz"},
		{"h1 { text-align: center; }", "@import url(x.css); h1 {}", "/spec/css", "@import"},
		{"url(data:image/png;base64,AAAA)", "url(https://e.example.com/a.png)", "/spec/css", "url"},
		{"<h1>商机单</h1>", "<h1>{{.record.name</h1>", "/spec/body", "模板"},
		{"<h1>商机单</h1>", "<h1>{{nofunc .record.name}}</h1>", "/spec/body", "nofunc"},
		{"watermark: \"{{.user.name}} {{date .now}}\"", "watermark: \"{{.user.name\"", "/spec/watermark", "模板"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			r := validate(t, replace(m4PrintApp(), c.old, c.new), Options{Features: FeaturesAll})
			expectDiag(t, r, 5, CodeReference, c.path, c.msg)
		})
	}
}

// 引用了对象没有的字段：只是警告（模板中可能是条件分支或拼写错误），发布不受阻。
func TestPrintTemplateUnknownFieldWarns(t *testing.T) {
	r := validate(t, replace(m4PrintApp(), "{{.record.name}} {{.record.customer.name}}", "{{.record.nmae}} {{.record.customer.name}}"),
		Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	for _, d := range r.Diagnostics {
		if d.Severity == SeverityWarning && d.Path == "/spec/body" && strings.Contains(d.Message, "nmae") {
			return
		}
	}
	t.Fatalf("应有字段警告：\n%s", r.Diagnostics.Error())
}

func TestPrintFieldRefs(t *testing.T) {
	got, err := printFieldRefs(`{{.record.a}}{{with .record.b}}{{.x}}{{end}}{{if .record.c.title}}{{end}}{{range .records}}{{.d}}{{end}}{{range $i, $l := .lines.x}}{{$l.y}}{{end}}`, "record")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "a,b,c" {
		t.Fatalf("got %v", got)
	}
	got, _ = printFieldRefs(`{{range .records}}{{.d}} {{.e.title}}{{end}}`, "list")
	if strings.Join(got, ",") != "d,e" {
		t.Fatalf("list got %v", got)
	}
}

// expand 最多 5 个（与 query 的 expand 上限一致）。
func TestPrintTemplateExpandLimit(t *testing.T) {
	src := replace(m4PrintApp(), "expand: [customer]", "expand: [customer, customer, customer, customer, customer, customer]")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if r.OK() {
		t.Fatal("expand 超过 5 个应报错")
	}
}

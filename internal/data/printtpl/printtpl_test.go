package printtpl

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func po() Template {
	return Template{
		Name: "po_print", Title: "采购订单", Mode: "record",
		Paper: Paper{Size: "A4", Orientation: "portrait", Margin: "12mm 10mm"},
		CSS:   "h1 { text-align: center; }",
		Body: `<h1>{{.company}} 采购订单</h1><p>编号：{{.record.code}} 供应商：{{.record.supplier.title}}</p>` +
			`<table class="l">{{range $i, $l := .lines.lines}}<tr><td>{{seq $i}}</td><td>{{$l.item.title}}</td><td>{{money $l.amount}}</td></tr>{{end}}</table>` +
			`<p>合计：{{money .record.total}}（{{rmb .record.total}}）</p>`,
		Watermark: "{{.user.name}} {{date .now}}",
	}
}

func TestRenderRecordMode(t *testing.T) {
	c, err := Compile(po())
	if err != nil {
		t.Fatal(err)
	}
	in := Input{
		Records: []Record{
			{"id": "a", "code": "PO-1", "supplier": map[string]any{"id": "s1", "title": "华东五金"}, "total": "1004.00"},
			{"id": "b", "code": "PO-2", "supplier": nil, "total": "0.05"},
		},
		Lines: []map[string][]Record{
			{"lines": {{"item": map[string]any{"title": "螺丝"}, "amount": "1000"}, {"item": map[string]any{"title": "<b>垫片</b>"}, "amount": "4"}}},
			nil,
		},
		User: map[string]any{"id": "u1", "name": "张三<script>"}, Company: "示例科技有限公司", Now: now,
	}
	out, err := c.Render(in, Options{TimeZone: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<!DOCTYPE html>", "<title>采购订单</title>", "@page { size: A4 portrait; margin: 12mm 10mm; }",
		"h1 { text-align: center; }", "示例科技有限公司 采购订单", "编号：PO-1 供应商：华东五金",
		"<td>1</td><td>螺丝</td><td>1,000.00</td>", "&lt;b&gt;垫片&lt;/b&gt;", "壹仟零肆元整", "伍分",
		`class="zk-watermark"`, "张三&lt;script&gt; 2026-12-12",
		// 跨页的明细表：每页重复表头，行不被拦腰截断
		"thead { display: table-header-group; }", "tr { break-inside: avoid; }",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q", want)
		}
	}
	// 两条记录之间一个分页
	if n := strings.Count(out, `<div class="zk-pagebreak"></div>`); n != 1 {
		t.Errorf("分页数 = %d", n)
	}
	if strings.Contains(out, "<script>") {
		t.Error("水印未转义")
	}
	// 空关联字段：.record.supplier.title 不报错，输出空
	if !strings.Contains(out, "编号：PO-2 供应商：</p>") {
		t.Error("空关联字段应输出空串")
	}
}

func TestRenderListMode(t *testing.T) {
	c, err := Compile(Template{Name: "asset_label", Title: "资产标签", Mode: "list", Paper: Paper{Size: "60x40mm", Margin: "2mm"},
		Body: `{{range .records}}<div class="label">{{qrcode (link .)}}<b>{{.code}}</b>{{pagebreak}}</div>{{end}}`})
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Render(Input{Records: []Record{{"id": "1", "code": "A-1"}, {"id": "2", "code": "A-2"}}, Now: now},
		Options{BaseURL: "https://x.test", App: "asset", Object: "asset"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "size: 60mm 40mm;") || strings.Count(out, `class="zk-qrcode"`) != 2 || !strings.Contains(out, "<b>A-2</b>") {
		t.Errorf("输出 = %.600s", out)
	}
	if strings.Contains(out, `class="zk-watermark"`) {
		t.Error("无水印时不应输出水印")
	}
}

func TestPaperCSS(t *testing.T) {
	cases := map[Paper]string{
		{Size: "A5", Orientation: "landscape"}:       "size: A5 landscape; margin: 10mm;",
		{Size: "100x50mm", Orientation: "landscape"}: "size: 50mm 100mm;",
		{Size: "Letter", Margin: "0"}:                "size: Letter portrait; margin: 0;",
		{}:                                           "size: A4 portrait; margin: 10mm;",
		{Size: "A3", Orientation: "portrait", Margin: "1cm"}: "size: A3 portrait; margin: 1cm;",
	}
	for p, want := range cases {
		got, err := pageCSS(p)
		if err != nil || !strings.Contains(got, want) {
			t.Errorf("%+v: %q, %v；期望包含 %q", p, got, err, want)
		}
	}
	for _, p := range []Paper{{Size: "B9"}, {Size: "A4", Orientation: "up"}, {Margin: "1em; color:red"}, {Size: "0x10mm"}} {
		if _, err := pageCSS(p); err == nil {
			t.Errorf("%+v 应报错", p)
		}
	}
}

func TestSanitize(t *testing.T) {
	c, err := Compile(Template{Name: "x", Mode: "list", Body: `{{.company}}` +
		`<script>alert(1)</script><img src="https://evil.test/x.png"><img src="x" onerror="alert(1)">` +
		`<img alt="ok" src="data:image/png;base64,iVBORw0KGgo="><a href="javascript:alert(1)">x</a>` +
		`<link rel="stylesheet" href="https://evil.test/a.css"><iframe src="https://evil.test"></iframe>` +
		`<div class="zk-sign" style="text-align: right; background: url(https://evil.test/a.png); width: 30%">签字</div>` +
		`<table><tr><td colspan="2" style="border: 1px solid #333">x</td></tr></table>` +
		`<p onclick="x()">段落</p>`})
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Render(Input{Now: now}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	body := out[strings.Index(out, "<body>"):]
	for _, bad := range []string{"<script", "alert(1)", "evil.test", "onerror", "onclick", "javascript:", "<link", "<iframe", "url("} {
		if strings.Contains(body, bad) {
			t.Errorf("清洗后仍含 %q：%s", bad, body)
		}
	}
	for _, good := range []string{`src="data:image/png;base64,iVBORw0KGgo="`, `class="zk-sign"`, "text-align: right", "width: 30%",
		`colspan="2"`, "border: 1px solid #333", "<p>段落</p>"} {
		if !strings.Contains(body, good) {
			t.Errorf("清洗后缺少 %q：%s", good, body)
		}
	}
}

func TestRenderTooLarge(t *testing.T) {
	c, err := Compile(Template{Name: "x", Mode: "record", Body: `<p>{{.record.text}}</p>`})
	if err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("字", 400_000) // 1.2 MB
	recs := []Record{{"text": big}, {"text": big}, {"text": big}, {"text": big}, {"text": big}}
	if _, err := c.Render(Input{Records: recs, Now: now}, Options{}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v，期望 ErrTooLarge", err)
	}
	if _, err := c.Render(Input{Records: recs[:1], Now: now}, Options{MaxBytes: 1000}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("MaxBytes：err = %v", err)
	}
	if _, err := c.Render(Input{Records: recs[:1], Now: now}, Options{}); err != nil {
		t.Errorf("1.2MB 应可渲染：%v", err)
	}
}

func TestCompileErrors(t *testing.T) {
	for _, tpl := range []Template{
		{Name: "a", Mode: "record", Body: "{{.record.x"},
		{Name: "a", Mode: "record", Body: "{{nosuchfunc 1}}"},
		{Name: "a", Mode: "page", Body: "x"},
		{Name: "a", Mode: "record", Body: "x", CSS: "@import 'a.css';"},
		{Name: "a", Mode: "record", Body: "x", Watermark: "{{"},
		{Name: "a", Mode: "record", Body: strings.Repeat("x", 64*1024+1)},
		{Name: "a", Mode: "record", Body: "x", Paper: Paper{Size: "B9"}},
	} {
		if _, err := Compile(tpl); err == nil {
			t.Errorf("%+v 应编译失败", tpl.Body[:min(len(tpl.Body), 20)])
		}
	}
}

func TestCheckCSS(t *testing.T) {
	ok := []string{"", "h1{font-size:20px}", `.logo{background:url("data:image/png;base64,AAAA")}`, "table{border-collapse:collapse}"}
	for _, s := range ok {
		if err := CheckCSS(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	bad := []string{"@import url(a.css);", "@IMPORT 'x'", "a{background:url(https://x/a.png)}", "a{background:URL( 'http://x' )}",
		"</style><script>alert(1)</script>", "a{width:expression(alert(1))}", strings.Repeat("a", 16*1024+1)}
	for _, s := range bad {
		if err := CheckCSS(s); err == nil {
			t.Errorf("%.40q 应被拒绝", s)
		}
	}
}

func TestFieldRefsAndValidate(t *testing.T) {
	refs, err := FieldRefs(`{{.record.code}}{{if .record.status}}{{label "status" .record.status}}{{end}}` +
		`{{with .record.supplier}}{{.title}}{{end}}{{.record.supplier.title}}{{range $i, $l := .lines.lines}}{{$l.qty}}{{end}}{{money .record.total}}`)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"code", "status", "supplier", "total"}; !reflect.DeepEqual(refs, want) {
		t.Errorf("refs = %v", refs)
	}
	if err := Validate("{{rmb .record.total}}{{qrcode (link .record)}}"); err != nil {
		t.Error(err)
	}
	if err := Validate("{{bogus .x}}"); err == nil {
		t.Error("未知函数应报错")
	}
}

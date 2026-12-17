package adapt

import (
	"slices"

	"github.com/zeokeel/zeokeel/internal/data/printtpl"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

func TestPrintTemplatesModel(t *testing.T) {
	app := &dsl.App{PrintTemplates: []*dsl.PrintTemplate{
		{Header: dsl.Header{Metadata: dsl.Metadata{Name: "po", ID: "prt_1", Title: "采购订单"}}, Spec: dsl.PrintTemplateSpec{
			Object: "purchase_order", Paper: &dsl.PrintPaper{Size: "A5", Orientation: "landscape", Margin: "8mm"},
			Expand: []string{"supplier"}, Lines: []string{"lines"}, CSS: "h1{}", Body: "<h1></h1>", Watermark: "w", Roles: []string{"buyer"}}},
		{Header: dsl.Header{Metadata: dsl.Metadata{Name: "label", Title: "标签"}}, Spec: dsl.PrintTemplateSpec{Object: "asset", Mode: "list", Body: "x"}},
	}}
	got := printTemplates(app)
	if len(got) != 2 {
		t.Fatalf("got %d", len(got))
	}
	p := got[0]
	if p.ID != "prt_1" || p.Name != "po" || p.Title != "采购订单" || p.Object != "purchase_order" || p.Mode != "record" ||
		p.PaperSize != "A5" || p.Orientation != "landscape" || p.Margin != "8mm" || p.Expand[0] != "supplier" ||
		p.Lines[0] != "lines" || p.CSS != "h1{}" || p.Body != "<h1></h1>" || p.Watermark != "w" || p.Roles[0] != "buyer" {
		t.Fatalf("po = %+v", p)
	}
	if got[1].Mode != "list" || got[1].PaperSize != "" {
		t.Fatalf("label = %+v", got[1])
	}
}

const printLabelSrc = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: inv, title: 进销存}
spec: {timezone: Asia/Shanghai}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: order, title: 订单}
spec:
  titleField: code
  schema:
    type: object
    properties:
      code: {type: string, title: 单号}
      status: {type: string, title: 状态, oneOf: [{const: draft, title: 草稿}, {const: done, title: 完成}]}
  relations:
    lines: {object: order_line, field: order, title: 明细, composition: true}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: order_line, title: 明细}
spec:
  titleField: item
  schema:
    type: object
    properties:
      item: {type: string, title: 物料}
      unit: {type: string, title: 单位, enum: [pcs, box]}
      order: {type: string, format: uuid, title: 订单, x-zeokeel-ref: {object: order, onDelete: cascade}}
---
apiVersion: paas.example.com/v1
kind: PrintTemplate
metadata: {name: order_print, title: 订单}
spec:
  object: order
  lines: [lines]
  body: "{{label \"status\" .record.status}}"
`

func TestPrintTemplatesLabels(t *testing.T) {
	r := dsl.ValidateSource([]byte(printLabelSrc), dsl.Options{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	got := printTemplates(r.App)
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	l := got[0].Labels
	if l["status"]["draft"] != "草稿" || l["status"]["done"] != "完成" || l["lines.unit"]["box"] != "box" || len(l["code"]) != 0 {
		t.Fatalf("Labels = %+v", l)
	}
}

// printtpl 的函数表与 DSL 校验解析模板所用的函数名一致。
func TestPrintFuncNamesMatchDSL(t *testing.T) {
	want := slices.Sorted(slices.Values(dsl.PrintFuncNames))
	if got := printtpl.FuncNames(); !slices.Equal(got, want) {
		t.Fatalf("printtpl %v，dsl %v", got, want)
	}
}

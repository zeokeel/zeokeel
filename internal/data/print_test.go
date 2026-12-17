package data

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

func TestPrintIDs(t *testing.T) {
	a, b := "01900000-0000-7000-8000-0000000000a1", "01900000-0000-7000-8000-0000000000a2"
	got, err := printIDs([]string{a, b, a})
	if err != nil || !slices.Equal(got, []string{a, b}) {
		t.Fatalf("got %v %v", got, err)
	}
	for _, bad := range [][]string{nil, {"x"}} {
		if _, err := printIDs(bad); contract.AsError(err).Code != contract.CodeInvalidInput {
			t.Fatalf("%v: %v", bad, err)
		}
	}
	many := make([]string, 201)
	for i := range many {
		many[i] = a
	}
	if _, err := printIDs(many); err == nil {
		t.Fatal("超过 200 条应报错")
	}
}

// 模板中 .record.<ref>.<字段>（title、id 以外）需要额外的投影；只限 expand 中的关联字段与目标对象存在的字段。
func TestPrintRefProjections(t *testing.T) {
	app := &model.App{Objects: []*model.Object{
		{Name: "supplier", TitleField: "name", Fields: []*model.Field{{Name: "name", Type: model.TypeText}, {Name: "phone", Type: model.TypeText}, {Name: "addr", Type: model.TypeText}}},
		{Name: "po", Fields: []*model.Field{{Name: "supplier", Type: model.TypeRef, Ref: &model.Ref{Object: "supplier"}}, {Name: "title", Type: model.TypeText}}},
	}}
	tpl := &model.PrintTemplate{Object: "po", Expand: []string{"supplier"},
		Body: `{{.record.supplier.title}} {{.record.supplier.phone}} {{.record.supplier.nope}} {{.record.title}} {{range .records}}{{.supplier.addr}}{{end}}`}
	got := printRefProjections(app, app.Object("po"), tpl)
	if !slices.Equal(got, []string{"supplier.addr", "supplier.phone"}) {
		t.Fatalf("got %v", got)
	}
}

func TestPrintInputSchema(t *testing.T) {
	o := &model.Object{Name: "po"}
	app := &model.App{PrintTemplates: []*model.PrintTemplate{{Name: "a", Object: "po"}, {Name: "b", Object: "x"}, {Name: "c", Object: "po"}}}
	var s map[string]any
	if err := json.Unmarshal(printInputSchema(app, o), &s); err != nil {
		t.Fatal(err)
	}
	enum := s["properties"].(map[string]any)["template"].(map[string]any)["enum"].([]any)
	if len(enum) != 2 || enum[0] != "a" || enum[1] != "c" {
		t.Fatalf("enum = %v", enum)
	}
}

// 能力示例：用对象的第一个模板与示例记录 ID（能力注册要求至少一个示例）。
func TestPrintExamples(t *testing.T) {
	o := &model.Object{Name: "po"}
	app := &model.App{PrintTemplates: []*model.PrintTemplate{{Name: "b", Object: "x"}, {Name: "po_print", Title: "采购订单", Object: "po"}}}
	ex := printExamples(app, o)
	if len(ex) != 1 {
		t.Fatalf("examples = %v", ex)
	}
	var in map[string]any
	if err := json.Unmarshal(ex[0].Input, &in); err != nil {
		t.Fatal(err)
	}
	if in["template"] != "po_print" || len(in["ids"].([]any)) != 1 {
		t.Fatalf("input = %v", in)
	}
}

// PDF 不可用是可预期的业务状态，不是平台缺陷：retryable 为 true，界面显示原因（ADR-041 把不可重试的 unavailable 显示为内部错误）。
func TestPDFUnavailable(t *testing.T) {
	e := pdfUnavailable("未配置 PDF 转换服务", errors.New("x"))
	if e.Code != contract.CodeUnavailable || !e.Retryable || e.Message != "未配置 PDF 转换服务" {
		t.Fatalf("e = %+v", e)
	}
	if e := pdfUnavailable("m", nil); !e.Retryable {
		t.Fatal("应可重试")
	}
}

package data

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

func compositeObj() *model.Object {
	line := &model.Object{Name: "order_line", Title: "订单明细", Fields: []*model.Field{
		{Name: "order", Type: model.TypeRef, Ref: &model.Ref{Object: "purchase_order", OnDelete: "cascade"}},
		{Name: "qty", Type: model.TypeDecimal},
	}}
	o := &model.Object{Name: "purchase_order", Title: "采购订单", Fields: []*model.Field{{Name: "title", Type: model.TypeText}}}
	rel := &model.Composition{Name: "lines", Title: "订单明细", Parent: o, ParentName: o.Name, Child: line, ChildName: line.Name, FK: "order", Max: 3}
	o.Compositions = []*model.Composition{rel}
	line.Parent = rel
	return o
}

func decodeArgsMap(t *testing.T, s string) map[string]any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// splitComposite 拆出组成数组；create 不接受 id / _delete；update 支持补丁语义（ADR-061）。
func TestSplitComposite(t *testing.T) {
	o := compositeObj()
	args := decodeArgsMap(t, `{"title":"t","lines":[{"qty":"1"},{"qty":"2"}]}`)
	in, err := splitComposite(o, args, false)
	if err != nil || len(in) != 1 || len(in[0].items) != 2 || in[0].items[1].index != 1 || args["lines"] != nil || args["title"] != "t" {
		t.Fatalf("%+v %v %v", in, args, err)
	}
	if _, err := splitComposite(o, decodeArgsMap(t, `{"lines":[{"qty":"1"},{"qty":"1"},{"qty":"1"},{"qty":"1"}]}`), false); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("超过 maxItems：%v", err)
	}
	if _, err := splitComposite(o, decodeArgsMap(t, `{"lines":[{"id":"01900000-0000-7000-8000-000000000001","qty":"1"}]}`), false); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("create 不接受 id：%v", err)
	}
	if _, err := splitComposite(o, decodeArgsMap(t, `{"lines":"x"}`), false); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("非数组：%v", err)
	}
	in, err = splitComposite(o, decodeArgsMap(t, `{"lines":[
		{"id":"01900000-0000-7000-8000-000000000001","row_version":2,"qty":"5"},
		{"id":"01900000-0000-7000-8000-000000000002","_delete":true},
		{"qty":"9"}]}`), true)
	if err != nil {
		t.Fatal(err)
	}
	it := in[0].items
	if it[0].id == nil || *it[0].rowVersion != 2 || it[0].values["qty"] != "5" || it[0].values["id"] != nil ||
		!it[1].del || it[2].id != nil || it[2].values["qty"] != "9" {
		t.Fatalf("items = %+v", it)
	}
	if _, err := splitComposite(o, decodeArgsMap(t, `{"lines":[{"_delete":true}]}`), true); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("_delete 需要 id：%v", err)
	}
	big := `{"lines":[` + strings.Repeat(`{"qty":"1"},`, maxCompositeItems) + `{"qty":"1"}]}`
	o.Compositions[0].Max = 1000
	if _, err := splitComposite(o, decodeArgsMap(t, big), true); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("单请求上限：%v", err)
	}
}

// 明细错误的路径为 <关系>[i].<字段>，消息带业务行号（ADR-061）。
func TestChildErr(t *testing.T) {
	rel := compositeObj().Compositions[0]
	e := contract.Errorf(contract.CodeValidationFailed, "校验失败：数量必须大于 0")
	e.FieldErrors = []contract.FieldError{{Field: "qty", Reason: "FieldValueInvalid", Message: "数量必须大于 0"}, {Field: "", Message: "x"}}
	got := contract.AsError(childErr(e, rel, 2))
	if got.FieldErrors[0].Field != "lines[2].qty" || got.FieldErrors[1].Field != "lines[2]" || !strings.HasPrefix(got.Message, "订单明细第 3 行：") {
		t.Fatalf("%+v", got)
	}
	plain := contract.AsError(childErr(contract.Errorf(contract.CodeForbidden, "无权写入字段: cost"), rel, 0))
	if plain.Code != contract.CodeForbidden || len(plain.FieldErrors) != 1 || plain.FieldErrors[0].Field != "lines[0]" {
		t.Fatalf("%+v", plain)
	}
	if childErrPath("lines", 3, "qty") != "lines[3].qty" || childErrPath("lines", 3, "") != "lines[3]" {
		t.Fatal("childErrPath")
	}
}

// 父对象的 create / update inputSchema 嵌入明细数组；超过 8 KB 时明细项降级（第 10.4.3 节）。
func TestCompositeInputSchema(t *testing.T) {
	o := compositeObj()
	line := o.Compositions[0].Child
	line.CreateInput = json.RawMessage(`{"type":"object","properties":{"order":{"type":"string"},"qty":{"type":"string"},"idempotency_key":{"type":"string"}},"required":["order","qty"],"additionalProperties":false}`)
	line.UpdateInput = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"row_version":{"type":"integer"},"order":{"type":"string"},"qty":{"type":"string"}},"required":["id","row_version"],"additionalProperties":false}`)
	o.Compositions[0].Min = 1
	raw := json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"}},"additionalProperties":false}`)
	app := &model.App{Key: "crm"}
	var c map[string]any
	_ = json.Unmarshal(compositeInputSchema(app, o, raw, false), &c)
	lines := c["properties"].(map[string]any)["lines"].(map[string]any)
	item := lines["items"].(map[string]any)
	props := item["properties"].(map[string]any)
	if lines["minItems"] != 1.0 || lines["maxItems"] != 3.0 || props["order"] != nil || props["idempotency_key"] != nil || props["qty"] == nil ||
		len(item["required"].([]any)) != 1 {
		t.Fatalf("create = %v", lines)
	}
	var u map[string]any
	_ = json.Unmarshal(compositeInputSchema(app, o, raw, true), &u)
	ul := u["properties"].(map[string]any)["lines"].(map[string]any)
	uitem := ul["items"].(map[string]any)
	if ul["minItems"] != nil || uitem["required"] != nil || uitem["properties"].(map[string]any)["_delete"] == nil {
		t.Fatalf("update = %v", ul)
	}
	// 超过 8 KB：降级
	big := map[string]any{}
	for i := 0; i < 200; i++ {
		big[strings.Repeat("f", 10)+string(rune('a'+i%26))+strings.Repeat("x", i%7)+json.Number(strings.Repeat("1", 1+i/26)).String()] = map[string]any{"type": "string", "description": strings.Repeat("说明", 10)}
	}
	b, _ := json.Marshal(map[string]any{"type": "object", "properties": big})
	line.CreateInput = b
	out := compositeInputSchema(app, o, raw, false)
	if len(out) > maxInputSchema {
		t.Fatalf("降级后仍超过 8 KB：%d", len(out))
	}
	_ = json.Unmarshal(out, &c)
	lines = c["properties"].(map[string]any)["lines"].(map[string]any)
	if !strings.Contains(lines["description"].(string), "crm.order_line.describe") {
		t.Fatalf("降级 = %v", lines)
	}
}

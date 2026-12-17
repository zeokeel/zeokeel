package dsl

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func oppObject(t *testing.T) *Object {
	t.Helper()
	docs, ds := Parse([]byte(m1App))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	return docs[2].Resource.(*Object)
}

func decodeMap(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func prop(m map[string]any, name string) map[string]any {
	p, _ := m["properties"].(map[string]any)[name].(map[string]any)
	return p
}

func TestCreateInputSchema(t *testing.T) {
	o := oppObject(t)
	s, err := CreateInputSchema(o, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, s.JSON)
	if m["$schema"] != JSONSchemaDialect || m["type"] != "object" || m["additionalProperties"] != false {
		t.Fatalf("%s", s.JSON)
	}
	if fmt.Sprint(m["required"]) != "[name customer]" {
		t.Fatalf("required = %v", m["required"])
	}
	amount := prop(m, "amount")
	if amount["type"] != "string" || amount["pattern"] != `^-?\d+(\.\d+)?$` {
		t.Fatalf("money: %v", amount)
	}
	if c := prop(m, "customer"); c["format"] != "uuid" || c["x-zeokeel-ref"] != nil {
		t.Fatalf("ref: %v", c)
	}
	if st := prop(m, "stage"); fmt.Sprint(st["enum"]) != "[lead won lost]" {
		t.Fatalf("enum: %v", st)
	}
	if prop(m, "idempotency_key")["maxLength"] != float64(128) {
		t.Fatal("idempotency_key")
	}
	if prop(m, "rate")["type"] != "number" {
		t.Fatal("type: number 推断的 decimal 以数字表示")
	}
	// 键顺序与 DSL 一致
	if i, j := strings.Index(string(s.JSON), `"name"`), strings.Index(string(s.JSON), `"customer"`); i < 0 || i > j {
		t.Fatal("属性顺序")
	}
}

func TestCreateInputExcludesComputedAndState(t *testing.T) {
	src := replace(m1App, "      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}",
		`      won: {type: string, title: 合计, readOnly: true, x-zeokeel-type: money, x-zeokeel-formula: "1.0"}
      no: {type: string, title: 编号, readOnly: true, x-zeokeel-type: autonumber, x-zeokeel-autonumber: {format: "N{seq:3}"}}`)
	src = replace(src, "  indexes:\n", "  stateMachine:\n    field: stage\n    initial: lead\n    transitions:\n      - {name: win, title: 赢单, from: [lead], to: won, requiredFields: [close_date], input: {type: object, required: [why], properties: {why: {type: string, title: 原因}}}}\n  indexes:\n")
	docs, _ := Parse([]byte(src))
	o := docs[2].Resource.(*Object)
	s, err := CreateInputSchema(o, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, s.JSON)
	for _, f := range []string{"won", "no", "stage"} {
		if prop(m, f) != nil {
			t.Errorf("%s 不应出现在 create 输入中", f)
		}
	}
	u, _ := UpdateInputSchema(o, nil)
	um := decodeMap(t, u.JSON)
	if fmt.Sprint(um["required"]) != "[id row_version]" || prop(um, "name") == nil || prop(um, "stage") != nil {
		t.Fatalf("update: %s", u.JSON)
	}
	tr, err := TransitionInputSchema(o, &o.Spec.StateMachine.Transitions[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	tm := decodeMap(t, tr.JSON)
	if fmt.Sprint(tm["required"]) != "[id row_version close_date why]" || prop(tm, "comment") == nil || prop(tm, "amount") != nil {
		t.Fatalf("transition: %s", tr.JSON)
	}
}

func TestInputSchemaAliasesAndDescriptions(t *testing.T) {
	o := oppObject(t)
	o.Field("name").Description = "商机的名字"
	s, err := CreateInputSchema(o, []FieldAlias{{Old: "title", New: "name"}})
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, s.JSON)
	al := prop(m, "title")
	if al["deprecated"] != true || !strings.Contains(al["description"].(string), "已更名为 name") {
		t.Fatalf("别名: %v", al)
	}
	if d := prop(m, "name")["description"].(string); !strings.Contains(d, "商机名称") || !strings.Contains(d, "商机的名字") {
		t.Fatalf("description = %q", d)
	}
	if d := prop(m, "stage")["description"]; d == nil {
		t.Fatal("枚举字段应有描述")
	}
	cust := decodeMap(t, mustCreate(t, customerObject(t)).JSON)
	if d := prop(cust, "level")["description"].(string); !strings.Contains(d, "A=重点") {
		t.Fatalf("枚举含义: %q", d)
	}
}

func customerObject(t *testing.T) *Object {
	docs, _ := Parse([]byte(m1App))
	return docs[1].Resource.(*Object)
}

func mustCreate(t *testing.T, o *Object) *InputSchema {
	s, err := CreateInputSchema(o, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestInputSchemaSizeLimit(t *testing.T) {
	o := oppObject(t)
	long := strings.Repeat("说明", 60)
	for i := 0; i < 30; i++ {
		f := &Schema{Type: "string", Title: fmt.Sprintf("字段%d", i), Description: long}
		o.Spec.Schema.Properties = append(o.Spec.Schema.Properties, Property{Name: fmt.Sprintf("f%d", i), Schema: f})
	}
	s, err := CreateInputSchema(o, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !s.DescriptionsStripped || len(s.JSON) > MaxInputSchemaBytes || s.Details["f1"] == "" {
		t.Fatalf("超过 8 KB 时应去掉字段描述：stripped=%v len=%d", s.DescriptionsStripped, len(s.JSON))
	}
	for i := 0; i < 200; i++ {
		f := &Schema{Type: "string", Title: strings.Repeat("标", 10)}
		o.Spec.Schema.Properties = append(o.Spec.Schema.Properties, Property{Name: fmt.Sprintf("g%d", i), Schema: f})
	}
	if _, err := CreateInputSchema(o, nil); !errors.Is(err, ErrInputSchemaTooLarge) {
		t.Fatalf("仍超过 8 KB 应报错: %v", err)
	}
}

func TestRecordOutputSchema(t *testing.T) {
	o := oppObject(t)
	b, err := RecordOutputSchema(o)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, b)
	if m["required"] != nil || m["additionalProperties"] != nil {
		t.Fatal("输出 Schema 全部可选、不设 additionalProperties")
	}
	for _, f := range []string{"id", "row_version", "created_at", "owner_id", "name", "amount", "customer", "_truncated"} {
		if prop(m, f) == nil {
			t.Errorf("缺少 %s", f)
		}
	}
	if prop(m, "_calc_rev") != nil {
		t.Error("_calc_rev 不对外")
	}
	if prop(m, "customer")["anyOf"] == nil {
		t.Error("ref 字段可以是 ID 或展开后的 {id, title}")
	}
	if n := len(prop(m, "customer")["anyOf"].([]any)); n != 2 {
		t.Errorf("同应用引用 anyOf 应为 2 项：%d", n)
	}
	// 跨应用引用无权读取时展开为 null（第 5.5.3 节）
	o.Spec.Schema.Properties.Get("customer").XRef = &RefSpec{Object: "employee", App: "hr"}
	b, _ = RecordOutputSchema(o)
	alts := prop(decodeMap(t, b), "customer")["anyOf"].([]any)
	if len(alts) != 3 || alts[2].(map[string]any)["type"] != "null" {
		t.Errorf("跨应用引用 anyOf = %v", alts)
	}
}

func TestActionInputSchema(t *testing.T) {
	a := &Action{Spec: ActionSpec{Object: "opportunity", Kind: "mutation", Input: &Schema{Type: "object",
		Properties: Properties{{Name: "x", Schema: &Schema{Type: "boolean", Title: "X"}}}}}}
	s, err := ActionInputSchema(a)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, s.JSON)
	if prop(m, "id") == nil || prop(m, "x") == nil || prop(m, "idempotency_key") == nil || fmt.Sprint(m["required"]) != "[id]" {
		t.Fatalf("%s", s.JSON)
	}
	a.Spec.Object, a.Spec.Kind = "", "query"
	s, _ = ActionInputSchema(a)
	m = decodeMap(t, s.JSON)
	if prop(m, "id") != nil || prop(m, "idempotency_key") != nil {
		t.Fatalf("应用级 query 动作：%s", s.JSON)
	}
}

// 有默认值（常量或运行时默认值）的必填字段在 create 输入中不是必填：未传时由写入管道第 7 步填充（第 10.4.3 节）。
func TestCreateInputDefaultedNotRequired(t *testing.T) {
	src := replace(m1App, "    required: [name, customer]", "    required: [name, customer, close_date, stage]")
	src = replace(src, "close_date: {type: string, format: date, title: 预计成交日期,", `close_date: {type: string, format: date, title: 预计成交日期, default: "$today",`)
	src = replace(src, "stage: {type: string, title: 阶段, enum: [lead, won, lost],", "stage: {type: string, title: 阶段, enum: [lead, won, lost], default: lead,")
	docs, ds := Parse([]byte(src))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	o := docs[2].Resource.(*Object)
	s, err := CreateInputSchema(o, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, s.JSON)
	if fmt.Sprint(m["required"]) != "[name customer]" {
		t.Fatalf("required = %v", m["required"])
	}
	if prop(m, "stage")["default"] != "lead" || prop(m, "close_date") == nil {
		t.Fatalf("%s", s.JSON)
	}
}

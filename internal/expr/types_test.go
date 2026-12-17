package expr

import (
	"encoding/json"
	"testing"
	"time"
)

func TestLogicalTypeKnown(t *testing.T) {
	// 第 5.5.4 节表中的每个逻辑类型都有 CEL 类型
	for _, lt := range []string{"text", "longtext", "richtext", "integer", "decimal", "money", "percent",
		"boolean", "date", "datetime", "time", "enum", "multienum", "user", "multiuser", "department",
		"ref", "multiref", "file", "multifile", "email", "phone", "url", "json", "autonumber"} {
		if _, err := celTypeOf(lt); err != nil {
			t.Errorf("%s: %v", lt, err)
		}
	}
	if _, err := celTypeOf("nope"); err == nil {
		t.Error("未知逻辑类型应报错")
	}
}

func TestSystemFields(t *testing.T) {
	want := map[string]string{"id": "ref", "created_at": "datetime", "created_by": "user", "updated_at": "datetime",
		"updated_by": "user", "owner_id": "user", "row_version": "integer", "deleted_at": "datetime", "deleted_by": "user"}
	got := SystemFields()
	if len(got) != len(want) {
		t.Fatalf("系统列数量 %d", len(got))
	}
	for _, f := range got {
		if want[f.Name] != f.Type {
			t.Errorf("%s: %s", f.Name, f.Type)
		}
	}
}

func TestRecordValueNormalizes(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	r := &Record{Name: "deal", Fields: []Field{
		{Name: "name", Type: "text"}, {Name: "qty", Type: "integer"}, {Name: "amount", Type: "money"},
		{Name: "rate", Type: "percent"}, {Name: "ok", Type: "boolean"}, {Name: "d", Type: "date"},
		{Name: "dt", Type: "datetime"}, {Name: "tags", Type: "multienum"}, {Name: "meta", Type: "json"},
		{Name: "gone", Type: "text"},
	}}
	raw := map[string]any{
		"name": "a", "qty": json.Number("3"), "amount": "12.50", "rate": 0.25, "ok": true,
		"d": "2026-12-10", "dt": "2026-12-10T01:02:03Z", "tags": []any{"x", "y"},
		"meta": map[string]any{"k": 1.0}, "gone": nil,
	}
	v, err := r.Value(raw, loc)
	if err != nil {
		t.Fatal(err)
	}
	if v["qty"] != int64(3) || v["amount"] != 12.5 || v["rate"] != 0.25 || v["ok"] != true || v["name"] != "a" {
		t.Fatalf("标量转换错误: %#v", v)
	}
	if d := v["d"].(time.Time); !d.Equal(time.Date(2026, 12, 10, 0, 0, 0, 0, loc)) {
		t.Fatalf("date: %v", d)
	}
	if dt := v["dt"].(time.Time); !dt.Equal(time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC)) {
		t.Fatalf("datetime: %v", dt)
	}
	if tags := v["tags"].([]string); len(tags) != 2 || tags[1] != "y" {
		t.Fatalf("tags: %v", tags)
	}
	if _, ok := v["gone"]; ok {
		t.Fatal("NULL 字段不应出现（第 5.15.1 节）")
	}
	if _, err := r.Value(map[string]any{"qty": "x"}, loc); err == nil {
		t.Fatal("integer 非数字应报错")
	}
	if _, err := r.Value(map[string]any{"zzz": 1}, loc); err == nil {
		t.Fatal("未知字段应报错")
	}
	if _, err := r.Value(map[string]any{"qty": 1.5}, loc); err == nil {
		t.Fatal("integer 非整数应报错")
	}
	if v, _ := r.Value(map[string]any{"qty": 7, "amount": 3}, loc); v["qty"] != int64(7) || v["amount"] != 3.0 {
		t.Fatalf("Go 数值: %#v", v)
	}
}

func TestFieldValue(t *testing.T) {
	v, err := FieldValue(Field{Name: "x", Type: "decimal"}, "1.5", time.UTC)
	if err != nil || v != 1.5 {
		t.Fatalf("%v %v", v, err)
	}
	if v, err := FieldValue(Field{Name: "x", Type: "text"}, nil, time.UTC); err != nil || v != nil {
		t.Fatalf("nil: %v %v", v, err)
	}
}

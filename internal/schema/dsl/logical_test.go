package dsl

import "testing"

func TestInferLogicalType(t *testing.T) {
	cases := []struct {
		s    Schema
		want LogicalType
		ok   bool
	}{
		{Schema{Type: "string"}, TypeText, true},
		{Schema{Type: "string", Format: "date"}, TypeDate, true},
		{Schema{Type: "string", Format: "date-time"}, TypeDatetime, true},
		{Schema{Type: "string", Format: "time"}, TypeTime, true},
		{Schema{Type: "string", Format: "email"}, TypeEmail, true},
		{Schema{Type: "string", Format: "uri"}, TypeURL, true},
		{Schema{Type: "string", Format: "uuid", XRef: &RefSpec{Object: "c"}}, TypeRef, true},
		{Schema{Type: "string", Format: "uuid"}, "", false},
		{Schema{Type: "string", OneOf: []EnumOption{{Const: "a"}}}, TypeEnum, true},
		{Schema{Type: "string", Enum: []any{"a"}}, TypeEnum, true},
		{Schema{Type: "integer"}, TypeInteger, true},
		{Schema{Type: "number"}, TypeDecimal, true},
		{Schema{Type: "boolean"}, TypeBoolean, true},
		{Schema{Type: "array"}, "", false},
		{Schema{Type: "object"}, TypeJSON, true},
		{Schema{Type: "number", XType: TypePercent}, TypePercent, true},
		{Schema{}, "", false},
	}
	for i, c := range cases {
		got, ok := c.s.LogicalType()
		if got != c.want || ok != c.ok {
			t.Errorf("#%d: %q %v; want %q %v", i, got, ok, c.want, c.ok)
		}
	}
}

func TestLogicalTypeInfo(t *testing.T) {
	if len(AllLogicalTypes) != 25 {
		t.Fatalf("第 5.5.4 节共 25 种逻辑类型，实际 %d", len(AllLogicalTypes))
	}
	for _, lt := range AllLogicalTypes {
		if _, ok := LogicalTypes[lt]; !ok {
			t.Errorf("%s 缺少类型信息", lt)
		}
	}
	if LogicalTypes[TypeMoney].JSONType != "string" || LogicalTypes[TypeMultiuser].CELType != "list(string)" {
		t.Fatal("类型表")
	}
}

func TestPGType(t *testing.T) {
	i := func(n int) *int { return &n }
	cases := []struct {
		s    Schema
		want string
	}{
		{Schema{Type: "string", XType: TypeMoney}, "numeric(18,2)"},
		{Schema{Type: "string", XType: TypeMoney, XPrecision: i(20), XScale: i(4)}, "numeric(20,4)"},
		{Schema{Type: "number"}, "numeric(18,6)"},
		{Schema{Type: "string", XType: TypeDecimal, XPrecision: i(10), XScale: i(3)}, "numeric(10,3)"},
		{Schema{Type: "number", XType: TypePercent}, "numeric(9,6)"},
		{Schema{Type: "integer"}, "bigint"},
		{Schema{Type: "string"}, "text"},
		{Schema{Type: "string", Format: "date"}, "date"},
		{Schema{Type: "string", Format: "date-time"}, "timestamptz"},
		{Schema{Type: "string", Format: "time"}, "time"},
		{Schema{Type: "string", Format: "uuid", XType: TypeUser}, "uuid"},
		{Schema{Type: "array", XType: TypeMultienum}, "text[]"},
		{Schema{Type: "array", XType: TypeMultiuser}, "uuid[]"},
		{Schema{Type: "array", XType: TypeMultiref}, ""},
		{Schema{Type: "array", XType: TypeMultifile}, ""},
		{Schema{Type: "object"}, "jsonb"},
		{Schema{Type: "boolean"}, "boolean"},
	}
	for i, c := range cases {
		if got := c.s.PGType(); got != c.want {
			t.Errorf("#%d: %q want %q", i, got, c.want)
		}
	}
}

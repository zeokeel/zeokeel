package query

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

// decodeValueSlow 是通用解码（UseNumber），作为快速路径的对照。
func decodeValueSlow(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

// 标量快速路径与通用解码结果一致（ADR-540）。
func TestDecodeValueFastPathEquivalent(t *testing.T) {
	for _, in := range []string{
		``, `null`, `true`, `false`, `0`, `-1`, `12.50`, `1e+21`, `-0.000001`, `123456789012345678901234567890`,
		`""`, `"abc"`, `"工单 0000001"`, `"2026-12-01"`, `"2026-12-01T08:00:00+08:00"`, `"a\"b"`, `"a\\b"`, `"\u0001"`,
		`"tab\there"`, `[]`, `[1,"a",null]`, `{}`, `{"id": "x", "n": 1.5}`, ` "lead space"`, `"trailing" `,
	} {
		want, werr := decodeValueSlow(json.RawMessage(in))
		got, gerr := decodeValue(json.RawMessage(in))
		if (werr == nil) != (gerr == nil) || !reflect.DeepEqual(got, want) {
			t.Errorf("%q：快速路径 %#v (%v)，通用解码 %#v (%v)", in, got, gerr, want, werr)
		}
	}
	for _, bad := range []string{`"unterminated`, `tru`, `{`, `nul`} {
		if _, err := decodeValue(json.RawMessage(bad)); err == nil {
			t.Errorf("%q 应报错", bad)
		}
	}
}

func BenchmarkDecodeValue(b *testing.B) {
	vals := []json.RawMessage{[]byte(`"工单 0000001"`), []byte(`12.50`), []byte(`"2026-12-01"`), []byte(`null`), []byte(`"01900000-0000-7000-8000-000000000009"`)}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if _, err := decodeValue(vals[i%len(vals)]); err != nil {
			b.Fatal(err)
		}
	}
}

// 标量（字符串、数字、布尔、null）不经通用解码器：每个值至多 2 次分配（字符串数据与装入 any，ADR-540）。
func TestDecodeValueScalarAllocs(t *testing.T) {
	for _, in := range []string{`"工单 0000001"`, `12.50`, `null`, `true`, `"2026-12-01"`} {
		raw := json.RawMessage(in)
		if n := testing.AllocsPerRun(100, func() { _, _ = decodeValue(raw) }); n > 2 {
			t.Errorf("%s：每次 %.0f 次分配", in, n)
		}
	}
}

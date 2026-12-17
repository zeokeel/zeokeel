package conformance

import (
	"reflect"
	"testing"

	"github.com/goccy/go-yaml"
)

// TestNormalizeYAML 确认 goccy/go-yaml 解出的数字统一为 int64 / float64，并递归处理 map 与 list。
func TestNormalizeYAML(t *testing.T) {
	var raw any
	src := "a: 5\nb: -3\nc: 1.5\nd: 1.0e20\ne: [1, {f: 2}]\ng: {h: 18446744073709551615}\n"
	if err := yaml.Unmarshal([]byte(src), &raw); err != nil {
		t.Fatal(err)
	}
	got := normalizeYAML(raw)
	want := map[string]any{
		"a": int64(5), "b": int64(-3), "c": 1.5, "d": 1.0e20,
		"e": []any{int64(1), map[string]any{"f": int64(2)}},
		"g": map[string]any{"h": uint64(18446744073709551615)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("得到 %#v，期望 %#v", got, want)
	}
	for _, c := range []struct{ in, want any }{
		{int8(1), int64(1)}, {int32(2), int64(2)}, {uint(3), int64(3)}, {uint32(4), int64(4)},
		{float32(0.5), 0.5}, {map[any]any{"k": uint64(7)}, map[string]any{"k": int64(7)}},
	} {
		if g := normalizeYAML(c.in); !reflect.DeepEqual(g, c.want) {
			t.Errorf("normalizeYAML(%#v) = %#v，期望 %#v", c.in, g, c.want)
		}
	}
}

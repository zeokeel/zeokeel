package cosmokit

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestDeepEqual(t *testing.T) {
	a, _ := CreateVolatile(1)
	b, _ := CreateVolatile(2)
	cases := []struct {
		a, b   any
		strict bool
		want   bool
	}{
		{map[string]any{"a": 1}, map[string]any{"a": 1.0}, false, true},
		{map[string]any{"a": nil}, map[string]any{}, false, true},
		{map[string]any{"a": nil}, map[string]any{}, true, false},
		{[]any{1, "x"}, []any{1, "x"}, false, true},
		{[]any{1}, []any{1, 2}, false, false},
		{a, b, false, true},
		{a, 1, false, false},
		{time.UnixMilli(5), time.UnixMilli(5), false, true},
		{[]byte("ab"), []byte("ab"), false, true},
		{"1", 1, false, false},
	}
	for i, c := range cases {
		if got := DeepEqual(c.a, c.b, c.strict); got != c.want {
			t.Errorf("case %d: got %v", i, got)
		}
	}
}

func TestCloneIsDeep(t *testing.T) {
	source := map[string]any{"a": []any{map[string]any{"b": 1}}, "c": []byte("x")}
	copied := Clone(source)
	copied["a"].([]any)[0].(map[string]any)["b"] = 2
	copied["c"].([]byte)[0] = 'y'
	if source["a"].([]any)[0].(map[string]any)["b"] != 1 || string(source["c"].([]byte)) != "x" {
		t.Fatal("clone shares state")
	}
}

func TestTime(t *testing.T) {
	if got := ParseTime("1w2d3h4m5s"); got != Week+2*Day+3*Hour+4*Minute+5*Second {
		t.Fatalf("parseTime %v", got)
	}
	if ParseTime("1.5hours") != 1.5*Hour || ParseTime("nope") != 0 {
		t.Fatal("parseTime")
	}
	for ms, want := range map[float64]string{500: "500ms", 1500: "2s", 90 * Second: "2m", 5 * Hour: "5h", 3 * Day: "3d", -1500: "-1s"} {
		if got := FormatTime(ms); got != want {
			t.Errorf("format %v: %s want %s", ms, got, want)
		}
	}
	at := time.Date(2024, 3, 9, 7, 5, 4, 3e6, time.Local)
	if got := Template("yyyy-MM-dd hh:mm:ss.SSS yy", at); got != "2024-03-09 07:05:04.003 24" {
		t.Fatalf("template %s", got)
	}
}

func TestNumberToString(t *testing.T) {
	for value, want := range map[float64]string{1: "1", 1.5: "1.5", 1e21: "1e+21", 1e-7: "1e-7", 0.000001: "0.000001", 123456789012: "123456789012"} {
		if got := NumberToString(value); got != want {
			t.Errorf("%v: %s want %s", value, got, want)
		}
	}
}

func TestStrings(t *testing.T) {
	cases := map[string][3]string{
		"fooBar":     {"foo-bar", "foo_bar", "fooBar"},
		"FOOBar":     {"foo-bar", "foo_bar", "FOOBar"},
		"foo_bar-ba": {"foo-bar-ba", "foo_bar_ba", "fooBarBa"},
	}
	for source, want := range cases {
		if got := [3]string{ParamCase(source), SnakeCase(source), CamelCase(source)}; got != want {
			t.Errorf("%s: %v want %v", source, got, want)
		}
	}
	if Capitalize("abc") != "Abc" || Uncapitalize("ABC") != "aBC" {
		t.Fatal("capitalize")
	}
	if FormatProperty("a1") != ".a1" || FormatProperty("a-b") != `["a-b"]` {
		t.Fatal("formatProperty")
	}
	if Sanitize("a/") != "/a" || TrimSlash("/a/") != "/a" {
		t.Fatal("sanitize")
	}
}

func TestArrays(t *testing.T) {
	if !reflect.DeepEqual(Union([]int{1, 2}, []int{2, 3}), []int{1, 2, 3}) ||
		!reflect.DeepEqual(Intersection([]int{1, 2}, []int{2, 3}), []int{2}) ||
		!reflect.DeepEqual(Difference([]int{1, 2}, []int{2, 3}), []int{1}) ||
		!Contain([]int{1, 2}, []int{2}) {
		t.Fatal("set helpers")
	}
	list := []string{"a", "b"}
	if !Remove(&list, "a") || Remove(&list, "z") || len(list) != 1 {
		t.Fatal("remove")
	}
	if len(MakeArray(nil)) != 0 || len(MakeArray("x")) != 1 {
		t.Fatal("makeArray")
	}
}

func TestBinary(t *testing.T) {
	if string(Binary.FromHex("616z62")) != "a" || string(Binary.FromHex("6162")) != "ab" || Binary.ToHex([]byte("ab")) != "6162" {
		t.Fatal("hex")
	}
	if string(Binary.FromBase64("YWI")) != "ab" || string(Binary.FromBase64("YW-_")) != string([]byte{0x61, 0x6f, 0xbf}) || Binary.ToBase64([]byte("ab")) != "YWI=" {
		t.Fatal("base64")
	}
}

func TestVolatile(t *testing.T) {
	if _, err := CreateVolatile(map[string]any{"f": func() {}}); !errors.Is(err, ErrVolatileFunction) {
		t.Fatalf("function: %v", err)
	}
	cyclic := map[string]any{}
	cyclic["self"] = cyclic
	if _, err := CreateVolatile(cyclic); !errors.Is(err, ErrVolatileCycle) {
		t.Fatalf("cycle: %v", err)
	}
	if _, err := CreateVolatile(time.Now()); !errors.Is(err, ErrVolatilePlain) {
		t.Fatalf("plain: %v", err)
	}
	source := map[string]any{"a": []any{1}}
	ref, err := CreateVolatile(source)
	if err != nil {
		t.Fatal(err)
	}
	source["a"].([]any)[0] = 2
	if ref.Get().(map[string]any)["a"].([]any)[0] != 1 {
		t.Fatal("snapshot shares input")
	}
	entries := VolatileEntries(map[string]any{"x": ref, "y": map[string]any{"z": ref}})
	if len(entries) != 2 || !reflect.DeepEqual(entries[1].Path, []string{"y", "z"}) {
		t.Fatalf("entries %+v", entries)
	}
	next, _ := CreateVolatile("n")
	UpdateVolatile(ref, next)
	if ref.Get() != "n" {
		t.Fatal("update")
	}
}

package specmd

import (
	"reflect"
	"testing"
)

func TestHeadingRE(t *testing.T) {
	for _, tc := range []struct {
		line string
		want string
	}{
		{"## 10.12 路由白名单", "10.12"},
		{"### 2.2.1 Go 依赖", "2.2.1"},
		{"#### 说明", ""},
		{"普通文本", ""},
	} {
		m := HeadingRE.FindStringSubmatch(tc.line)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != tc.want {
			t.Errorf("HeadingRE(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}
}

func TestTicks(t *testing.T) {
	got := Ticks("| `GET /a` | `POST /b`（说明） |")
	want := []string{"GET /a", "POST /b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Ticks = %v, want %v", got, want)
	}
}

func TestCells(t *testing.T) {
	got := Cells("| a | b |")
	want := []string{"a", "b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Cells = %v, want %v", got, want)
	}
	if got := Cells("| x |"); !reflect.DeepEqual(got, []string{"x"}) {
		t.Fatalf("单列 = %v", got)
	}
}

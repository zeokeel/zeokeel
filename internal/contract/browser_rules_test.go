package contract

import (
	"reflect"
	"strings"
	"testing"
)

func TestBrowserHardForbiddenPrefixesShared(t *testing.T) {
	got := BrowserHardForbiddenPrefixes()
	if len(got) != 12 || got[0] != "chrome://" || got[len(got)-1] != "blob:" {
		t.Fatalf("硬禁止前缀 = %v", got)
	}
	got[0] = "changed"
	if BrowserHardForbiddenPrefixes()[0] != "chrome://" {
		t.Fatal("BrowserHardForbiddenPrefixes 应返回副本")
	}
}

func TestNormalizeBrowserBlockedHosts(t *testing.T) {
	got, err := NormalizeBrowserBlockedHosts([]string{"Example.COM.", "*.Foo.com", "example.com", "*.foo.com", "1.2.3.4", "例子.测试"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"example.com", "*.foo.com", "1.2.3.4", "xn--fsqu00a.xn--0zwm56d"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("归一化 = %v, want %v", got, want)
	}
	if _, err := NormalizeBrowserBlockedHosts(nil); err == nil {
		t.Fatal("nil 应拒绝")
	}
	if got, err := NormalizeBrowserBlockedHosts([]string{}); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("空数组应返回非 nil 空切片: %v %v", got, err)
	}
	for _, bad := range []string{"", "https://a.com", "a.com/path", "a.com:443", "*.", "a b.com", "-a.com", "a-.com", "a..b"} {
		if _, err := NormalizeBrowserBlockedHosts([]string{bad}); err == nil {
			t.Errorf("非法条目 %q 应拒绝", bad)
		}
	}
	tooMany := make([]string, BrowserMaxBlockedHosts+1)
	for i := range tooMany {
		tooMany[i] = "a" + strings.Repeat("b", i%5) + ".com"
	}
	if _, err := NormalizeBrowserBlockedHosts(tooMany); err == nil {
		t.Fatal("超过上限应拒绝")
	}
}

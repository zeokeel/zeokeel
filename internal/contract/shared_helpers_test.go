package contract

import (
	"reflect"
	"strings"
	"testing"
)

func TestValidateEgressProxyURL(t *testing.T) {
	for _, ok := range []string{"http://10.0.0.1:3128", "https://proxy.example.com", "http://proxy.example.com/"} {
		if err := ValidateEgressProxyURL(ok); err != nil {
			t.Errorf("合法代理 %q 被拒: %v", ok, err)
		}
	}
	for _, bad := range []string{"socks5://10.0.0.1:1080", "http://u:p@proxy:3128", "http://proxy:3128/x", "http://proxy:3128?a=1", "http://proxy:3128#f", "http://", "::bad"} {
		if err := ValidateEgressProxyURL(bad); err == nil {
			t.Errorf("非法代理 %q 应拒绝", bad)
		}
	}
	if err := ValidateEgressProxyURL("socks5://x"); err == nil || !strings.Contains(err.Error(), "仅支持 http/https") {
		t.Fatalf("错误文案应包含规则说明: %v", err)
	}
}

func TestChunkStrings(t *testing.T) {
	cases := []struct {
		in   []string
		n    int
		want [][]string
	}{
		{[]string{"a", "b", "c"}, 2, [][]string{{"a", "b"}, {"c"}}},
		{[]string{"a", "b"}, 2, [][]string{{"a", "b"}}},
		{nil, 2, nil},
		{[]string{"a"}, 0, nil},
	}
	for _, c := range cases {
		if got := ChunkStrings(c.in, c.n); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ChunkStrings(%v, %d) = %v, want %v", c.in, c.n, got, c.want)
		}
	}
}

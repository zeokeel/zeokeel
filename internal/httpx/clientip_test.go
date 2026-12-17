package httpx

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
	cases := []struct {
		name    string
		remote  string
		xff     []string // 多个值依次作为多行 X-Forwarded-For
		trusted []netip.Prefix
		want    string // 空串表示期望返回零值（无效地址）
	}{
		{name: "无 XFF 且对端不可信", remote: "203.0.113.5:1234", want: "203.0.113.5"},
		{name: "不可信对端忽略 XFF", remote: "203.0.113.5:1234", xff: []string{"198.51.100.1"}, trusted: trusted, want: "203.0.113.5"},
		{name: "可信代理取最右侧不可信", remote: "10.0.0.2:1234", xff: []string{"198.51.100.1, 10.0.0.9"}, trusted: trusted, want: "198.51.100.1"},
		{name: "可信代理链取最右侧不可信", remote: "10.0.0.2:1234", xff: []string{"1.1.1.1, 198.51.100.1, 10.0.0.9, 192.168.1.7"}, trusted: trusted, want: "198.51.100.1"},
		{name: "全部跳可信取最左", remote: "10.0.0.2:1234", xff: []string{"10.1.1.1, 10.2.2.2, 192.168.3.3"}, trusted: trusted, want: "10.1.1.1"},
		{name: "单个可信跳取该跳", remote: "10.0.0.2:1234", xff: []string{"10.1.1.1"}, trusted: trusted, want: "10.1.1.1"},
		{name: "无 XFF 的可信对端取对端", remote: "10.0.0.2:1234", trusted: trusted, want: "10.0.0.2"},
		{name: "XFF 解析失败回退对端", remote: "10.0.0.2:1234", xff: []string{"garbage"}, trusted: trusted, want: "10.0.0.2"},
		{name: "XFF 后段解析失败回退对端", remote: "10.0.0.2:1234", xff: []string{"198.51.100.1, bad"}, trusted: trusted, want: "10.0.0.2"},
		{name: "XFF 空值回退对端", remote: "10.0.0.2:1234", xff: []string{""}, trusted: trusted, want: "10.0.0.2"},
		{name: "多行 XFF 按序合并", remote: "10.0.0.2:1234", xff: []string{"198.51.100.1", "10.0.0.9"}, trusted: trusted, want: "198.51.100.1"},
		{name: "多行 XFF 全部可信取最左", remote: "10.0.0.2:1234", xff: []string{"10.1.1.1", "10.2.2.2"}, trusted: trusted, want: "10.1.1.1"},
		{name: "IPv4-mapped 对端归一", remote: "[::ffff:203.0.113.5]:1", want: "203.0.113.5"},
		{name: "IPv4-mapped XFF 跳归一", remote: "10.0.0.2:1234", xff: []string{"::ffff:198.51.100.1, 10.0.0.9"}, trusted: trusted, want: "198.51.100.1"},
		{name: "IPv6 对端", remote: "[2001:db8::1]:443", want: "2001:db8::1"},
		{name: "IPv6 可信代理取最右侧不可信", remote: "[2001:db8::2]:443", xff: []string{"198.51.100.1, 2001:db8::9"}, trusted: trusted, want: "198.51.100.1"},
		{name: "IPv6 全部跳可信取最左", remote: "[2001:db8::2]:443", xff: []string{"2001:db8::9, 2001:db8::1"}, trusted: trusted, want: "2001:db8::9"},
		{name: "裸 IP 对端", remote: "203.0.113.5", want: "203.0.113.5"},
		{name: "裸 IPv6 对端", remote: "2001:db8::1", want: "2001:db8::1"},
		{name: "对端无法解析返回零值", remote: "garbage", want: ""},
		{name: "空 RemoteAddr 返回零值", remote: "", want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = c.remote
			for _, v := range c.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			got := ClientIP(r, c.trusted)
			if c.want == "" {
				if got.IsValid() {
					t.Fatalf("RemoteAddr=%q：期望零值，实际 %v", c.remote, got)
				}
				return
			}
			if !got.IsValid() || got.String() != c.want {
				t.Fatalf("RemoteAddr=%q XFF=%q：期望 %s，实际 %v", c.remote, c.xff, c.want, got)
			}
		})
	}
}

package browser

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNormalizeBlockedHostsValid(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"主机名", []string{"example.com"}, []string{"example.com"}},
		{"后缀", []string{"*.example.com"}, []string{"*.example.com"}},
		{"大写与尾点归一", []string{"Example.COM."}, []string{"example.com"}},
		{"去重且保序", []string{"*.Bank.Example.COM", "example.com", "example.com"}, []string{"*.bank.example.com", "example.com"}},
		{"单标签", []string{"localhost"}, []string{"localhost"}},
		{"IPv4", []string{"127.0.0.1"}, []string{"127.0.0.1"}},
		{"空数组合法", []string{}, []string{}},
		{"首尾空白被裁剪", []string{"  example.com  "}, []string{"example.com"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeBlockedHosts(tc.in)
			if err != nil {
				t.Fatalf("NormalizeBlockedHosts(%v): %v", tc.in, err)
			}
			if got == nil {
				t.Fatalf("归一化结果不能为 nil（必须序列化为 []）")
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNormalizeBlockedHostsIDN(t *testing.T) {
	got, err := NormalizeBlockedHosts([]string{"例子.测试", "*.例子.测试"})
	if err != nil {
		t.Fatalf("IDN 主机名应合法: %v", err)
	}
	if len(got) != 2 || !strings.HasPrefix(got[0], "xn--") || !strings.HasPrefix(got[1], "*.xn--") {
		t.Fatalf("IDN 应转为 punycode: %v", got)
	}
	if !IsBlockedHost("例子.测试", got) || !IsBlockedHost("www.例子.测试", got) {
		t.Fatalf("IDN URL 主机应命中黑名单: %v", got)
	}
}

func TestNormalizeBlockedHostsInvalid(t *testing.T) {
	cases := []struct {
		name string
		in   []string
	}{
		{"nil 非法", nil},
		{"空串", []string{""}},
		{"只有通配", []string{"*"}},
		{"通配后为空", []string{"*."}},
		{"带 scheme", []string{"https://example.com"}},
		{"带路径", []string{"example.com/path"}},
		{"带端口", []string{"example.com:443"}},
		{"带用户信息", []string{"user@example.com"}},
		{"带查询", []string{"example.com?x=1"}},
		{"带片段", []string{"example.com#x"}},
		{"通配在中间", []string{"a.*.example.com"}},
		{"空白", []string{"exa mple.com"}},
		{"空标签", []string{"a..b"}},
		{"前导点", []string{".example.com"}},
		{"标签前导连字符", []string{"-bad.example.com"}},
		{"标签尾随连字符", []string{"bad-.example.com"}},
		{"file 协议", []string{"file://"}},
		{"超长标签", []string{strings.Repeat("a", 64) + ".com"}},
		{"控制字符", []string{"exa\x00mple.com"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NormalizeBlockedHosts(tc.in); err == nil {
				t.Fatalf("NormalizeBlockedHosts(%v) 应报错", tc.in)
			}
		})
	}
}

func TestNormalizeBlockedHostsLimit(t *testing.T) {
	entries := make([]string, 1000)
	for i := range entries {
		entries[i] = "h" + itoa(i) + ".example.com"
	}
	if _, err := NormalizeBlockedHosts(entries); err != nil {
		t.Fatalf("1000 条应合法: %v", err)
	}
	entries = append(entries, "extra.example.com")
	if _, err := NormalizeBlockedHosts(entries); err == nil {
		t.Fatal("1001 条应报错")
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestIsBlockedHost(t *testing.T) {
	blocked := []string{"*.bank.example", "gov.cn", "xn--fsqu00a.xn--0zwm56d"}
	cases := []struct {
		host string
		want bool
	}{
		{"bank.example", true},
		{"online.bank.example", true},
		{"evilbank.example", false},
		{"gov.cn", true},
		{"www.gov.cn", true},
		{"notgov.cn", false},
		{"WWW.Bank.Example.", true},
		{"例子.测试", true},
		{"www.例子.测试", true},
		{"crm.example.com", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsBlockedHost(tc.host, blocked); got != tc.want {
			t.Errorf("IsBlockedHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestIsAllowedPageURL(t *testing.T) {
	blocked := []string{"*.bank.example", "gov.cn"}
	forbidden := []string{
		"chrome://settings",
		"chrome-extension://abcdef/page.html",
		"chrome-untrusted://x",
		"chrome-search://x",
		"devtools://devtools/bundled/inspector.html",
		"edge://settings",
		"view-source:https://crm.example.com",
		"file:///etc/passwd",
		"about:blank",
		"javascript:alert(1)",
		"data:text/html,<h1>x</h1>",
		"blob:https://crm.example.com/uuid",
		"ftp://crm.example.com/x",
		"//crm.example.com/x",
		"",
		"   ",
	}
	for _, u := range forbidden {
		if IsAllowedPageURL(u, blocked) {
			t.Errorf("IsAllowedPageURL(%q) 应为 false", u)
		}
	}
	allowed := []string{
		"https://crm.example.com/app?x=1#h",
		"http://localhost:8080/",
		"https://www.example.com/",
		"https://notgov.cn/",
	}
	for _, u := range allowed {
		if !IsAllowedPageURL(u, blocked) {
			t.Errorf("IsAllowedPageURL(%q) 应为 true", u)
		}
	}
	for _, u := range []string{"https://bank.example/", "https://a.bank.example/", "https://www.gov.cn/", "https://例子.测试/"} {
		if IsAllowedPageURL(u, []string{"*.bank.example", "gov.cn", "xn--fsqu00a.xn--0zwm56d"}) {
			t.Errorf("IsAllowedPageURL(%q) 应被黑名单拦截", u)
		}
	}
}

func TestHardForbiddenPrefixes(t *testing.T) {
	got := HardForbiddenPrefixes()
	if len(got) < 10 {
		t.Fatalf("硬禁止项过少: %v", got)
	}
	for _, want := range []string{"chrome://", "chrome-extension://", "devtools://", "file://", "about:", "javascript:", "data:", "blob:"} {
		found := false
		for _, g := range got {
			if g == want {
				found = true
			}
		}
		if !found {
			t.Errorf("硬禁止项缺少 %q", want)
		}
	}
	// 返回副本：修改结果不影响内部常量。
	got[0] = "mutated"
	if HardForbiddenPrefixes()[0] == "mutated" {
		t.Fatal("HardForbiddenPrefixes 应返回副本")
	}
}

func TestOriginOfAndNormalizeOrigin(t *testing.T) {
	originCases := []struct {
		url  string
		want string
	}{
		{"https://crm.example.com/app?q=1#h", "https://crm.example.com"},
		{"https://CRM.Example.com:443/x", "https://crm.example.com"},
		{"http://crm.example.com:80", "http://crm.example.com"},
		{"http://crm.example.com:8080/a", "http://crm.example.com:8080"},
		{"https://例子.测试/a", "https://xn--fsqu00a.xn--0zwm56d"},
		{"chrome://settings", ""},
		{"file:///etc/passwd", ""},
		{"javascript:alert(1)", ""},
		{"not a url", ""},
	}
	for _, tc := range originCases {
		if got := OriginOf(tc.url); got != tc.want {
			t.Errorf("OriginOf(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}

	normCases := []struct {
		in   string
		want string
	}{
		{"https://crm.example.com", "https://crm.example.com"},
		{"https://crm.example.com/", "https://crm.example.com"},
		{"https://CRM.Example.com:443/", "https://crm.example.com"},
		{"http://localhost:8080", "http://localhost:8080"},
		{"https://crm.example.com/path", ""},
		{"https://crm.example.com/?x=1", ""},
		{"https://crm.example.com#frag", ""},
		{"https://user@crm.example.com", ""},
		{"ftp://crm.example.com", ""},
		{"", ""},
		{"https://", ""},
		{"chrome://settings", ""},
	}
	for _, tc := range normCases {
		if got := NormalizeOrigin(tc.in); got != tc.want {
			t.Errorf("NormalizeOrigin(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeRequestID(t *testing.T) {
	if _, err := NormalizeRequestID("r-1"); err != nil {
		t.Fatalf("合法 requestId 报错: %v", err)
	}
	if _, err := NormalizeRequestID(strings.Repeat("a", 128)); err != nil {
		t.Fatalf("128 字符应合法: %v", err)
	}
	for _, bad := range []string{"", "   ", strings.Repeat("a", 129), "a\x00b", "a\nb"} {
		if _, err := NormalizeRequestID(bad); err == nil {
			t.Errorf("NormalizeRequestID(%q) 应报错", bad)
		}
	}
}

func TestValidateScript(t *testing.T) {
	if err := ValidateScript("document.title"); err != nil {
		t.Fatalf("合法脚本报错: %v", err)
	}
	if err := ValidateScript(strings.Repeat("x", MaxScriptBytes)); err != nil {
		t.Fatalf("2MB 脚本应合法: %v", err)
	}
	if err := ValidateScript(""); err == nil {
		t.Fatal("空脚本应报错")
	}
	if err := ValidateScript(strings.Repeat("x", MaxScriptBytes+1)); err == nil {
		t.Fatal("超过 2MB 应报错")
	}
	if err := ValidateScript(string([]byte{0xff, 0xfe})); err == nil {
		t.Fatal("非法 UTF-8 应报错")
	}
}

func TestValidateTimeoutMS(t *testing.T) {
	cases := []struct {
		in      int
		want    int
		wantErr bool
	}{
		{0, DefaultTimeoutMS, false},
		{1, 1, false},
		{30000, 30000, false},
		{-1, 0, true},
		{30001, 0, true},
	}
	for _, tc := range cases {
		got, err := ValidateTimeoutMS(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ValidateTimeoutMS(%d) 应报错", tc.in)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("ValidateTimeoutMS(%d) = %d, %v; want %d", tc.in, got, err, tc.want)
		}
	}
}

func TestScriptSHA256(t *testing.T) {
	// 与浏览器扩展 crypto.subtle.digest("SHA-256", TextEncoder) 一致：UTF-8 字节。
	// printf 'document.title' | sha256sum
	const want = "a37bf3152178621079ac36f9b6910b026225243abed9739aad8e080ec3ae9b57"
	got := ScriptSHA256("document.title")
	if got != want {
		t.Fatalf("ScriptSHA256 = %q, want %q", got, want)
	}
	if got != ScriptSHA256("document.title") {
		t.Fatal("同一脚本 SHA 应稳定")
	}
	if got == ScriptSHA256("document.title ") {
		t.Fatal("不同脚本 SHA 应不同")
	}
	if utf8.RuneCountInString(got) != 64 {
		t.Fatal("SHA 长度")
	}
}

func TestErrorModel(t *testing.T) {
	e := &Error{Code: CodeSiteForbidden, Message: "站点被禁止"}
	if !strings.Contains(e.Error(), CodeSiteForbidden) {
		t.Fatalf("Error() 应包含错误码: %q", e.Error())
	}
	if CodeOf(e) != CodeSiteForbidden {
		t.Fatalf("CodeOf = %q", CodeOf(e))
	}
	if CodeOf(nil) != "" {
		t.Fatal("CodeOf(nil) 应为空")
	}
}

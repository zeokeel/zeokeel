package platform

import (
	"strings"
	"testing"
)

// 服务号回调需要公网可访问的地址（第 23.6.3.2 节，ADR-411）：能从配置看出来的问题直接说明原因。
func TestBotPublicURLProblem(t *testing.T) {
	cases := []struct {
		url  string
		want string // 空为看不出问题
	}{
		{"https://ai.example.com", ""},
		{"https://ai.example.com/", ""},
		{"http://ai.example.com", ""},
		{"https://ai.example.com:443", ""},
		{"http://203.0.113.10", ""},
		{"", "还没有设置平台的对外访问地址"},
		{"not a url", "对外访问地址不合法"},
		{"ftp://ai.example.com", "对外访问地址不合法"},
		{"http://localhost:8080", "内网地址"},
		{"https://127.0.0.1", "内网地址"},
		{"https://10.1.2.3", "内网地址"},
		{"https://192.168.1.5", "内网地址"},
		{"https://172.20.0.1", "内网地址"},
		{"https://[fd00::1]", "内网地址"},
		{"https://zeokeel", "内网地址"},
		{"https://zeokeel.local", "内网地址"},
		{"https://ai.corp.internal", "内网地址"},
		{"https://ai.example.com:8443", "443（https）端口"},
		{"http://ai.example.com:8080", "80（http）"},
		{"https://ai.example.com/zk", ""},
	}
	for _, c := range cases {
		got := botPublicURLProblem(c.url)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("botPublicURLProblem(%q) = %q，应包含 %q", c.url, got, c.want)
		}
	}
}

func TestBotEmbedKeyFormat(t *testing.T) {
	a, b := newBotEmbedKey(), newBotEmbedKey()
	if a == b || len(a) != 32 || !botEmbedKeyOK(a) {
		t.Fatalf("访问密钥应为 32 位随机串：%q %q", a, b)
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 33), strings.Repeat("!", 32), "../" + strings.Repeat("a", 29)} {
		if botEmbedKeyOK(bad) {
			t.Errorf("%q 不应是合法的访问密钥", bad)
		}
	}
}

func TestBotEmbedIframe(t *testing.T) {
	got := botEmbedIframe("https://ai.example.com/bot/web/abc", "人事\"小助手\"")
	for _, want := range []string{`src="https://ai.example.com/bot/web/abc"`, `title="人事&#34;小助手&#34;"`, `allow="clipboard-write"`, `style="width:100%;height:600px;border:0`} {
		if !strings.Contains(got, want) {
			t.Errorf("iframe 代码 %s 应包含 %s", got, want)
		}
	}
}

func TestBotChannelValidateSecrets(t *testing.T) {
	if err := botChannelValidateSecrets("mp", map[string]string{"token": "abc123", "aesKey": "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"}); err != nil {
		t.Fatalf("合法的服务号配置被拒：%v", err)
	}
	if err := botChannelValidateSecrets("mp", map[string]string{"token": "a_b"}); err == nil || !strings.Contains(err.Error(), "3–32 位英文字母或数字") {
		t.Fatalf("非法令牌应被拒：%v", err)
	}
	if err := botChannelValidateSecrets("mp", map[string]string{"aesKey": "k2"}); err == nil || !strings.Contains(err.Error(), "43 位") {
		t.Fatalf("非法密钥应被拒：%v", err)
	}
	if err := botChannelValidateSecrets("mp", map[string]string{"token": "", "aesKey": ""}); err != nil {
		t.Fatalf("留空表示不修改：%v", err)
	}
	if err := botChannelValidateSecrets("wecom", map[string]string{"x": "y"}); err != nil {
		t.Fatalf("其他渠道不在这里校验：%v", err)
	}
}

func TestBotPlainTextParts(t *testing.T) {
	parts, more := BotPlainTextParts("## 年假\n\n**入职满 1 年**享 5 天，见[制度](https://x.example/a)。", 600, 5)
	if more || len(parts) != 1 || parts[0] != "【年假】\n\n入职满 1 年享 5 天，见制度（https://x.example/a）。" {
		t.Fatalf("纯文本：%q more=%v", parts, more)
	}
	long := strings.Repeat("这是一句很长的话。", 400)
	parts, more = BotPlainTextParts(long, 600, 5)
	if !more || len(parts) != 5 {
		t.Fatalf("超长时最多 5 条并标记截断：%d 条 more=%v", len(parts), more)
	}
	for _, p := range parts {
		if n := len([]rune(p)); n > 600 {
			t.Fatalf("每条不超过 600 字，实际 %d", n)
		}
	}
}

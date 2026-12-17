package platform

import "testing"

// 登录设备的浏览器 / 系统解析（ADR-292）：不新增依赖，只认常见客户端。
func TestParseUserAgent(t *testing.T) {
	cases := []struct{ ua, browser, os, device string }{
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0", "Edge", "Windows", "desktop"},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", "Chrome", "Windows", "desktop"},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15", "Safari", "macOS", "desktop"},
		{"Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0", "Firefox", "Linux", "desktop"},
		{"Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36", "Chrome", "Android", "mobile"},
		{"Mozilla/5.0 (iPad; CPU OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1", "Safari", "iPadOS", "tablet"},
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 wxwork/4.1.0", "企业微信", "iOS", "mobile"},
		{"Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 Mobile Safari/537.36 DingTalk/7.5.0", "钉钉", "Android", "mobile"},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Lark/7.0 LarkLocale/zh_CN", "飞书", "macOS", "desktop"},
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 MicroMessenger/8.0.50", "微信", "iOS", "mobile"},
		{"zeokeel-cli/1.0", "其他", "未知系统", "app"},
		{"", "未知浏览器", "未知系统", "desktop"},
	}
	for _, c := range cases {
		d := parseUserAgent(c.ua)
		if d.Browser != c.browser || d.OS != c.os || d.DeviceType != c.device {
			t.Errorf("%q → %+v, want %s / %s / %s", c.ua, d, c.browser, c.os, c.device)
		}
	}
}

package platform

import "strings"

// uaDevice 是从 User-Agent 解析出的登录设备描述（ADR-292，界面显示 "Chrome · Windows"）。
type uaDevice struct {
	Browser    string
	OS         string
	DeviceType string // desktop | mobile | tablet | app
}

// parseUserAgent 只识别常见浏览器、国内办公 App 内置浏览器与操作系统，不新增依赖；识别不了的给业务化兜底名称。
func parseUserAgent(ua string) uaDevice {
	d := uaDevice{Browser: "未知浏览器", OS: "未知系统", DeviceType: "desktop"}
	if strings.TrimSpace(ua) == "" {
		return d
	}
	if !strings.HasPrefix(ua, "Mozilla/") {
		d.Browser, d.DeviceType = "其他", "app"
		return d
	}
	has := func(s string) bool { return strings.Contains(ua, s) }
	switch {
	case has("wxwork/"):
		d.Browser = "企业微信"
	case has("DingTalk"):
		d.Browser = "钉钉"
	case has("Lark/") || has("Feishu"):
		d.Browser = "飞书"
	case has("MicroMessenger/"):
		d.Browser = "微信"
	case has("Edg/") || has("EdgA/") || has("EdgiOS/"):
		d.Browser = "Edge"
	case has("Firefox/") || has("FxiOS/"):
		d.Browser = "Firefox"
	case has("Chrome/") || has("CriOS/"):
		d.Browser = "Chrome"
	case has("Safari/") || has("AppleWebKit/"):
		d.Browser = "Safari"
	}
	switch {
	case has("iPad"):
		d.OS, d.DeviceType = "iPadOS", "tablet"
	case has("iPhone") || has("iPod"):
		d.OS, d.DeviceType = "iOS", "mobile"
	case has("Android"):
		d.OS, d.DeviceType = "Android", "mobile"
		if !has("Mobile") {
			d.DeviceType = "tablet"
		}
	case has("Windows"):
		d.OS = "Windows"
	case has("Macintosh") || has("Mac OS X"):
		d.OS = "macOS"
	case has("CrOS"):
		d.OS = "ChromeOS"
	case has("Linux") || has("X11"):
		d.OS = "Linux"
	}
	return d
}

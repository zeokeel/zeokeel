package contract

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// BrowserMaxBlockedHosts 是站点黑名单条目上限（第 16.8、20.6.5 节）。
const BrowserMaxBlockedHosts = 1000

// browserHardForbiddenPrefixes 是浏览器代码级硬禁止（第 20.6.5 节），不可通过站点黑名单配置放宽或收紧：
// 浏览器自身页面、扩展页、DevTools、本地文件与可执行/可脚本协议。与扩展 protocol.js 的 FORBIDDEN_PREFIXES 一致。
var browserHardForbiddenPrefixes = []string{
	"chrome://", "chrome-extension://", "chrome-untrusted://", "chrome-search://", "devtools://", "edge://",
	"view-source:", "file://", "about:", "javascript:", "data:", "blob:",
}

// BrowserHardForbiddenPrefixes 返回硬禁止前缀的副本（browser.HardForbiddenPrefixes 与 platform.BrowserHardForbidden 共用）。
func BrowserHardForbiddenPrefixes() []string {
	return append([]string(nil), browserHardForbiddenPrefixes...)
}

// NormalizeBrowserHost 归一化并校验主机名（小写、去尾点、IDN 转 punycode；拒绝 scheme/路径/端口/通配）。
// browser 包匹配黑名单与解析 URL 来源时使用，与 NormalizeBrowserBlockedHosts 共享同一规则实现。
func NormalizeBrowserHost(raw string) (string, error) { return normalizeBrowserHost(raw) }

// IsBrowserHardForbiddenURL 报告 URL 是否使用硬禁止协议（不区分大小写）。
func IsBrowserHardForbiddenURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	for _, p := range browserHardForbiddenPrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// NormalizeBrowserBlockedHosts 校验并归一化站点黑名单（主机名或 `*.` 后缀数组，第 16.8 节）。
// nil 视为缺失（非法，必须拒绝，不能当成空名单放行）；空数组合法（显式无自定义黑名单，硬禁止仍然生效）。
// 归一化：大小写、尾点、IDN（punycode）；去重保序；超过 BrowserMaxBlockedHosts 条拒绝。
// browser.NormalizeBlockedHosts 与 platform.NormalizeBrowserSiteBlocklist 共用这一份实现（此前两份逐字重复、漂移无告警）。
func NormalizeBrowserBlockedHosts(entries []string) ([]string, error) {
	if entries == nil {
		return nil, errors.New("blockedHosts 必须是字符串数组（不能缺失）")
	}
	if len(entries) > BrowserMaxBlockedHosts {
		return nil, fmt.Errorf("站点黑名单最多 %d 条", BrowserMaxBlockedHosts)
	}
	out := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, raw := range entries {
		norm, err := normalizeBrowserBlockedEntry(raw)
		if err != nil {
			return nil, fmt.Errorf("非法的站点黑名单条目 %q：%w", raw, err)
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out, nil
}

// normalizeBrowserBlockedEntry 归一化一条黑名单条目：允许可选 `*.` 前缀（后缀），不允许 scheme、路径、端口、用户信息、
// 查询、片段；大小写、尾点与 IDN（转 punycode）归一化，与扩展 hostnameOf 的归一化方向一致。
func normalizeBrowserBlockedEntry(entry string) (string, error) {
	s := strings.TrimSpace(entry)
	if s == "" {
		return "", errors.New("条目不能为空")
	}
	suffix := false
	if strings.HasPrefix(s, "*.") {
		suffix = true
		s = s[2:]
	}
	host, err := normalizeBrowserHost(s)
	if err != nil {
		return "", err
	}
	if suffix {
		return "*." + host, nil
	}
	return host, nil
}

// normalizeBrowserHost 归一化并校验主机名：小写、去尾点、IDN 转 punycode；拒绝 scheme、路径、端口、通配与其他字符。
func normalizeBrowserHost(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("主机名为空")
	}
	if strings.ContainsAny(s, " \t\r\n/\\@?#:%*") {
		return "", errors.New("主机名不能包含 scheme、路径、端口、用户信息、查询、片段、通配或空白")
	}
	s = strings.TrimRight(s, ".")
	if s == "" {
		return "", errors.New("主机名为空")
	}
	// IP 字面量：直接接受（IPv4 与 IPv6）；黑名单只能按主机名匹配，IPv6 字面量不参与后缀匹配。
	if ip := net.ParseIP(s); ip != nil {
		return strings.ToLower(ip.String()), nil
	}
	if !isASCIIHost(s) {
		ascii, err := idna.Lookup.ToASCII(s)
		if err != nil {
			return "", fmt.Errorf("IDN 归一化失败: %w", err)
		}
		s = ascii
	}
	s = strings.ToLower(s)
	s = strings.TrimRight(s, ".")
	if s == "" || len(s) > 253 {
		return "", errors.New("主机名长度必须在 1–253 之间")
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 {
			return "", errors.New("主机名标签长度必须在 1–63 之间")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("主机名标签不能以连字符开头或结尾")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '-' {
				return "", errors.New("主机名只能包含字母、数字、连字符与点")
			}
		}
	}
	return s, nil
}

func isASCIIHost(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

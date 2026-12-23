package auth

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/zeokeel/zeokeel/internal/httpx"
)

// SafeReturnTo 只允许站内相对路径（防止开放重定向，第 9.2.4 节），否则返回 "/"。
func SafeReturnTo(s string) string {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") {
		return "/"
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return "/"
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return s
}

// siteOrigin 返回站点 origin（scheme://host[:非默认端口]，小写）。
func siteOrigin(publicURL string) (string, error) {
	u, err := url.Parse(publicURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("public_url %q 不合法", publicURL)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" && !(scheme == "https" && p == "443") && !(scheme == "http" && p == "80") {
		host += ":" + p
	}
	return scheme + "://" + host, nil
}

// originOK：所有改变状态的请求（非 GET/HEAD/OPTIONS）的 Origin 必须等于站点 origin（第 9.2 节），
// 或等于请求自身的 origin（站点可经任意地址访问，ADR-521；Host 由浏览器按地址栏填写，跨站页面无法伪造）。
func (s *Service) originOK(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return httpx.SameOrigin(r, s.origin, s.o.TrustedProxies)
}

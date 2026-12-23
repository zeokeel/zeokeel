package mcpserver

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/zeokeel/zeokeel/internal/httpx"
)

// normalizeURL 按规格第 9.3.4 节归一化：scheme 与 host 小写、去掉默认端口、去掉末尾斜杠；路径大小写敏感。
func normalizeURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("解析 URL %q: %w", raw, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("URL %q 必须是绝对地址", raw)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") { // IPv6
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" && !(scheme == "https" && p == "443") && !(scheme == "http" && p == "80") {
		host += ":" + p
	}
	return scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/"), nil
}

// originChecker 是 Origin 白名单中间件（规格第 10.10.1 节）：
// 带 Origin 且不在 server.allowed_origins ∪ {server.public_url} 中、也不等于请求自身的 origin 时返回 403；不带 Origin 放行。
type originChecker struct {
	allowed map[string]bool
}

func newOriginChecker(publicURL string, allowedOrigins []string) (*originChecker, error) {
	o := &originChecker{allowed: map[string]bool{}}
	for _, raw := range append([]string{publicURL}, allowedOrigins...) {
		n, err := originOf(raw)
		if err != nil {
			return nil, err
		}
		o.allowed[n] = true
	}
	return o, nil
}

// originOf 返回 URL 的归一化 origin（scheme://host[:port]）。
func originOf(raw string) (string, error) {
	n, err := normalizeURL(raw)
	if err != nil {
		return "", err
	}
	u, _ := url.Parse(n)
	return u.Scheme + "://" + u.Host, nil
}

func (o *originChecker) allow(origin string) bool {
	n, err := originOf(origin)
	return err == nil && o.allowed[n]
}

func (o *originChecker) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 同源（Origin 等于请求自身的 origin，站点可经任意地址访问，ADR-521）也放行
		if origin := r.Header.Get("Origin"); origin != "" && !o.allow(origin) && !httpx.SameOrigin(r, "", nil) {
			http.Error(w, "不允许的 Origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

package oauth

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// NormalizeResource 按第 9.3.4 节归一化资源标识符：scheme 与 host 转小写、去掉默认端口、去掉末尾斜杠；
// 路径大小写敏感。只接受不带 fragment 的绝对 http(s) URL。
func NormalizeResource(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("资源 %q 不是合法 URL: %w", raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", fmt.Errorf("资源 %q 必须是 http(s) 绝对 URL", raw)
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("资源 %q 缺少主机", raw)
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		return "", fmt.Errorf("资源 %q 不得包含 fragment", raw)
	}
	if u.User != nil {
		return "", fmt.Errorf("资源 %q 不得包含用户信息", raw)
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" && !(scheme == "https" && p == "443") && !(scheme == "http" && p == "80") {
		host += ":" + p
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	out := scheme + "://" + host + path
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out, nil
}

// Endpoint 是一个 MCP 端点（受保护资源，第 9.3.4 节）。
type Endpoint struct {
	URL       string       // 归一化后的端点 URL（= resource = aud）
	App       string       // 应用 key；平台端点与聚合端点为空
	Env       contract.Env // v2：应用测试环境端点 /mcp/apps/<key>/test 为 test（第 10.10.2 节）
	Aggregate bool         // 聚合端点 /mcp（第 10.10.2 节）
	// API 是开放 API 资源 <base>/api（/api/call 等以 Bearer 调用，ADR-080）；scope 规则同聚合端点。
	API bool
}

// ScopesSupported 返回端点 PRM 中的 scopes_supported。聚合端点同平台端点（应用 scope 按应用动态，不逐一列出）。
func (e Endpoint) ScopesSupported() []string {
	if e.App == "" {
		return []string{"platform:read", "platform:write", "platform:admin", "offline_access"}
	}
	p := "app:" + e.App + ":"
	return []string{p + "read", p + "write", p + "admin", "offline_access"}
}

// BaseScope 返回端点的基础 scope（401 响应 WWW-Authenticate 中的 scope）。
func (e Endpoint) BaseScope() string { return e.ScopesSupported()[0] }

var errInvalidScope = errors.New("scope 不属于该资源")

// CheckScopes 校验请求的 scope 全部属于该端点，且至少包含一个非 offline_access 的 scope。
func (e Endpoint) CheckScopes(scopes []string) error {
	supported := e.ScopesSupported()
	hasAccess := false
	for _, s := range scopes {
		ok := slices.Contains(supported, s) || ((e.Aggregate || e.API) && isAppScope(s))
		if !ok {
			return fmt.Errorf("%w: %s", errInvalidScope, s)
		}
		if s != "offline_access" {
			hasAccess = true
		}
	}
	if !hasAccess {
		return fmt.Errorf("%w: 至少需要一个访问 scope", errInvalidScope)
	}
	return nil
}

// isAppScope 判断 s 是否为 app:<key>:read|write|admin（key 只校验格式，不检查应用是否存在）。
func isAppScope(s string) bool {
	rest, ok := strings.CutPrefix(s, "app:")
	if !ok {
		return false
	}
	i := strings.LastIndexByte(rest, ':')
	if i < 0 || store.ValidateAppKey(rest[:i]) != nil {
		return false
	}
	switch rest[i+1:] {
	case "read", "write", "admin":
		return true
	}
	return false
}

// Resources 描述本平台的受保护资源（MCP 端点与开放 API）与授权服务器的 URL。
type Resources struct {
	PublicURL string // server.public_url，例如 https://zeokeel.example.com
}

// Issuer 返回授权服务器的 issuer（归一化的站点 URL，无末尾斜杠）。
func (r Resources) Issuer() string {
	n, err := NormalizeResource(r.PublicURL)
	if err != nil {
		return strings.TrimRight(r.PublicURL, "/")
	}
	return n
}

// Parse 把资源标识符解析为本平台的端点（不检查应用是否存在）。
func (r Resources) Parse(resource string) (Endpoint, bool) {
	n, err := NormalizeResource(resource)
	if err != nil {
		return Endpoint{}, false
	}
	base := r.Issuer()
	if !strings.HasPrefix(n, base+"/") {
		return Endpoint{}, false
	}
	switch rest := strings.TrimPrefix(n, base); {
	case rest == "/mcp":
		return Endpoint{URL: n, Aggregate: true}, true
	case rest == "/api":
		return Endpoint{URL: n, API: true}, true
	case rest == "/mcp/platform":
		return Endpoint{URL: n}, true
	case strings.HasPrefix(rest, "/mcp/apps/"):
		key := strings.TrimPrefix(rest, "/mcp/apps/")
		env := contract.EnvProd
		if k, ok := strings.CutSuffix(key, "/test"); ok {
			key, env = k, contract.EnvTest
		}
		if store.ValidateAppKey(key) != nil {
			return Endpoint{}, false
		}
		return Endpoint{URL: n, App: key, Env: env}, true
	}
	return Endpoint{}, false
}

// PRMURL 返回端点的 Protected Resource Metadata URL（RFC 9728）。
func (r Resources) PRMURL(e Endpoint) string {
	base := r.Issuer()
	return base + "/.well-known/oauth-protected-resource" + strings.TrimPrefix(e.URL, base)
}

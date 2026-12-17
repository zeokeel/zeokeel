package oauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// cimdMaxAge 是 CIMD 元数据的缓存上限（第 9.3.3 节）。
const cimdMaxAge = 24 * time.Hour

// cimdDocument 是 Client ID Metadata Document 中平台使用的字段。
type cimdDocument struct {
	ClientID                string          `json:"client_id"`
	ClientName              string          `json:"client_name,omitempty"`
	ClientURI               string          `json:"client_uri,omitempty"`
	LogoURI                 string          `json:"logo_uri,omitempty"`
	RedirectURIs            []string        `json:"redirect_uris"`
	TokenEndpointAuthMethod string          `json:"token_endpoint_auth_method,omitempty"`
	GrantTypes              []string        `json:"grant_types,omitempty"`
	ResponseTypes           []string        `json:"response_types,omitempty"`
	JWKSURI                 string          `json:"jwks_uri,omitempty"`
	JWKS                    json.RawMessage `json:"jwks,omitempty"`
	// ClientSecret 只用于检测：CIMD 客户端是公共客户端，文档不得声明密钥。
	ClientSecret string `json:"client_secret,omitempty"`
}

var errCIMD = errors.New("客户端元数据文档无效")

// validate 按第 9.3.3 节校验文档：client_id 与 URL 逐字节一致；redirect_uris 必须存在；
// 不得声明 client_secret 类认证方式。
func (d cimdDocument) validate(clientID string) error {
	if d.ClientID != clientID {
		return fmt.Errorf("%w: 文档中的 client_id 与 URL 不一致", errCIMD)
	}
	if len(d.RedirectURIs) == 0 {
		return fmt.Errorf("%w: 缺少 redirect_uris", errCIMD)
	}
	for _, r := range d.RedirectURIs {
		if u, err := url.Parse(r); err != nil || u.Scheme == "" || u.Fragment != "" {
			return fmt.Errorf("%w: redirect_uri %q 不合法", errCIMD, r)
		}
	}
	switch d.TokenEndpointAuthMethod {
	case "", "none", "private_key_jwt":
	default:
		return fmt.Errorf("%w: 不允许的 token_endpoint_auth_method %q", errCIMD, d.TokenEndpointAuthMethod)
	}
	if d.ClientSecret != "" {
		return fmt.Errorf("%w: 不得包含 client_secret", errCIMD)
	}
	if d.TokenEndpointAuthMethod == AuthPrivateKeyJWT {
		if err := validateKeySource(d.JWKS, d.JWKSURI); err != nil {
			return fmt.Errorf("%w: %v", errCIMD, err)
		}
	}
	return nil
}

// isCIMDClientID 判断 client_id 是否为 CIMD URL：https、有主机与非根路径、无用户信息与 fragment、无点段。
func isCIMDClientID(id string) bool {
	u, err := url.Parse(id)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || strings.Contains(id, "#") {
		return false
	}
	if u.Path == "" || u.Path == "/" {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// domainAllowed 检查 client_id 的主机是否在 oauth.cimd_allowed_domains 白名单中（空 = 允许全部）。
// 白名单项匹配该域名本身及其子域名。
func domainAllowed(clientID string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	u, err := url.Parse(clientID)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, d := range allowed {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" && (host == d || strings.HasSuffix(host, "."+d)) {
			return true
		}
	}
	return false
}

// isLocalhostURI 判断回调是否指向本机（localhost、127.0.0.1、[::1]）。
func isLocalhostURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback() && (ip.Equal(net.IPv4(127, 0, 0, 1)) || ip.Equal(net.IPv6loopback))
}

// allLocalhost 判断全部 redirect_uris 都是本机回调（确认页显示警告，第 9.3.3 节）。
func allLocalhost(uris []string) bool {
	if len(uris) == 0 {
		return false
	}
	for _, u := range uris {
		if !isLocalhostURI(u) {
			return false
		}
	}
	return true
}

// cacheLifetime 按 Cache-Control / Expires 计算缓存时长，上限 24 小时；没有缓存头时为 24 小时。
func cacheLifetime(h http.Header, now time.Time) time.Duration {
	if cc := h.Get("Cache-Control"); cc != "" {
		for _, d := range strings.Split(cc, ",") {
			d = strings.ToLower(strings.TrimSpace(d))
			switch {
			case d == "no-store" || d == "no-cache":
				return 0
			case strings.HasPrefix(d, "max-age="):
				n, err := strconv.ParseInt(strings.TrimPrefix(d, "max-age="), 10, 64)
				if err != nil || n <= 0 {
					return 0
				}
				return min(time.Duration(n)*time.Second, cimdMaxAge)
			}
		}
	}
	if e := h.Get("Expires"); e != "" {
		t, err := http.ParseTime(e)
		if err != nil || !t.After(now) {
			return 0
		}
		return min(t.Sub(now), cimdMaxAge)
	}
	return cimdMaxAge
}

package federation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 自定义连接（个人 MCP）的授权探测与发现（第 23.5.6.1 节，ADR-377、ADR-378）。
// 按 MCP 授权规范 2025-11-25：401 的 WWW-Authenticate → 受保护资源元数据（RFC 9728）→ 授权服务器元数据（RFC 8414 / OIDC 发现）；
// 兼容 2025-03-26 旧版（没有资源元数据时，授权服务器为 MCP 根地址）。

var (
	// errNoAuthMetadata 表示服务要求身份验证，但没有提供可用的授权元数据（只能用令牌）。
	errNoAuthMetadata = errors.New("服务没有提供授权元数据")
	// errNoPKCE 表示授权服务器不支持 PKCE S256（规范要求拒绝）。
	errNoPKCE = errors.New("授权服务器不支持 PKCE S256")
)

// personalClientName 是动态注册时的客户端名称（来自 brand/brand.json）。
var personalClientName = brand.OAuthClientName

const (
	discoveryTimeout   = 10 * time.Second
	discoveryBodyLimit = 1 << 20
)

// bearerChallenge 是 WWW-Authenticate 中 Bearer 挑战的参数。
type bearerChallenge struct {
	ResourceMetadata string
	Scope            string
	Error            string
}

// parseBearerChallenge 从 WWW-Authenticate 头中取出 Bearer 挑战（RFC 9110 §11.6.1 的 auth-param 语法；方案名不区分大小写）。
func parseBearerChallenge(values []string) (bearerChallenge, bool) {
	for _, v := range values {
		var ch bearerChallenge
		inBearer, found := false, false
		i := 0
		skip := func() {
			for i < len(v) && (v[i] == ' ' || v[i] == '\t' || v[i] == ',') {
				i++
			}
		}
		for {
			skip()
			if i >= len(v) {
				break
			}
			start := i
			for i < len(v) && v[i] != ' ' && v[i] != '\t' && v[i] != '=' && v[i] != ',' {
				i++
			}
			tok := v[start:i]
			for i < len(v) && (v[i] == ' ' || v[i] == '\t') {
				i++
			}
			if i < len(v) && v[i] == '=' {
				i++
				for i < len(v) && (v[i] == ' ' || v[i] == '\t') {
					i++
				}
				var val string
				if i < len(v) && v[i] == '"' {
					i++
					var b strings.Builder
					for i < len(v) && v[i] != '"' {
						if v[i] == '\\' && i+1 < len(v) {
							i++
						}
						b.WriteByte(v[i])
						i++
					}
					i++ // 结束引号
					val = b.String()
				} else {
					s := i
					for i < len(v) && v[i] != ',' && v[i] != ' ' && v[i] != '\t' {
						i++
					}
					val = v[s:i]
				}
				if inBearer {
					switch strings.ToLower(tok) {
					case "resource_metadata":
						ch.ResourceMetadata = val
					case "scope":
						ch.Scope = val
					case "error":
						ch.Error = val
					}
				}
				continue
			}
			// 不带 "=" 的记号是新挑战的方案名
			if found {
				return ch, true
			}
			inBearer = strings.EqualFold(tok, "bearer")
			found = inBearer
		}
		if found {
			return ch, true
		}
	}
	return bearerChallenge{}, false
}

func splitOrigin(raw string) (*url.URL, string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, "", false
	}
	origin := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	return u, origin, true
}

// prmCandidates 返回受保护资源元数据的候选地址：挑战头给出的 → 按 MCP 路径插入的 well-known → 根上的 well-known。
func prmCandidates(mcpURL string, ch bearerChallenge) []string {
	var out []string
	if ch.ResourceMetadata != "" {
		out = append(out, ch.ResourceMetadata)
	}
	u, origin, ok := splitOrigin(mcpURL)
	if !ok {
		return out
	}
	if p := strings.Trim(u.Path, "/"); p != "" {
		out = append(out, origin+"/.well-known/oauth-protected-resource/"+p)
	}
	return append(out, origin+"/.well-known/oauth-protected-resource")
}

// asMetadataCandidates 返回授权服务器元数据的候选地址（规范 2025-11-25 "Authorization Server Metadata Discovery"）。
func asMetadataCandidates(issuer string) []string {
	u, origin, ok := splitOrigin(issuer)
	if !ok {
		return nil
	}
	p := strings.Trim(u.Path, "/")
	if p == "" {
		return []string{origin + "/.well-known/oauth-authorization-server", origin + "/.well-known/openid-configuration"}
	}
	return []string{
		origin + "/.well-known/oauth-authorization-server/" + p,
		origin + "/.well-known/openid-configuration/" + p,
		origin + "/" + p + "/.well-known/openid-configuration",
	}
}

// oauthDiscovery 是发现结果与客户端标识（明文保存，不含机密）。
type oauthDiscovery struct {
	Issuer                string   `json:"issuer,omitempty"`
	AuthorizationEndpoint string   `json:"authorizationEndpoint"`
	TokenEndpoint         string   `json:"tokenEndpoint"`
	RegistrationEndpoint  string   `json:"registrationEndpoint,omitempty"`
	Resource              string   `json:"resource"`
	Scopes                []string `json:"scopes,omitempty"`
	ClientID              string   `json:"clientId,omitempty"`
	// ClientSource 是 Client ID 的来源：manual（员工填写）或 dynamic（动态注册）。
	ClientSource string `json:"clientSource,omitempty"`
}

// authConfig 转为管理员外部服务的授权配置，以复用 oauth.go 的授权地址、换令牌与刷新。
func (d oauthDiscovery) authConfig() AuthConfig {
	return AuthConfig{Type: AuthOAuth2, AuthorizationEndpoint: d.AuthorizationEndpoint, TokenEndpoint: d.TokenEndpoint,
		ClientID: d.ClientID, Scopes: d.Scopes}
}

// getJSON 以 GET 读取一个 JSON 文档（10 秒超时、≤ 1 MiB）；非 200 返回错误。
func getJSON(ctx context.Context, doer HTTPDoer, raw string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return fmt.Errorf("元数据地址无效: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := doer.Do(ctx, req)
	if err != nil {
		return fmt.Errorf("读取元数据 %s: %w", raw, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("读取元数据 %s: HTTP %d", raw, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, discoveryBodyLimit))
	if err != nil {
		return fmt.Errorf("读取元数据 %s: %w", raw, err)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("解析元数据 %s: %w", raw, err)
	}
	return nil
}

type protectedResourceMeta struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

type authServerMeta struct {
	Issuer                string    `json:"issuer"`
	AuthorizationEndpoint string    `json:"authorization_endpoint"`
	TokenEndpoint         string    `json:"token_endpoint"`
	RegistrationEndpoint  string    `json:"registration_endpoint"`
	CodeChallengeMethods  *[]string `json:"code_challenge_methods_supported"`
}

// discoverAuth 发现 MCP 服务的授权服务器（ADR-377）。没有可用元数据返回 errNoAuthMetadata；不支持 PKCE S256 返回 errNoPKCE。
func discoverAuth(ctx context.Context, doer HTTPDoer, mcpURL string, ch bearerChallenge) (oauthDiscovery, error) {
	canonical, ok := normalizeEndpoint(mcpURL)
	if !ok {
		return oauthDiscovery{}, errNoAuthMetadata
	}
	var prm protectedResourceMeta
	found := false
	for _, u := range prmCandidates(mcpURL, ch) {
		var m protectedResourceMeta
		if getJSON(ctx, doer, u, &m) == nil && len(m.AuthorizationServers) > 0 && m.AuthorizationServers[0] != "" {
			prm, found = m, true
			break
		}
	}
	var cands []string
	if found {
		cands = asMetadataCandidates(prm.AuthorizationServers[0])
	} else {
		// 2025-03-26 旧版：授权服务器为 MCP 地址去掉路径后的根地址，只有 oauth-authorization-server 一处
		_, origin, _ := splitOrigin(mcpURL)
		cands = asMetadataCandidates(origin)[:1]
	}
	var meta authServerMeta
	got := false
	for _, u := range cands {
		var m authServerMeta
		if getJSON(ctx, doer, u, &m) == nil && m.AuthorizationEndpoint != "" && m.TokenEndpoint != "" {
			meta, got = m, true
			break
		}
	}
	if !got {
		return oauthDiscovery{}, errNoAuthMetadata
	}
	if meta.CodeChallengeMethods != nil {
		if !slices.Contains(*meta.CodeChallengeMethods, "S256") {
			return oauthDiscovery{}, errNoPKCE
		}
	} else if found {
		return oauthDiscovery{}, errNoPKCE
	}
	d := oauthDiscovery{Issuer: meta.Issuer, AuthorizationEndpoint: meta.AuthorizationEndpoint, TokenEndpoint: meta.TokenEndpoint,
		RegistrationEndpoint: meta.RegistrationEndpoint, Resource: canonical}
	if found && prm.Resource != "" {
		d.Resource = prm.Resource
	}
	if sc := strings.Fields(ch.Scope); len(sc) > 0 {
		d.Scopes = sc
	} else if found && len(prm.ScopesSupported) > 0 {
		d.Scopes = prm.ScopesSupported
	}
	return d, nil
}

// registerPersonalClient 向授权服务器动态注册客户端（RFC 7591，ADR-378）。
func registerPersonalClient(ctx context.Context, doer HTTPDoer, endpoint, redirectURI string) (clientID, secret string, err error) {
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	body, _ := json.Marshal(map[string]any{
		"client_name":                personalClientName,
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", "", fmt.Errorf("注册地址无效: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := doer.Do(ctx, req)
	if err != nil {
		return "", "", fmt.Errorf("动态注册客户端: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, discoveryBodyLimit))
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", "", fmt.Errorf("动态注册客户端: HTTP %d", resp.StatusCode)
	}
	var out struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ClientID == "" {
		return "", "", errors.New("动态注册客户端: 响应缺少 client_id")
	}
	return out.ClientID, out.ClientSecret, nil
}

// captureDoer 记录最近一次 401 / 403 响应的状态与 WWW-Authenticate 头。
type captureDoer struct {
	inner  HTTPDoer
	mu     sync.Mutex
	status int
	www    []string
}

func (c *captureDoer) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	resp, err := c.inner.Do(ctx, req)
	if err == nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
		c.mu.Lock()
		c.status, c.www = resp.StatusCode, resp.Header.Values("WWW-Authenticate")
		c.mu.Unlock()
	}
	return resp, err
}

func (c *captureDoer) denied() (int, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status, c.www
}

type probeKind string

const (
	probeReady       probeKind = "ready"
	probeAuth        probeKind = "auth"
	probeUnreachable probeKind = "unreachable"
)

// personalProbe 是一次探测的结果。
type personalProbe struct {
	Kind      probeKind
	Tools     []PersonalTool
	Err       string // 业务化原因
	Status    int    // 401 / 403
	Challenge bearerChallenge
}

// probePersonal 用给定凭据连接并列出工具：成功 → ready；被拒（401 / 403）→ auth（带挑战参数）；其他 → unreachable。
func probePersonal(ctx context.Context, doer HTTPDoer, endpoint, transport string, cred credential) personalProbe {
	cd := &captureDoer{inner: doer}
	lctx, cancel := context.WithTimeout(ctx, personalListTimeout)
	defer cancel()
	tools, err := listPersonalTools(lctx, cd, endpoint, transport, cred)
	if err == nil {
		return personalProbe{Kind: probeReady, Tools: tools}
	}
	if st, www := cd.denied(); st != 0 {
		ch, _ := parseBearerChallenge(www)
		return personalProbe{Kind: probeAuth, Err: personalErrText(err, personalListTimeout), Status: st, Challenge: ch}
	}
	return personalProbe{Kind: probeUnreachable, Err: personalErrText(err, personalListTimeout)}
}

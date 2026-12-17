package wxmp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL 是微信公众平台接口地址。
const DefaultBaseURL = "https://api.weixin.qq.com"

// HTTPDoer 发送 HTTP 请求（*outbound.Client 满足）。
type HTTPDoer interface {
	Do(ctx context.Context, req *http.Request) (*http.Response, error)
}

// APIError 是微信接口返回的错误码。
type APIError struct {
	Code int
	Msg  string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s（微信错误码 %d：%s）", e.Reason(), e.Code, e.Msg)
}

// 常见错误码（服务号「全局返回码说明」）。
const (
	codeBusy           = -1
	codeInvalidToken   = 40001 // access_token 无效（换取令牌时多为 AppSecret 不对）
	codeInvalidAppID   = 40013
	codeIllegalToken   = 40014
	codeInvalidSecret  = 40125
	codeIPNotAllowed   = 40164
	codeIPNotAllowed2  = 61004
	codeTokenExpired   = 42001
	codeWindowClosed   = 45015 // 用户超过 48 小时没有和服务号互动
	codeTooManyReplies = 45047 // 客服消息下发条数超过上限
	codeUnauthorized   = 48001 // 没有接口权限（未认证或不是服务号）
)

// Reason 返回给管理员看的原因。
func (e *APIError) Reason() string {
	switch e.Code {
	case codeInvalidAppID, codeInvalidSecret:
		return "服务号的 AppID 或 AppSecret 不对，请在「企业应用」里核对"
	case codeIPNotAllowed, codeIPNotAllowed2:
		return "平台服务器的出口 IP 不在服务号的 IP 白名单里，请在公众平台「基本配置 → IP 白名单」中添加"
	case codeUnauthorized:
		return "服务号没有客服消息接口权限（需要已认证的服务号）"
	case codeWindowClosed:
		return "用户超过 48 小时没有发消息，服务号不能再主动回复"
	case codeTooManyReplies:
		return "对这条消息的回复条数超过了微信的上限"
	case codeInvalidToken, codeIllegalToken, codeTokenExpired:
		return "访问令牌无效或已过期"
	case codeBusy:
		return "微信服务繁忙，请稍后再试"
	}
	return "微信接口返回错误"
}

// CredentialProblem 表示问题出在服务号配置（凭据、IP 白名单、接口权限），需要管理员处理。
func (e *APIError) CredentialProblem() bool {
	switch e.Code {
	case codeInvalidAppID, codeInvalidSecret, codeIPNotAllowed, codeIPNotAllowed2, codeUnauthorized:
		return true
	}
	return false
}

// WindowClosed 表示超出客服消息的 48 小时窗口。
func (e *APIError) WindowClosed() bool { return e.Code == codeWindowClosed }

func (e *APIError) tokenInvalid() bool {
	return e.Code == codeInvalidToken || e.Code == codeIllegalToken || e.Code == codeTokenExpired
}

// Client 调用公众平台接口：用 stable_token 换取访问令牌（不会让别处正在使用的令牌失效）并缓存，发送客服消息。
type Client struct {
	HTTP    HTTPDoer
	BaseURL string           // 为空时为 DefaultBaseURL
	Now     func() time.Time // 为空时为 time.Now

	mu     sync.Mutex
	tokens map[string]cachedToken // appID → 令牌
}

type cachedToken struct {
	token   string
	secret  string
	expires time.Time
}

// tokenEarly 是提前刷新的余量。
const tokenEarly = 5 * time.Minute

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) base() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return DefaultBaseURL
}

func (c *Client) postJSON(ctx context.Context, path string, q url.Values, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	u := c.base() + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(ctx, req)
	if err != nil {
		return fmt.Errorf("连不上微信服务器: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("读取微信接口响应: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("微信接口返回 HTTP %d", resp.StatusCode)
	}
	var e struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(data, &e); err != nil {
		return fmt.Errorf("微信接口响应无法解析: %w", err)
	}
	if e.ErrCode != 0 {
		return &APIError{Code: e.ErrCode, Msg: e.ErrMsg}
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("微信接口响应无法解析: %w", err)
		}
	}
	return nil
}

// token 返回缓存的访问令牌；force 时强制刷新（只在令牌被判定无效后使用）。
func (c *Client) token(ctx context.Context, appID, secret string, force bool) (string, error) {
	c.mu.Lock()
	if t, ok := c.tokens[appID]; ok && !force && t.secret == secret && c.now().Before(t.expires) {
		c.mu.Unlock()
		return t.token, nil
	}
	c.mu.Unlock()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	body := map[string]any{"grant_type": "client_credential", "appid": appID, "secret": secret, "force_refresh": force}
	if err := c.postJSON(ctx, "/cgi-bin/stable_token", nil, body, &out); err != nil {
		return "", fmt.Errorf("换取服务号访问令牌: %w", err)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("换取服务号访问令牌: 响应中没有令牌")
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 7200 * time.Second
	}
	c.mu.Lock()
	if c.tokens == nil {
		c.tokens = map[string]cachedToken{}
	}
	c.tokens[appID] = cachedToken{token: out.AccessToken, secret: secret, expires: c.now().Add(ttl - tokenEarly)}
	c.mu.Unlock()
	return out.AccessToken, nil
}

// SendText 用客服消息接口给用户发一条文本（用户发消息后 48 小时内可发）。令牌失效时强制刷新后重试一次。
func (c *Client) SendText(ctx context.Context, appID, secret, openID, content string) error {
	body := map[string]any{"touser": openID, "msgtype": "text", "text": map[string]string{"content": content}}
	for attempt := 0; ; attempt++ {
		tok, err := c.token(ctx, appID, secret, attempt > 0)
		if err != nil {
			return err
		}
		err = c.postJSON(ctx, "/cgi-bin/message/custom/send", url.Values{"access_token": {tok}}, body, nil)
		if ae, ok := err.(*APIError); ok && ae.tokenInvalid() && attempt == 0 {
			continue
		}
		if err != nil {
			return fmt.Errorf("发送客服消息: %w", err)
		}
		return nil
	}
}

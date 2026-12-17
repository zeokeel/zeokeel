package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// sessionCookie 是 BFF 会话 Cookie（第 9.2 节）。__Host- 前缀要求 Secure，压测环境可能是 http，
// 因此不用 cookie jar，而是手动保存并在请求中带上。
const sessionCookie = "__Host-zeokeel_sid"

// APIError 是 /api/call 的错误响应（第 10.5.1 节）。
type APIError struct {
	Status  int
	Code    string `json:"code"`
	Message string `json:"message"`
	Body    string
}

func (e *APIError) Error() string {
	body := e.Body
	if len(body) > 500 {
		body = body[:500] + "…"
	}
	return fmt.Sprintf("HTTP %d %s：%s（%s）", e.Status, e.Code, e.Message, body)
}

// Client 以浏览器会话调用平台的 HTTP 能力入口（第 10.11 节）。
type Client struct {
	Base   string // 服务地址，例如 http://127.0.0.1:8080
	Origin string // server.public_url（Origin 校验，第 9.2 节）
	HTTP   *http.Client
	// Retries 是 unavailable / rate_limited / 网络错误的重试次数；RetryDelay 是首次退避。
	Retries    int
	RetryDelay time.Duration
	sid        string
}

// NewClient 返回客户端；origin 为空时等于 base。
func NewClient(base, origin string) *Client {
	base = strings.TrimRight(base, "/")
	if origin == "" {
		origin = base
	}
	return &Client{Base: base, Origin: strings.TrimRight(origin, "/"), HTTP: &http.Client{Timeout: 60 * time.Second}, Retries: 5,
		RetryDelay: 500 * time.Millisecond}
}

// Login 以本地账号登录（POST /auth/login），保存会话 Cookie。
func (c *Client) Login(ctx context.Context, username, password string) error {
	resp, body, err := c.post(ctx, "/auth/login", map[string]string{"username": username, "password": password})
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return apiError(resp.StatusCode, body)
	}
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie && ck.Value != "" {
			c.sid = ck.Value
			return nil
		}
	}
	return fmt.Errorf("登录响应没有会话 Cookie（可能需要第二因素）：%s", body)
}

// SessionID 返回会话 Cookie 的值（k6 脚本可复用管理员会话）。
func (c *Client) SessionID() string { return c.sid }

// Call 调用能力 capID 并把结果值解码到 out（可为 nil）。需要人工确认（428 confirmation_required）时，
// 以发起人本人的会话调用 platform.confirmation.decide 确认执行，返回执行结果（第 10.6.3 节）。
// unavailable、rate_limited 与网络错误按退避重试。
func (c *Client) Call(ctx context.Context, capID string, args, out any) error {
	raw, err := c.call(ctx, capID, args)
	if err != nil {
		var ae *APIError
		if !errors.As(err, &ae) || ae.Code != "confirmation_required" {
			return err
		}
		var conf struct {
			ConfirmationID string `json:"confirmationId"`
		}
		if json.Unmarshal([]byte(ae.Body), &conf) != nil || conf.ConfirmationID == "" {
			return fmt.Errorf("确认响应缺少 confirmationId：%s", ae.Body)
		}
		dr, err := c.call(ctx, "platform.confirmation.decide", map[string]string{"id": conf.ConfirmationID, "decision": "approve"})
		if err != nil {
			return fmt.Errorf("确认 %s：%w", capID, err)
		}
		var d struct {
			Status string          `json:"status"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(dr, &d); err != nil {
			return fmt.Errorf("解码确认结果：%w", err)
		}
		if d.Status != "executed" {
			e := &APIError{Status: http.StatusOK, Code: d.Status, Body: string(d.Error)}
			_ = json.Unmarshal(d.Error, e)
			return fmt.Errorf("%s 确认后执行失败：%w", capID, e)
		}
		raw = d.Result
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("解码 %s 的结果：%w", capID, err)
	}
	return nil
}

func (c *Client) call(ctx context.Context, capID string, args any) (json.RawMessage, error) {
	delay := c.RetryDelay
	for attempt := 0; ; attempt++ {
		resp, body, err := c.post(ctx, "/api/call/"+capID, args)
		if err == nil && resp.StatusCode == http.StatusOK {
			return body, nil
		}
		if err == nil {
			err = apiError(resp.StatusCode, body)
		}
		var ae *APIError
		retryable := !errors.As(err, &ae) || ae.Code == "unavailable" || ae.Code == "rate_limited"
		if !retryable || attempt >= c.Retries || ctx.Err() != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, 10*time.Second)
	}
}

func (c *Client) post(ctx context.Context, path string, v any) (*http.Response, []byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+path, bytes.NewReader(b))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.Origin)
	if c.sid != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: c.sid})
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp, body, err
}

func apiError(status int, body []byte) *APIError {
	e := &APIError{Status: status, Body: string(body)}
	_ = json.Unmarshal(body, e)
	if e.Code == "" {
		e.Code = http.StatusText(status)
	}
	return e
}

// AssertionKey 是服务账号客户端的 ES256 密钥：公钥以 JWKS 登记（platform.oauth.client.create 的 jwks），
// 令牌端点以 private_key_jwt（RFC 7523，第 9.3.2 节推荐）认证。不使用 client_secret：经人工确认执行时，
// 确认结果只保存标识性字段，密钥无法取回。
type AssertionKey struct {
	Key *ecdsa.PrivateKey
	KID string
}

// NewAssertionKey 生成新的 P-256 密钥。
func NewAssertionKey() (*AssertionKey, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	kid := make([]byte, 8)
	_, _ = rand.Read(kid)
	return &AssertionKey{Key: k, KID: "perf-" + hex.EncodeToString(kid)}, nil
}

// JWKS 返回公钥集。
func (k *AssertionKey) JWKS() map[string]any {
	b, _ := k.Key.PublicKey.Bytes() // 0x04 || X || Y
	return map[string]any{"keys": []map[string]any{{
		"kty": "EC", "crv": "P-256", "alg": "ES256", "use": "sig", "kid": k.KID,
		"x": base64.RawURLEncoding.EncodeToString(b[1:33]), "y": base64.RawURLEncoding.EncodeToString(b[33:65]),
	}}}
}

// Assertion 返回客户端断言：iss = sub = clientID，aud = 授权服务器 issuer，有效期 2 分钟，jti 随机。
func (k *AssertionKey) Assertion(clientID, audience string, now time.Time) (string, error) {
	jti := make([]byte, 16)
	_, _ = rand.Read(jti)
	hdr, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT", "kid": k.KID})
	claims, _ := json.Marshal(map[string]any{"iss": clientID, "sub": clientID, "aud": audience, "jti": hex.EncodeToString(jti),
		"iat": now.Unix(), "exp": now.Add(2 * time.Minute).Unix()})
	input := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(input))
	r, sv, err := ecdsa.Sign(rand.Reader, k.Key, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sv.FillBytes(sig[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// Issuer 读取授权服务器元数据中的 issuer（RFC 8414）。
func (c *Client) Issuer(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/.well-known/oauth-authorization-server", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var meta struct {
		Issuer string `json:"issuer"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil || meta.Issuer == "" {
		return "", fmt.Errorf("读取授权服务器元数据（HTTP %d）：%v", resp.StatusCode, err)
	}
	return meta.Issuer, nil
}

// TokenWithAssertion 以 client_credentials + private_key_jwt 取得 resource 的访问令牌（第 9.3.2 节）。
func (c *Client) TokenWithAssertion(ctx context.Context, clientID string, k *AssertionKey, issuer, resource, scope string) (string, error) {
	a, err := k.Assertion(clientID, issuer, time.Now())
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"client_credentials"}, "resource": {resource}, "scope": {scope}, "client_id": {clientID},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"}, "client_assertion": {a}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &out)
	if resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		return "", fmt.Errorf("令牌端点 HTTP %d：%s %s", resp.StatusCode, out.Error, out.Description)
	}
	return out.AccessToken, nil
}

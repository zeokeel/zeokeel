// Package imapi 是企业微信、钉钉、飞书开放接口的协议客户端（ADR-083、084、085）：
// 应用令牌的获取与缓存、扫码 / 客户端内免登的 "code 换用户信息"、个人工作通知、飞书通讯录。
// 登录（auth）、组织同步（platform/orgsync）与工作通知（workflow）共用本包；全部请求经 internal/outbound。
// 本包不记录 code、令牌与密钥；错误消息只含接口名、错误码与厂商返回的说明。
package imapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound"
)

// 厂商（与 platform.idp.kind 相同）。
const (
	VendorWeCom    = "wecom"
	VendorDingTalk = "dingtalk"
	VendorFeishu   = "feishu"
)

// MaxResponseBytes 是响应上限（与通讯录同步相同，16 MB）。
const MaxResponseBytes = 16 << 20

// tokenMargin 是令牌提前刷新的余量：缓存到 expires_in − 300 秒。
const tokenMargin = 300 * time.Second

// ErrNotMember 表示扫码者不是企业成员（企业微信返回 openid 而不是 userid），不能登录。
var ErrNotMember = errors.New("不是企业成员")

// APIError 是厂商接口返回的错误（HTTP 非 2xx 或业务错误码非 0）。
type APIError struct {
	Vendor     string
	API        string
	HTTPStatus int // 0 表示 HTTP 成功、业务错误码非 0
	Code       int
	Msg        string
	permanent  bool
}

func (e *APIError) Error() string {
	if e.HTTPStatus != 0 && e.Code == 0 {
		return fmt.Sprintf("%s %s 返回 HTTP %d: %s", e.Vendor, e.API, e.HTTPStatus, e.Msg)
	}
	return fmt.Sprintf("%s %s 返回错误 %d: %s", e.Vendor, e.API, e.Code, e.Msg)
}

// Permanent 报告错误是否只与单个接收人有关（用户不存在、应用对其不可见等）：这类错误重试也不会成功，
// 工作通知把它记录在任务结果中而不重试；HTTP 非 2xx、网络错误、令牌过期、限流等都可重试。
func (e *APIError) Permanent() bool { return e.permanent }

// Card 是一条工作通知：标题、正文、站点链接（绝对地址）与按钮文字。
type Card struct {
	Title, Body, URL, Button string
}

// Validate 检查标题必填、链接为 http(s) 绝对地址。
func (c Card) Validate() error {
	if strings.TrimSpace(c.Title) == "" {
		return errors.New("工作通知缺少标题")
	}
	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return errors.New("工作通知的链接必须是 http(s) 绝对地址")
		}
	}
	return nil
}

func (c Card) button() string {
	if c.Button == "" {
		return "查看"
	}
	return c.Button
}

// Clients 汇集三家客户端（共用一个出站客户端与令牌缓存）。
type Clients struct {
	WeCom    *WeCom
	DingTalk *DingTalk
	Feishu   *Feishu
	h        *httpc
}

// New 以出站客户端创建三家客户端（默认使用各家公网地址）。
func New(c *outbound.Client) *Clients {
	h := &httpc{c: c, now: time.Now, tokens: map[string]cachedToken{}}
	return &Clients{WeCom: &WeCom{h: h}, DingTalk: &DingTalk{h: h}, Feishu: &Feishu{h: h}, h: h}
}

// SetBaseURLs 把三家的全部接口地址指向同一个地址（测试中的协议 fake）。
func (c *Clients) SetBaseURLs(base string) {
	base = strings.TrimRight(base, "/")
	c.WeCom.BaseURL = base
	c.DingTalk.APIBaseURL, c.DingTalk.OAPIBaseURL = base, base
	c.Feishu.BaseURL = base
}

// SetNow 替换令牌缓存使用的时钟（测试）。
func (c *Clients) SetNow(now func() time.Time) { c.h.now = now }

type cachedToken struct {
	token   string
	expires time.Time
}

// httpc 是共用的 HTTP 调用与令牌缓存。
type httpc struct {
	c   *outbound.Client
	now func() time.Time

	mu     sync.Mutex
	tokens map[string]cachedToken
}

func tokenKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// token 返回缓存的令牌；没有或将过期时调用 fetch（返回令牌与有效秒数）。
func (h *httpc) token(ctx context.Context, key string, fetch func(ctx context.Context) (string, int64, error)) (string, error) {
	h.mu.Lock()
	t, ok := h.tokens[key]
	h.mu.Unlock()
	if ok && h.now().Before(t.expires) {
		return t.token, nil
	}
	tok, ttl, err := fetch(ctx)
	if err != nil {
		return "", err
	}
	if tok == "" {
		return "", errors.New("获取访问令牌：响应缺少令牌")
	}
	h.mu.Lock()
	h.tokens[key] = cachedToken{token: tok, expires: h.now().Add(time.Duration(ttl)*time.Second - tokenMargin)}
	h.mu.Unlock()
	return tok, nil
}

func (h *httpc) dropToken(key string) {
	h.mu.Lock()
	delete(h.tokens, key)
	h.mu.Unlock()
}

// call 发送请求（body 非 nil 时 POST JSON），返回 HTTP 状态与响应体。网络错误不含 URL（URL 中可能有令牌）。
func (h *httpc) call(ctx context.Context, vendor, api, method, rawURL string, header map[string]string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rd)
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s：构造请求: %w", vendor, api, stripURL(err))
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := h.c.DoWith(ctx, req, outbound.RequestOptions{MaxResponseBytes: MaxResponseBytes})
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s 请求失败: %w", vendor, api, stripURL(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s 读取响应: %w", vendor, api, stripURL(err))
	}
	return resp.StatusCode, b, nil
}

// stripURL 去掉 *url.Error 中的完整地址（可能带 access_token）。
func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func truncate(b []byte, n int) string {
	s := string(b)
	if len(s) > n {
		s = s[:n]
	}
	return s
}

// decode 把 2xx 响应解码到 out；非 2xx 返回 APIError（HTTPStatus）。
func decode(vendor, api string, status int, b []byte, out any) error {
	if status < 200 || status > 299 {
		var m struct {
			Code    any    `json:"code"`
			Message string `json:"message"`
			Msg     string `json:"msg"`
		}
		msg := truncate(b, 200)
		if json.Unmarshal(b, &m) == nil {
			if s := m.Message + m.Msg; s != "" {
				msg = s
				if c, ok := m.Code.(string); ok && c != "" {
					msg = c + ": " + s
				}
			}
		}
		return &APIError{Vendor: vendor, API: api, HTTPStatus: status, Msg: msg}
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("%s %s 解析响应: %w", vendor, api, err)
	}
	return nil
}

// truncRunes 按字符截断（各家对标题、正文有长度上限）。
func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/internal/assistant"
)

// Client 通过试用实例的公开 HTTP 接口（/auth/login、/api/call/<能力 ID>）驱动平台，与浏览器中的界面调用同一组能力。
type Client struct {
	base string
	http *http.Client

	mu     sync.Mutex
	minGap time.Duration // 两次调用的最小间隔（规格第 8.12 节写调用限流 5 次/秒）
	last   time.Time
}

// NewClient 创建客户端。resolve 形如 curl 的 "host:port:ip"，把该地址解析到指定 IP；insecure 时不校验证书（自签名）。
func NewClient(base, resolve string, insecure bool) (*Client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("创建 cookie jar: %w", err)
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		Proxy:               nil,
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // 试用实例为自签名证书，由 -insecure 显式开启
		TLSHandshakeTimeout: 10 * time.Second,
	}
	if resolve != "" {
		parts := strings.Split(resolve, ":")
		if len(parts) != 3 {
			return nil, fmt.Errorf("resolve 格式应为 host:port:ip：%q", resolve)
		}
		from, to := parts[0]+":"+parts[1], net.JoinHostPort(parts[2], parts[1])
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr == from {
				addr = to
			}
			return dialer.DialContext(ctx, network, addr)
		}
	} else {
		tr.DialContext = dialer.DialContext
	}
	return &Client{base: strings.TrimRight(base, "/"), http: &http.Client{Jar: jar, Transport: tr}, minGap: 250 * time.Millisecond}, nil
}

// APIError 是平台返回的统一错误结构（第 10 章）中评测关心的字段。
type APIError struct {
	Status    int    `json:"-"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

func (e *APIError) Error() string { return fmt.Sprintf("HTTP %d %s：%s", e.Status, e.Code, e.Message) }

// transient 判断是否值得重试一次（模型侧限流、超时、服务不可用）。
func (e *APIError) transient() bool {
	if e == nil {
		return false
	}
	switch e.Code {
	case "unavailable", "timeout", "rate_limited", "deadline_exceeded", "transport":
		return true
	}
	return e.Retryable || e.Status == http.StatusTooManyRequests || e.Status >= 500
}

func (c *Client) pace(ctx context.Context) error {
	c.mu.Lock()
	wait := time.Until(c.last.Add(c.minGap))
	c.last = time.Now().Add(max(wait, 0))
	c.mu.Unlock()
	if wait <= 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) newRequest(ctx context.Context, path string, body any) (*http.Request, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("编码请求: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("构造请求: %w", err)
	}
	req.Header.Set("Origin", c.base)
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

// Login 以用户名、密码登录，会话 cookie 保存在客户端中。
func (c *Client) Login(ctx context.Context, user, password string) error {
	req, err := c.newRequest(ctx, "/auth/login", map[string]string{"username": user, "password": password})
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("登录: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("登录失败：HTTP %d", resp.StatusCode)
	}
	return nil
}

// Call 调用能力，返回 HTTP 状态与响应体；429 时按 retryAfterMs 等待后重试（最多 30 次）。
func (c *Client) Call(ctx context.Context, capID string, args any) (int, json.RawMessage, error) {
	for i := 0; ; i++ {
		if err := c.pace(ctx); err != nil {
			return 0, nil, err
		}
		req, err := c.newRequest(ctx, "/api/call/"+capID, args)
		if err != nil {
			return 0, nil, err
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return 0, nil, fmt.Errorf("调用 %s: %w", capID, err)
		}
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return 0, nil, fmt.Errorf("读取 %s 的响应: %w", capID, err)
		}
		if resp.StatusCode != http.StatusTooManyRequests || i >= 30 {
			return resp.StatusCode, raw, nil
		}
		var e struct {
			RetryAfterMs int64 `json:"retryAfterMs"`
		}
		_ = json.Unmarshal(raw, &e)
		if err := sleepCtx(ctx, time.Duration(max(e.RetryAfterMs, 300))*time.Millisecond); err != nil {
			return 0, nil, err
		}
	}
}

// CallOK 调用能力，非 200 时返回 *APIError；out 非 nil 时解码结果。
func (c *Client) CallOK(ctx context.Context, capID string, args, out any) error {
	code, raw, err := c.Call(ctx, capID, args)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return decodeAPIError(code, raw)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("解码 %s 的结果: %w", capID, err)
	}
	return nil
}

// Pending 是等待人工确认的调用（第 10.6.3 节）。人工确认是平台的监督机制，只能由用户本人在浏览器的确认页完成：
// 评测驱动只记录确认链接，绝不调用 platform.confirmation.decide。
type Pending struct {
	Capability     string `json:"capability"`
	ConfirmationID string `json:"confirmationId"`
	ConfirmURL     string `json:"confirmUrl"`
	ExpiresAt      string `json:"expiresAt,omitempty"`
}

// CallMutation 调用变更能力：成功返回 (nil, nil)；返回 confirmation_required / confirmation_pending 时返回待确认信息（不等待、不批准）；
// 其他失败返回 *APIError。
func (c *Client) CallMutation(ctx context.Context, capID string, args any) (*Pending, error) {
	code, raw, err := c.Call(ctx, capID, args)
	if err != nil {
		return nil, err
	}
	if code == http.StatusOK {
		return nil, nil
	}
	p := &Pending{Capability: capID}
	var cr struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &cr)
	_ = json.Unmarshal(raw, p)
	if (cr.Code == "confirmation_required" || cr.Code == "confirmation_pending") && p.ConfirmURL != "" {
		return p, nil
	}
	return nil, fmt.Errorf("%s: %w", capID, decodeAPIError(code, raw))
}

func decodeAPIError(code int, raw []byte) *APIError {
	e := &APIError{Status: code}
	if json.Unmarshal(raw, e) != nil || e.Code == "" {
		e.Code = fmt.Sprintf("http_%d", code)
		e.Message = truncate(string(raw), 300)
	}
	return e
}

// Event 是一个 SSE 事件。
type Event struct {
	Name string          `json:"event"`
	Data json.RawMessage `json:"data"`
}

// parseSSE 解析完整的 SSE 流（忽略注释行；多行 data 以换行连接）。
func parseSSE(r io.Reader) ([]Event, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 32<<20)
	var evs []Event
	var name string
	var data []string
	flush := func() {
		if len(data) > 0 {
			evs = append(evs, Event{Name: name, Data: json.RawMessage(strings.Join(data, "\n"))})
		}
		name, data = "", nil
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, ":"):
		default:
			k, v, _ := strings.Cut(line, ":")
			v = strings.TrimPrefix(v, " ")
			switch k {
			case "event":
				name = v
			case "data":
				data = append(data, v)
			}
		}
	}
	flush()
	if err := sc.Err(); err != nil {
		return evs, fmt.Errorf("读取 SSE: %w", err)
	}
	return evs, nil
}

// Turn 是一轮对话（一次 <app>.assistant.chat）的汇总。
type Turn struct {
	ConversationID string
	Text           string
	Tools          []string
	Questions      []assistant.Question
	Proposal       *assistant.Proposal
	ProposalRaw    json.RawMessage
	FixRoundEvents int
	Usage          assistant.Usage
	StopReason     string
	Err            *APIError
	Events         int
}

// summarizeTurn 从事件序列（第 14.5.3 节）汇总一轮对话。
func summarizeTurn(evs []Event) *Turn {
	t := &Turn{Events: len(evs)}
	var text strings.Builder
	for _, ev := range evs {
		switch ev.Name {
		case "conversation":
			var d struct {
				ConversationID string `json:"conversationId"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.ConversationID = d.ConversationID
		case "text_delta":
			var d struct {
				Delta string `json:"delta"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			text.WriteString(d.Delta)
		case "tool_call":
			var d struct {
				Tool string `json:"tool"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.Tools = append(t.Tools, d.Tool)
		case "fix_round":
			t.FixRoundEvents++
		case "question":
			var d struct {
				Questions []assistant.Question `json:"questions"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.Questions = d.Questions
		case "proposal":
			var d struct {
				Proposal json.RawMessage `json:"proposal"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			var p assistant.Proposal
			if err := json.Unmarshal(d.Proposal, &p); err == nil {
				t.Proposal, t.ProposalRaw = &p, d.Proposal
			}
		case "result":
			var d struct {
				ConversationID string          `json:"conversationId"`
				StopReason     string          `json:"stopReason"`
				Usage          assistant.Usage `json:"usage"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.Usage, t.StopReason = d.Usage, d.StopReason
			if t.ConversationID == "" {
				t.ConversationID = d.ConversationID
			}
		case "error":
			e := &APIError{Status: http.StatusOK}
			_ = json.Unmarshal(ev.Data, e)
			t.Err = e
		}
	}
	t.Text = text.String()
	return t
}

// Chat 以 SSE 调用 <app>.assistant.chat（与界面相同的流式接口）。第一个事件之前失败时响应为普通 JSON，转为 Turn.Err。
func (c *Client) Chat(ctx context.Context, app string, args any) (*Turn, error) {
	if err := c.pace(ctx); err != nil {
		return nil, err
	}
	req, err := c.newRequest(ctx, "/api/call/"+app+".assistant.chat", args)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return &Turn{Err: &APIError{Code: "transport", Message: err.Error()}}, nil
	}
	defer resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusOK {
			return &Turn{Err: &APIError{Status: 200, Code: "non_stream", Message: "对话未以 SSE 返回：" + truncate(string(raw), 300)}}, nil
		}
		return &Turn{Err: decodeAPIError(resp.StatusCode, raw)}, nil
	}
	evs, err := parseSSE(resp.Body)
	t := summarizeTurn(evs)
	if err != nil && t.Err == nil {
		t.Err = &APIError{Status: resp.StatusCode, Code: "transport", Message: err.Error()}
	}
	return t, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

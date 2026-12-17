package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

// Manifest 是 test/perf/datagen 输出的清单（与 datagen.Manifest、k6 脚本读取的字段相同）。
type Manifest struct {
	BaseURL  string        `json:"baseUrl"`
	Origin   string        `json:"origin"`
	Users    []string      `json:"users"`
	Password string        `json:"password"`
	Object   string        `json:"object"`
	Apps     []ManifestApp `json:"apps"`
}

// ManifestApp 是清单中的一个压测应用。
type ManifestApp struct {
	Key       string   `json:"key"`
	Object    string   `json:"object"`
	SampleIDs []string `json:"sampleIds"`
	MCPToken  string   `json:"mcpToken,omitempty"`
	Rows      int      `json:"rows"`
}

func loadManifest(path string) (*Manifest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取清单：%w", err)
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("解析清单 %s：%w", path, err)
	}
	if len(m.Apps) == 0 || len(m.Users) == 0 {
		return nil, fmt.Errorf("清单 %s 中没有应用或用户", path)
	}
	return &m, nil
}

// sessionCookie 是会话 Cookie 名（__Host- 要求 Secure，http 压测环境下手动回传，与 k6/lib.js 相同）。
const sessionCookie = "__Host-zeokeel_sid"

// errAbort 表示本次迭代中止（对应 k6 的 fail()）。
var errAbort = errors.New("迭代中止")

// client 发出与 k6/lib.js 相同的请求：同样的路径、头、标签与检查名。
type client struct {
	base, origin string
	hc           *http.Client
	reg          *registry
	xff          bool
}

func newClient(base, origin string, reg *registry, maxConns int, xff bool) *client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = maxConns
	tr.MaxIdleConnsPerHost = maxConns
	tr.MaxConnsPerHost = 0
	return &client{
		base:   strings.TrimRight(base, "/"),
		origin: strings.TrimRight(origin, "/"),
		hc:     &http.Client{Transport: tr, Timeout: 60 * time.Second}, // k6 默认请求超时 60 秒
		reg:    reg,
		xff:    xff,
	}
}

type response struct {
	status  int
	body    []byte
	cookies []*http.Cookie
}

func (r *response) json() map[string]any {
	var m map[string]any
	_ = json.Unmarshal(r.body, &m)
	return m
}

// do 发出请求并记录 http_req_duration / http_req_failed / http_reqs（含 {cap:tag} 子指标）。
// 耗时从发出请求到读完响应体（包含建立连接，比 k6 的 http_req_duration 略保守）。
func (c *client) do(ctx context.Context, method, path string, body any, hdr map[string]string, tag string, ok func(int) bool) *response {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		c.reg.request(tag, 0, 0, false)
		return &response{}
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	t0 := time.Now()
	resp, err := c.hc.Do(req)
	if err != nil {
		c.reg.request(tag, 0, time.Since(t0), false)
		return &response{}
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	d := time.Since(t0)
	good := err == nil && ok(resp.StatusCode)
	c.reg.request(tag, resp.StatusCode, d, good)
	return &response{status: resp.StatusCode, body: b, cookies: resp.Cookies()}
}

func expected(codes ...int) func(int) bool {
	if len(codes) == 0 {
		return func(s int) bool { return s >= 200 && s < 400 } // k6 默认的预期状态
	}
	return func(s int) bool { return slices.Contains(codes, s) }
}

// xffFor 与 lib.js 相同：每个 VU 一个 10.x.y.z 地址，绕开按客户端 IP 的登录限流（需要 server.trusted_proxies）。
func xffFor(vu int) string {
	return fmt.Sprintf("10.%d.%d.%d", (vu>>16)&255, (vu>>8)&255, vu&255)
}

// login 以压测用户登录，返回会话 Cookie 值。
func (c *client) login(ctx context.Context, vu int, username, password string) (string, error) {
	h := map[string]string{"Content-Type": "application/json", "Origin": c.origin}
	if c.xff {
		h["X-Forwarded-For"] = xffFor(vu)
	}
	res := c.do(ctx, http.MethodPost, "/auth/login", map[string]string{"username": username, "password": password}, h, "login", expected())
	c.reg.checkNamed("登录成功", res.status == 200)
	for _, ck := range res.cookies {
		if ck.Name == sessionCookie && ck.Value != "" {
			return ck.Value, nil
		}
	}
	return "", fmt.Errorf("用户 %s 登录失败：HTTP %d %s：%w", username, res.status, res.body, errAbort)
}

// call 调用能力入口 POST /api/call/{capabilityId}；accept 为视为成功的状态码（默认 200）。
func (c *client) call(ctx context.Context, sid, capID string, args any, verb string, accept ...int) *response {
	if len(accept) == 0 {
		accept = []int{200}
	}
	h := map[string]string{"Content-Type": "application/json", "Origin": c.origin, "Cookie": sessionCookie + "=" + sid}
	res := c.do(ctx, http.MethodPost, "/api/call/"+capID, args, h, verb, expected(accept...))
	c.reg.checkNamed(verb+" 成功", slices.Contains(accept, res.status))
	return res
}

// capabilities 是 GET /api/capabilities?app=…（控制台加载能力列表）。
func (c *client) capabilities(ctx context.Context, sid, app string) *response {
	h := map[string]string{"Origin": c.origin, "Cookie": sessionCookie + "=" + sid}
	return c.do(ctx, http.MethodGet, "/api/capabilities?app="+app, nil, h, "capabilities", expected())
}

// rpcMessage 是 JSON-RPC 响应。
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

// parseRPC 解析 JSON 或 SSE（data: 行）形式的 JSON-RPC 响应；无法解析时返回 nil。
func parseRPC(body []byte) *rpcMessage {
	try := func(b []byte) *rpcMessage {
		var m rpcMessage
		if json.Unmarshal(b, &m) != nil || m.JSONRPC != "2.0" || m.ID == nil {
			return nil
		}
		return &m
	}
	if m := try(body); m != nil {
		return m
	}
	for line := range strings.SplitSeq(string(body), "\n") {
		if rest, ok := strings.CutPrefix(line, "data:"); ok {
			if m := try([]byte(strings.TrimSpace(rest))); m != nil {
				return m
			}
		}
	}
	return nil
}

// mcp 以 Bearer 令牌向应用端点发送一条无状态 JSON-RPC 请求（MCP 2025-11-25）。
func (c *client) mcp(ctx context.Context, seq int64, token, appKey, method string, params any, tag string) *rpcMessage {
	if params == nil {
		params = map[string]any{}
	}
	h := map[string]string{
		"Content-Type":         "application/json",
		"Accept":               "application/json, text/event-stream",
		"MCP-Protocol-Version": "2025-11-25",
		"Authorization":        "Bearer " + token,
	}
	res := c.do(ctx, http.MethodPost, "/mcp/apps/"+appKey, map[string]any{"jsonrpc": "2.0", "id": seq, "method": method, "params": params}, h, tag, expected())
	msg := parseRPC(res.body)
	c.reg.checkNamed(tag+" 200", res.status == 200)
	okRPC := msg != nil && len(msg.Error) == 0
	if okRPC && len(msg.Result) > 0 {
		var r struct {
			IsError bool `json:"isError"`
		}
		_ = json.Unmarshal(msg.Result, &r)
		okRPC = !r.IsError
	}
	c.reg.checkNamed(tag+" 无 JSON-RPC 错误", okRPC)
	return msg
}

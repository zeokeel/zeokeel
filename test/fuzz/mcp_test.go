package fuzz

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
)

const mcpPublicURL = "https://paas.example.com"

type mcpTokens struct{}

func (mcpTokens) VerifyBearer(_ context.Context, token, _ string) (*contract.Principal, error) {
	if token != "t-write" {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "令牌无效")
	}
	return &contract.Principal{UserID: uuid.MustParse("01900000-0000-7000-8000-000000000001"), ClientID: "https://client.example.org/cimd.json",
		Scopes: []string{"app:crm:write", "platform:admin"}, Channel: contract.ChannelMCP}, nil
}

type mcpRegistry struct{}

var mcpSchema = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"filter":{"type":"object"},"limit":{"type":"integer","maximum":200}}}`)

func mcpTools() []mcpserver.ToolSpec {
	q := contract.Annotations{ReadOnly: true, Idempotent: true}
	read, write := []string{"app:crm:read"}, []string{"app:crm:write"}
	return []mcpserver.ToolSpec{
		{Name: "opportunity_query", CapabilityID: "crm.opportunity.query", Kind: contract.KindQuery, Verb: contract.VerbQuery, Object: "opportunity",
			Title: "查询商机", Description: "查询商机列表", Input: mcpSchema, Output: json.RawMessage(`{"type":"object"}`), Annotations: q,
			Risk: contract.RiskLow, Tier: contract.TierCore, Scopes: read},
		{Name: "opportunity_get", CapabilityID: "crm.opportunity.get", Kind: contract.KindQuery, Verb: contract.VerbGet, Object: "opportunity",
			Title: "读取商机", Description: "按 ID 读取", Input: mcpSchema, Annotations: q, Risk: contract.RiskLow, Tier: contract.TierExtended, Scopes: read},
		{Name: "opportunity_create", CapabilityID: "crm.opportunity.create", Kind: contract.KindMutation, Verb: contract.VerbCreate, Object: "opportunity",
			Title: "新建商机", Description: "新建", Input: mcpSchema, Risk: contract.RiskLow, Tier: contract.TierCore, Scopes: write},
		{Name: "opportunity_delete", CapabilityID: "crm.opportunity.delete", Kind: contract.KindMutation, Verb: contract.VerbDelete,
			Title: "删除商机", Description: "删除", Input: mcpSchema, Annotations: contract.Annotations{Destructive: true},
			Risk: contract.RiskMedium, Tier: contract.TierExtended, Scopes: write},
		{Name: "opportunity_confirm", CapabilityID: "crm.opportunity.confirm", Kind: contract.KindMutation, Verb: contract.VerbAction,
			Title: "需确认动作", Description: "需要人工确认", Input: mcpSchema, Risk: contract.RiskHigh, Confirm: contract.ConfirmHuman,
			Tier: contract.TierCore, Scopes: write},
	}
}

func (mcpRegistry) Endpoint(_ context.Context, _ *contract.Principal, app string) (*mcpserver.EndpointView, error) {
	switch app {
	case "":
		return &mcpserver.EndpointView{}, nil
	case "crm":
		return &mcpserver.EndpointView{Tools: mcpTools(), Stage: mcpserver.StageWrite, SnapshotNo: 7, AuthzKey: "roles:sales",
			Objects: []mcpserver.ObjectSpec{}}, nil
	case "full":
		return &mcpserver.EndpointView{Tools: mcpTools(), Stage: mcpserver.StageWrite, Exposure: mcpserver.ExposureFull, SnapshotNo: 1}, nil
	}
	return nil, contract.Errorf(contract.CodeNotFound, "应用不存在")
}

func (mcpRegistry) Invoke(_ context.Context, _ *contract.Principal, id string, args json.RawMessage) (*contract.Result, error) {
	switch {
	case strings.HasSuffix(id, ".confirm"):
		return nil, &contract.Error{Code: contract.CodeConfirmationRequired, Message: "需要人工确认",
			Details: map[string]any{"confirmUrl": mcpPublicURL + "/confirm/01900000-0000-7000-8000-00000000c0f1",
				"confirmationId": "01900000-0000-7000-8000-00000000c0f1", "expiresAt": time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)}}
	case strings.HasSuffix(id, ".delete"):
		return nil, contract.Errorf(contract.CodeNotFound, "记录不存在")
	}
	return &contract.Result{Value: map[string]any{"capability": id, "args": json.RawMessage(args)}}, nil
}

func newMCPHandler(tb testing.TB) *mcpserver.Handler {
	h, err := mcpserver.New(mcpserver.Options{
		PublicURL: mcpPublicURL, APIGroup: "zeokeel.com", Version: "fuzz",
		Tokens: mcpTokens{}, Registry: mcpRegistry{}, Signer: mcpserver.NewHMACSigner([]byte("fuzz-key")),
		ConfirmWait: 10 * time.Millisecond, ConfirmPoll: 5 * time.Millisecond, ProgressEvery: 5 * time.Millisecond,
	})
	if err != nil {
		tb.Fatal(err)
	}
	return h
}

var mcpSeeds = []struct {
	body, version, path string
}{
	{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "2025-11-25", "/mcp/apps/crm"},
	{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`, "", "/mcp/apps/crm"},
	{`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"opportunity_query","arguments":{"limit":5}}}`, "2025-11-25", "/mcp/apps/crm"},
	{`{"jsonrpc":"2.0","id":"x","method":"tools/call","params":{"name":"opportunity_confirm","arguments":{},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{"elicitation":{"url":{}}},"io.modelcontextprotocol/clientInfo":{"name":"c","version":"1"}}}}`, "2026-07-28", "/mcp/apps/crm"},
	{`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"catalog_search","arguments":{"query":"商机"}}}`, "2025-11-25", "/mcp/apps/crm"},
	{`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"catalog_invoke","arguments":{"capability":"crm.opportunity.delete","arguments":{"id":"x"}}}}`, "2025-11-25", "/mcp/apps/crm"},
	{`{"jsonrpc":"2.0","id":5,"method":"resources/list"}`, "2025-11-25", "/mcp/apps/full"},
	{`{"jsonrpc":"2.0","id":6,"method":"prompts/list"}`, "2025-11-25", "/mcp/platform"},
	{`[{"jsonrpc":"2.0","id":1,"method":"tools/list"},{"jsonrpc":"2.0","method":"notifications/initialized"}]`, "2025-11-25", "/mcp/apps/crm"},
	{`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`, "2025-11-25", "/mcp/apps/crm"},
	{`{"jsonrpc":"1.0","id":null,"method":7}`, "1999-01-01", "/mcp/apps/nope"},
	{`{"jsonrpc":"2.0","id":7,"method":"server/discover"}`, "2026-07-28", "/mcp/apps/crm"},
}

// FuzzMCPRequest：任意请求体、MCP-Protocol-Version 与端点路径经 Streamable HTTP 适配器处理。不变式：
//  1. 不崩溃，不返回 5xx（假注册表不会产生内部错误，任何 5xx 都是请求解析或适配器缺陷）；
//  2. JSON 响应体是合法 JSON；SSE 响应的每个 data 行是合法 JSON；
//  3. 响应中的 JSON-RPC 消息都声明 "jsonrpc":"2.0"。
func FuzzMCPRequest(f *testing.F) {
	for _, s := range mcpSeeds {
		f.Add([]byte(s.body), s.version, s.path)
	}
	h := newMCPHandler(f)
	f.Fuzz(func(t *testing.T, body []byte, version, path string) {
		if len(body) > 64<<10 || !strings.HasPrefix(path, "/mcp/") || strings.ContainsAny(path, " ?#%") {
			return
		}
		// 含控制字符的路径不是合法的请求地址（HTTP 服务在解析请求行时就拒绝），不进入适配器
		for _, c := range path {
			if c < 0x20 || c == 0x7f {
				return
			}
		}
		for _, c := range version {
			if c < 0x20 || c > 0x7e {
				return
			}
		}
		req := httptest.NewRequest(http.MethodPost, "http://paas.example.com"+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer t-write")
		if version != "" {
			req.Header.Set("MCP-Protocol-Version", version)
		}
		ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
		defer cancel()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req.WithContext(ctx))
		if rec.Code >= 500 {
			t.Fatalf("%s %q：状态 %d：%s", path, body, rec.Code, rec.Body.String())
		}
		if err := checkMCPBody(rec.Header().Get("Content-Type"), rec.Body.Bytes()); err != "" {
			t.Fatalf("%s %q：%s\n%s", path, body, err, rec.Body.String())
		}
	})
}

// checkMCPBody 检查响应体：JSON 为合法 JSON，SSE 的 data 行为合法 JSON；JSON-RPC 消息带 "jsonrpc":"2.0"。
func checkMCPBody(contentType string, body []byte) string {
	var payloads [][]byte
	switch {
	case strings.HasPrefix(contentType, "application/json"):
		if len(bytes.TrimSpace(body)) == 0 {
			return ""
		}
		payloads = append(payloads, body)
	case strings.HasPrefix(contentType, "text/event-stream"):
		sc := bufio.NewScanner(bytes.NewReader(body))
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data:"); ok {
				payloads = append(payloads, []byte(strings.TrimSpace(d)))
			}
		}
	default:
		return ""
	}
	for _, p := range payloads {
		var v any
		if err := json.Unmarshal(p, &v); err != nil {
			return "响应不是合法 JSON：" + err.Error()
		}
		msgs := []any{v}
		if arr, ok := v.([]any); ok {
			msgs = arr
		}
		for _, m := range msgs {
			obj, ok := m.(map[string]any)
			if !ok {
				continue
			}
			if _, rpc := obj["id"]; rpc || obj["method"] != nil || obj["error"] != nil || obj["result"] != nil {
				if obj["jsonrpc"] != "2.0" {
					return "JSON-RPC 消息缺少 jsonrpc 2.0"
				}
			}
		}
	}
	return ""
}

func TestCheckMCPBody(t *testing.T) {
	cases := []struct {
		ct, body string
		ok       bool
	}{
		{"application/json", `{"jsonrpc":"2.0","id":1,"result":{}}`, true},
		{"application/json", ``, true},
		{"application/json", `{"id":1,"result":{}}`, false},
		{"application/json", `{"id":1`, false},
		{"text/event-stream", "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n", true},
		{"text/event-stream", "data: {bad\n\n", false},
		{"text/plain", "anything", true},
		{"application/json", `{"error":"invalid_token"}`, false},
	}
	for _, c := range cases {
		if got := checkMCPBody(c.ct, []byte(c.body)) == ""; got != c.ok {
			t.Errorf("%s %q：ok = %v，期望 %v", c.ct, c.body, got, c.ok)
		}
	}
}

// TestMCPSeedsReachHandler 防止模糊目标空转：tools/list 与 tools/call 种子得到成功的 JSON-RPC 响应。
func TestMCPSeedsReachHandler(t *testing.T) {
	h := newMCPHandler(t)
	for _, s := range mcpSeeds[:3] {
		req := httptest.NewRequest(http.MethodPost, "http://paas.example.com"+s.path, strings.NewReader(s.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer t-write")
		if s.version != "" {
			req.Header.Set("MCP-Protocol-Version", s.version)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"result"`) {
			t.Fatalf("%s：%d %s", s.body, rec.Code, rec.Body.String())
		}
	}
}

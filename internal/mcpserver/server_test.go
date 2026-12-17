package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const (
	v2026     = "2026-07-28"
	v2025     = "2025-11-25"
	publicURL = "https://paas.example.com"
)

var (
	testUser   = uuid.MustParse("01900000-0000-7000-8000-000000000001")
	otherUser  = uuid.MustParse("01900000-0000-7000-8000-000000000002")
	testClient = "https://client.example.org/cimd.json"
)

// ---------- 假实现 ----------

type fakeTokens struct {
	mu        sync.Mutex
	resources []string
}

func (f *fakeTokens) VerifyBearer(_ context.Context, token, resource string) (*contract.Principal, error) {
	f.mu.Lock()
	f.resources = append(f.resources, resource)
	f.mu.Unlock()
	scopes := map[string][]string{
		"t-read":  {"app:crm:read", "app:ro:read", "app:full:read", "platform:read", "app:ui:read", "app:cg:read"},
		"t-write": {"app:crm:write", "app:ro:write", "app:full:write", "platform:admin", "app:ui:write", "app:uic:write"},
		"t-other": {"app:crm:write"},
		"t-min":   {"offline_access"},
	}[token]
	if scopes == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "令牌无效")
	}
	uid := testUser
	if token == "t-other" {
		uid = otherUser
	}
	return &contract.Principal{UserID: uid, ClientID: testClient, Scopes: scopes, Channel: contract.ChannelMCP}, nil
}

func (f *fakeTokens) lastResource() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.resources) == 0 {
		return ""
	}
	return f.resources[len(f.resources)-1]
}

var objSchema = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`)
var outSchema = json.RawMessage(`{"type":"object"}`)

func crmTools(app string) []ToolSpec {
	read := []string{"app:" + app + ":read"}
	write := []string{"app:" + app + ":write"}
	q := contract.Annotations{ReadOnly: true, Idempotent: true}
	return []ToolSpec{
		{Name: "opportunity_query", CapabilityID: app + ".opportunity.query", Kind: contract.KindQuery, Verb: contract.VerbQuery, Object: "opportunity",
			Title: "查询商机", Description: "查询商机列表", Input: objSchema, Output: outSchema, Annotations: q,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierCore, Scopes: read},
		{Name: "opportunity_win", CapabilityID: app + ".opportunity.win", Kind: contract.KindMutation, Verb: contract.VerbTransition,
			Title: "赢单", Description: "将商机标记为赢单", Input: objSchema, Output: outSchema,
			Annotations: contract.Annotations{Destructive: true},
			Risk:        contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierCore, Scopes: write},
		{Name: "opportunity_fail", CapabilityID: app + ".opportunity.fail", Kind: contract.KindMutation, Verb: contract.VerbAction,
			Title: "失败动作", Description: "总是返回校验失败", Input: objSchema, Output: outSchema,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierCore, Scopes: write},
		{Name: "opportunity_confirm", CapabilityID: app + ".opportunity.confirm", Kind: contract.KindMutation, Verb: contract.VerbAction,
			Title: "需确认动作", Description: "需要人工确认", Input: objSchema, Output: outSchema,
			Risk: contract.RiskHigh, Confirm: contract.ConfirmHuman, Tier: contract.TierCore, Scopes: write},
		{Name: "opportunity_delete", CapabilityID: app + ".opportunity.delete", Kind: contract.KindMutation, Verb: contract.VerbDelete,
			Title: "删除商机", Description: "删除一条商机记录", Input: objSchema, Output: outSchema,
			Annotations: contract.Annotations{Destructive: true}, Details: json.RawMessage(`{"fields":{"id":"记录 ID"}}`),
			Risk: contract.RiskMedium, Confirm: contract.ConfirmNone, Tier: contract.TierExtended, Scopes: write},
		{Name: "opportunity_history", CapabilityID: app + ".opportunity.history", Kind: contract.KindQuery, Verb: contract.VerbHistory,
			Title: "商机历史", Description: "查看商机的修改历史", Input: objSchema, Output: outSchema, Annotations: q,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierExtended, Scopes: read},
		{Name: "opportunity_get", CapabilityID: app + ".opportunity.get", Kind: contract.KindQuery, Verb: contract.VerbGet, Object: "opportunity",
			Title: "读取商机", Description: "按 ID 读取一条商机", Input: objSchema, Output: outSchema, Annotations: q,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierExtended, Scopes: read},
		{Name: "file_get", CapabilityID: app + ".file.get", Kind: contract.KindQuery,
			Title: "读取附件", Description: "返回附件的下载链接", Input: objSchema, Output: outSchema, Annotations: q,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierExtended, Scopes: read},
		{Name: "secret_get", CapabilityID: app + ".secret.get", Kind: contract.KindQuery, Object: "secret",
			Title: "读取密钥", Description: "仅界面", Input: objSchema, Annotations: q,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierHidden, Scopes: read},
		{Name: "opportunity_export", CapabilityID: app + ".opportunity.export", Kind: contract.KindJob, Verb: contract.VerbExport, Object: "opportunity",
			Title: "导出商机", Description: "把商机导出为 XLSX 文件", Input: objSchema, Output: outSchema,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierExtended, Scopes: write},
		{Name: "opportunity_import", CapabilityID: app + ".import.fail", Kind: contract.KindJob,
			Title: "导入商机", Description: "从 XLSX 文件导入商机", Input: objSchema, Output: outSchema,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierExtended, Scopes: write},
		{Name: "secret_list", CapabilityID: app + ".secret.list", Kind: contract.KindQuery,
			Title: "密钥列表", Description: "仅界面", Input: objSchema, Annotations: q,
			Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Tier: contract.TierHidden, Scopes: read},
	}
}

type fakeRegistry struct {
	mu    sync.Mutex
	calls []string
	args  []string
	users []uuid.UUID
	// snapshot 覆盖 crm 视图的快照号（0 表示默认 41）。
	snapshot atomic.Int64
	// endpoints 统计 Endpoint 调用次数。
	endpoints atomic.Int64
	// envs 记录 Endpoint 与 Invoke 收到的 Principal.Env。
	envs []contract.Env
}

func (f *fakeRegistry) Endpoint(_ context.Context, p *contract.Principal, app string) (*EndpointView, error) {
	if p == nil || p.Channel != contract.ChannelMCP {
		return nil, errors.New("principal 未设置 MCP 通道")
	}
	f.endpoints.Add(1)
	f.mu.Lock()
	f.envs = append(f.envs, p.Env)
	f.mu.Unlock()
	switch app {
	case "":
		return &EndpointView{Tools: []ToolSpec{
			{Name: "user_me", CapabilityID: "platform.user.me", Kind: contract.KindQuery, Title: "当前用户", Description: "返回当前用户",
				Input: json.RawMessage(`{"type":"object"}`), Output: outSchema, Annotations: contract.Annotations{ReadOnly: true, Idempotent: true},
				Risk: contract.RiskLow, Tier: contract.TierCore, Scopes: []string{"platform:read"}},
		}}, nil
	case "crm":
		snap := f.snapshot.Load()
		if snap == 0 {
			snap = 41
		}
		return &EndpointView{Tools: crmTools("crm"), Stage: StageWrite, SnapshotNo: snap, AuthzKey: "roles:sales",
			Prompts: crmPrompts(), Objects: crmObjects("crm")}, nil
	case "full":
		return &EndpointView{Tools: crmTools("full"), Stage: StageWrite, Exposure: ExposureFull, SnapshotNo: 1}, nil
	case "ui":
		return &EndpointView{Tools: append(crmTools("ui"), uiTools("ui")...), Stage: StageWrite, SnapshotNo: 1, ApprovalDecideNoConfirm: true}, nil
	case "uic":
		return &EndpointView{Tools: append(crmTools("uic"), uiTools("uic")...), Stage: StageWriteConfirm, SnapshotNo: 1}, nil
	case "uid":
		return &EndpointView{Tools: append(crmTools("uid"), uiTools("uid")...), Stage: StageWrite, SnapshotNo: 1}, nil
	case "cg":
		return &EndpointView{Tools: append(crmTools("cg"), confirmationGetTool()), Stage: StageReadonly, SnapshotNo: 1}, nil
	case "ro":
		return &EndpointView{Tools: crmTools("ro"), Stage: StageReadonly, SnapshotNo: 1, Objects: crmObjects("ro")}, nil
	}
	return nil, contract.Errorf(contract.CodeNotFound, "应用不存在")
}

func (f *fakeRegistry) Invoke(_ context.Context, p *contract.Principal, id string, args json.RawMessage) (*contract.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, id)
	f.args = append(f.args, string(args))
	f.users = append(f.users, p.UserID)
	f.envs = append(f.envs, p.Env)
	f.mu.Unlock()
	switch {
	case strings.HasSuffix(id, ".fail"):
		return nil, &contract.Error{Code: contract.CodeValidationFailed, Message: "折扣超过 30% 必须填写理由",
			FieldErrors: []contract.FieldError{{Field: "reason", Reason: "FieldValueRequired", Message: "必填"}}}
	case strings.HasSuffix(id, ".confirm"):
		return nil, &contract.Error{Code: contract.CodeConfirmationRequired, Message: "需要人工确认",
			Details: map[string]any{"confirmUrl": publicURL + "/confirm/" + confID.String(), "confirmationId": confID.String(),
				"expiresAt": time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)}}
	case strings.HasSuffix(id, ".secret.list"):
		return nil, fmt.Errorf("x: %w", ErrCapabilityNotFound)
	case strings.HasSuffix(id, ".get") && strings.Contains(string(args), "missing"):
		return nil, contract.Errorf(contract.CodeNotFound, "记录不存在")
	case strings.HasSuffix(id, ".get") && strings.Contains(string(args), "boom"):
		return nil, contract.Errorf(contract.CodeUnavailable, "数据库不可用")
	case strings.HasSuffix(id, ".export"):
		return &contract.Result{Value: map[string]any{"jobId": "job-1", "status": "queued"}}, nil
	case id == "platform.user.me":
		return &contract.Result{Value: map[string]any{"id": p.UserID.String()}}, nil
	}
	return &contract.Result{Value: map[string]any{"capability": id, "ok": true}, Meta: map[string]any{MetaSnapshotNo: int64(42)}}, nil
}

func (f *fakeRegistry) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

var confID = uuid.MustParse("01900000-0000-7000-8000-00000000c0f1")

type fakeConfirmations struct {
	mu sync.Mutex
	c  *Confirmation
}

func (f *fakeConfirmations) set(c *Confirmation) { f.mu.Lock(); f.c = c; f.mu.Unlock() }

func (f *fakeConfirmations) GetConfirmation(_ context.Context, id uuid.UUID) (*Confirmation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.c == nil || f.c.ID != id {
		return nil, contract.Errorf(contract.CodeNotFound, "确认不存在")
	}
	c := *f.c
	return &c, nil
}

// ---------- 测试环境 ----------

type env struct {
	h      *Handler
	srv    *httptest.Server
	tokens *fakeTokens
	reg    *fakeRegistry
	confs  *fakeConfirmations
}

func newEnv(t *testing.T, mod ...func(*Options)) *env {
	t.Helper()
	e := &env{tokens: &fakeTokens{}, reg: &fakeRegistry{}, confs: &fakeConfirmations{}}
	opts := Options{
		PublicURL:      publicURL,
		AllowedOrigins: []string{"https://tools.example.org"},
		APIGroup:       "paas.example.com",
		Tokens:         e.tokens,
		Registry:       e.reg,
		Confirmations:  e.confs,
		Signer:         NewHMACSigner([]byte("test-key")),
		ConfirmWait:    300 * time.Millisecond,
		ConfirmPoll:    20 * time.Millisecond,
		ProgressEvery:  50 * time.Millisecond,
	}
	for _, m := range mod {
		m(&opts)
	}
	h, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	e.h = h
	e.srv = httptest.NewServer(h)
	t.Cleanup(e.srv.Close)
	return e
}

type bearer struct {
	token string
	base  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

func (e *env) connect(t *testing.T, path, token, version string, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	tr := &mcp.StreamableClientTransport{
		Endpoint:   e.srv.URL + path,
		HTTPClient: &http.Client{Transport: bearer{token, http.DefaultTransport}},
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, opts).
		Connect(t.Context(), tr, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatalf("connect %s: %v", version, err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

type rawResp struct {
	status int
	header http.Header
	rpc    map[string]any // JSON-RPC 响应
	body   string
}

// raw 发送原始 JSON-RPC 请求；version 为 2026-07-28 时自动带 _meta 三元组与 Mcp-Method/Mcp-Name 头（可被 hdr 覆盖）。
func (e *env) raw(t *testing.T, path, token, version, method string, params map[string]any, hdr map[string]string) rawResp {
	t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	h := map[string]string{"MCP-Protocol-Version": version}
	if version >= v2026 {
		if _, preset := params["_meta"]; !preset {
			params["_meta"] = map[string]any{
				"io.modelcontextprotocol/protocolVersion":    version,
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
				"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "raw", "version": "1"},
			}
		}
		h["Mcp-Method"] = method
		if n, ok := params["name"].(string); ok {
			h["Mcp-Name"] = n
		}
	}
	for k, v := range hdr {
		h[k] = v
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest("POST", e.srv.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range h {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	r := rawResp{status: resp.StatusCode, header: resp.Header, body: string(b)}
	r.rpc = parseRPC(string(b))
	return r
}

// parseRPC 从 JSON 或 SSE 响应体中取出带 id 的 JSON-RPC 响应。
func parseRPC(body string) map[string]any {
	try := func(s string) map[string]any {
		var m map[string]any
		if json.Unmarshal([]byte(s), &m) == nil {
			if _, ok := m["id"]; ok {
				return m
			}
		}
		return nil
	}
	if m := try(body); m != nil {
		return m
	}
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 1<<20), 1<<22)
	for sc.Scan() {
		if d, ok := strings.CutPrefix(sc.Text(), "data:"); ok {
			if m := try(strings.TrimSpace(d)); m != nil {
				return m
			}
		}
	}
	return nil
}

func toolNames(ts []*mcp.Tool) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Name)
	}
	slices.Sort(out)
	return out
}

func textOf(r *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

// ---------- 测试 ----------

func TestListAndCall_BothProtocols(t *testing.T) {
	e := newEnv(t)
	for _, v := range []string{v2026, v2025} {
		t.Run(v, func(t *testing.T) {
			cs := e.connect(t, "/mcp/apps/crm", "t-write", v, nil)
			lt, err := cs.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"catalog_describe", "catalog_invoke", "catalog_search",
				"opportunity_confirm", "opportunity_fail", "opportunity_query", "opportunity_win"}
			if got := toolNames(lt.Tools); !slices.Equal(got, want) {
				t.Fatalf("tools = %v, want %v", got, want)
			}
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_query", Arguments: map[string]any{"id": "1"}})
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError {
				t.Fatalf("unexpected error result: %s", textOf(res))
			}
			sc, _ := json.Marshal(res.StructuredContent)
			if !strings.Contains(string(sc), `"capability":"crm.opportunity.query"`) {
				t.Fatalf("structuredContent = %s", sc)
			}
			if !strings.Contains(textOf(res), `"capability":"crm.opportunity.query"`) {
				t.Fatalf("text = %s", textOf(res))
			}
			snap, _ := json.Marshal(res.Meta["com.example.paas/snapshot"])
			if string(snap) != `{"app":"crm","snapshot":42}` {
				t.Fatalf("_meta = %v", res.Meta)
			}
		})
	}
	if got := e.reg.called(); len(got) != 2 || got[0] != "crm.opportunity.query" {
		t.Fatalf("registry calls = %v", got)
	}
}

func TestPlatformEndpoint(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/platform", "t-read", v2026, nil)
	lt, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(lt.Tools); !slices.Contains(got, "user_me") || !slices.Contains(got, "catalog_search") {
		t.Fatalf("tools = %v", got)
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "user_me"})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %v", err, res)
	}
	if e.tokens.lastResource() != publicURL+"/mcp/platform" {
		t.Fatalf("resource = %q", e.tokens.lastResource())
	}
	if _, ok := res.Meta["com.example.paas/snapshot"]; ok {
		t.Fatalf("platform result without snapshot must not carry snapshot meta: %v", res.Meta)
	}
}

func TestAudienceIsCanonicalEndpointURI(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.PublicURL = "HTTPS://Paas.Example.com:443/" })
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tools/list", nil, nil)
	if r.status != 200 {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	if got := e.tokens.lastResource(); got != "https://paas.example.com/mcp/apps/crm" {
		t.Fatalf("resource = %q", got)
	}
}

func TestAnnotationsAllExplicit(t *testing.T) {
	e := newEnv(t, func(o *Options) {})
	for _, path := range []string{"/mcp/apps/crm", "/mcp/apps/full"} {
		r := e.raw(t, path, "t-read", v2026, "tools/list", nil, nil)
		tools := r.rpc["result"].(map[string]any)["tools"].([]any)
		for _, x := range tools {
			tl := x.(map[string]any)
			ann, ok := tl["annotations"].(map[string]any)
			if !ok {
				t.Fatalf("%s: no annotations", tl["name"])
			}
			for _, k := range []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"} {
				if _, ok := ann[k].(bool); !ok {
					t.Errorf("%s: annotation %s missing (%v)", tl["name"], k, ann)
				}
			}
			if tl["name"] == "opportunity_query" {
				if ann["readOnlyHint"] != true || ann["destructiveHint"] != false || ann["idempotentHint"] != true || ann["openWorldHint"] != false {
					t.Errorf("query annotations = %v", ann)
				}
				if tl["title"] != "查询商机" || tl["outputSchema"] == nil || tl["inputSchema"] == nil {
					t.Errorf("tool = %v", tl)
				}
			}
			if tl["name"] == "catalog_invoke" {
				if ann["readOnlyHint"] != false || ann["destructiveHint"] != true || ann["idempotentHint"] != false || ann["openWorldHint"] != true {
					t.Errorf("catalog_invoke annotations = %v", ann)
				}
				if _, ok := tl["outputSchema"]; ok {
					t.Errorf("catalog_invoke must not declare outputSchema")
				}
			}
		}
	}
}

func TestErrorResultHasNoStructuredContent(t *testing.T) {
	e := newEnv(t)
	for _, v := range []string{v2026, v2025} {
		r := e.raw(t, "/mcp/apps/crm", "t-write", v, "tools/call", map[string]any{"name": "opportunity_fail", "arguments": map[string]any{}}, nil)
		res, ok := r.rpc["result"].(map[string]any)
		if !ok {
			t.Fatalf("%s: %s", v, r.body)
		}
		if res["isError"] != true {
			t.Fatalf("%s: isError missing: %v", v, res)
		}
		if _, ok := res["structuredContent"]; ok {
			t.Fatalf("%s: error result carries structuredContent: %v", v, res)
		}
		text := res["content"].([]any)[0].(map[string]any)["text"].(string)
		if !strings.Contains(text, "折扣超过 30% 必须填写理由") || !strings.Contains(text, `"code":"validation_failed"`) ||
			!strings.Contains(text, `"fieldErrors"`) {
			t.Fatalf("%s: text = %s", v, text)
		}
	}
}

func TestHeaderMismatch(t *testing.T) {
	e := newEnv(t)
	r := e.raw(t, "/mcp/apps/crm", "t-write", v2026, "tools/call",
		map[string]any{"name": "opportunity_win", "arguments": map[string]any{}},
		map[string]string{"Mcp-Name": "opportunity_query"})
	if r.status != 400 {
		t.Fatalf("status = %d: %s", r.status, r.body)
	}
	code := r.rpc["error"].(map[string]any)["code"].(float64)
	if code != -32020 {
		t.Fatalf("code = %v", code)
	}
	// Base64 哨兵格式先解码
	r = e.raw(t, "/mcp/apps/crm", "t-write", v2026, "tools/call",
		map[string]any{"name": "opportunity_query", "arguments": map[string]any{}},
		map[string]string{"Mcp-Name": "=?base64?b3Bwb3J0dW5pdHlfcXVlcnk=?="})
	if r.status != 200 || r.rpc["result"] == nil {
		t.Fatalf("base64 name: %d %s", r.status, r.body)
	}
	if e.reg.called()[0] != "crm.opportunity.query" {
		t.Fatal("mismatched request reached registry")
	}
}

func TestUnauthenticated401(t *testing.T) {
	e := newEnv(t)
	cases := map[string]string{
		"/mcp/apps/crm": `Bearer resource_metadata="https://paas.example.com/.well-known/oauth-protected-resource/mcp/apps/crm", scope="app:crm:read"`,
		"/mcp/platform": `Bearer resource_metadata="https://paas.example.com/.well-known/oauth-protected-resource/mcp/platform", scope="platform:read"`,
	}
	for path, want := range cases {
		r := e.raw(t, path, "", v2026, "tools/list", nil, nil)
		if r.status != 401 || r.header.Get("WWW-Authenticate") != want {
			t.Errorf("%s: %d %q", path, r.status, r.header.Get("WWW-Authenticate"))
		}
	}
	r := e.raw(t, "/mcp/apps/crm", "bogus", v2026, "tools/list", nil, nil)
	if r.status != 401 || !strings.Contains(r.header.Get("WWW-Authenticate"), `error="invalid_token"`) ||
		!strings.Contains(r.header.Get("WWW-Authenticate"), `resource_metadata="https://paas.example.com/.well-known/oauth-protected-resource/mcp/apps/crm"`) {
		t.Errorf("invalid token: %d %q", r.status, r.header.Get("WWW-Authenticate"))
	}
}

func TestInsufficientScope403(t *testing.T) {
	e := newEnv(t)
	want := `Bearer error="insufficient_scope", scope="app:crm:write", resource_metadata="https://paas.example.com/.well-known/oauth-protected-resource/mcp/apps/crm"`
	// 2026-07-28：按 Mcp-Method / Mcp-Name 头
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tools/call", map[string]any{"name": "opportunity_win", "arguments": map[string]any{}}, nil)
	if r.status != 403 || r.header.Get("WWW-Authenticate") != want {
		t.Fatalf("2026: %d %q %s", r.status, r.header.Get("WWW-Authenticate"), r.body)
	}
	// 2025-11-25：没有这些头，从请求体取方法与工具名
	r = e.raw(t, "/mcp/apps/crm", "t-read", v2025, "tools/call", map[string]any{"name": "opportunity_win", "arguments": map[string]any{}}, nil)
	if r.status != 403 || r.header.Get("WWW-Authenticate") != want {
		t.Fatalf("2025: %d %q %s", r.status, r.header.Get("WWW-Authenticate"), r.body)
	}
	// 写工具照常列出（不按 scope 裁剪）；读工具可以调用
	cs := e.connect(t, "/mcp/apps/crm", "t-read", v2026, nil)
	lt, _ := cs.ListTools(t.Context(), nil)
	if !slices.Contains(toolNames(lt.Tools), "opportunity_win") {
		t.Fatal("write tool must be listed for read-only token")
	}
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_query"}); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_win"}); err == nil {
		t.Fatal("expected 403 error")
	}
	if slices.Contains(e.reg.called(), "crm.opportunity.win") {
		t.Fatal("registry reached despite insufficient scope")
	}
}

func TestOriginE2E(t *testing.T) {
	e := newEnv(t)
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tools/list", nil, map[string]string{"Origin": "https://evil.example.com"})
	if r.status != 403 {
		t.Fatalf("status %d", r.status)
	}
	r = e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tools/list", nil, map[string]string{"Origin": "https://tools.example.org"})
	if r.status != 200 {
		t.Fatalf("status %d", r.status)
	}
}

func TestEndpointRouting(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/mcp/apps/off", "/mcp/apps/nope", "/mcp", "/mcp/apps/crm/x"} {
		r := e.raw(t, path, "t-read", v2026, "tools/list", nil, nil)
		if r.status != 404 {
			t.Errorf("%s: status %d", path, r.status)
		}
	}
}

func TestCacheable(t *testing.T) {
	e := newEnv(t)
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tools/list", nil, nil)
	res := r.rpc["result"].(map[string]any)
	if res["cacheScope"] != "private" || res["ttlMs"] != float64(60000) {
		t.Fatalf("tools/list cache = %v %v", res["cacheScope"], res["ttlMs"])
	}
	r = e.raw(t, "/mcp/apps/crm", "t-read", v2026, "server/discover", nil, nil)
	res, _ = r.rpc["result"].(map[string]any)
	if res == nil || res["cacheScope"] != "public" || res["ttlMs"] != float64(60000) {
		t.Fatalf("discover = %s", r.body)
	}
	caps, _ := json.Marshal(res["capabilities"])
	if !strings.Contains(string(caps), `"io.modelcontextprotocol/oauth-client-credentials"`) {
		t.Fatalf("discover capabilities = %s", caps)
	}
}

func TestProgressiveDisclosure(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-write", v2026, nil)

	// catalog_search 能找到 extended 能力，不返回 hidden
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_search", Arguments: map[string]any{"query": "删除商机"}})
	if err != nil || res.IsError {
		t.Fatalf("search: %v %s", err, textOf(res))
	}
	sc, _ := json.Marshal(res.StructuredContent)
	var sr struct {
		Tools []struct{ Name, Title, Summary, Kind, Risk string }
	}
	_ = json.Unmarshal(sc, &sr)
	if len(sr.Tools) == 0 || sr.Tools[0].Name != "opportunity_delete" || sr.Tools[0].Risk != "medium" || sr.Tools[0].Kind != "mutation" {
		t.Fatalf("search result = %s", sc)
	}
	res, _ = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_search", Arguments: map[string]any{"query": "密钥"}})
	if strings.Contains(textOf(res), "secret_list") {
		t.Fatal("hidden capability returned by catalog_search")
	}
	// limit 上限 20
	res, _ = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_search", Arguments: map[string]any{"query": "商机", "limit": 50}})
	if !res.IsError {
		t.Fatal("limit > 20 must be rejected")
	}

	// catalog_describe 返回完整定义
	res, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_describe", Arguments: map[string]any{"names": []string{"opportunity_delete", "secret_list"}}})
	if err != nil || res.IsError {
		t.Fatalf("describe: %v %s", err, textOf(res))
	}
	sc, _ = json.Marshal(res.StructuredContent)
	for _, want := range []string{`"name":"opportunity_delete"`, `"inputSchema"`, `"outputSchema"`, `"destructiveHint":true`,
		`"openWorldHint":false`, `"risk":"medium"`, `"confirm":"none"`, `"details":{"fields"`} {
		if !strings.Contains(string(sc), want) {
			t.Errorf("describe missing %s: %s", want, sc)
		}
	}
	var dr struct {
		Tools    []struct{ Name string }
		NotFound []string
	}
	_ = json.Unmarshal(sc, &dr)
	if len(dr.Tools) != 1 || !slices.Equal(dr.NotFound, []string{"secret_list"}) {
		t.Errorf("describe must not return hidden capability: %s", sc)
	}

	// extended 能力不能直接调用，只能经 catalog_invoke
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_delete"}); err == nil {
		t.Fatal("extended tool must not be directly callable in progressive mode")
	}
	res, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "opportunity_delete", "arguments": map[string]any{"id": "7"}}})
	if err != nil || res.IsError {
		t.Fatalf("invoke: %v %s", err, textOf(res))
	}
	if c := e.reg.called(); c[len(c)-1] != "crm.opportunity.delete" || e.reg.args[len(e.reg.args)-1] != `{"id":"7"}` {
		t.Fatalf("calls = %v %v", c, e.reg.args)
	}
	// hidden 或不存在的能力：JSON-RPC -32602
	for _, name := range []string{"secret_list", "nope"} {
		_, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke", Arguments: map[string]any{"name": name, "arguments": map[string]any{}}})
		var je *jsonrpc.Error
		if !errors.As(err, &je) || je.Code != jsonrpc.CodeInvalidParams {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestCatalogInvokeInsufficientScope(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-read", v2026, nil)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "opportunity_delete", "arguments": map[string]any{}}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(textOf(res), `"code":"insufficient_scope"`) || !strings.Contains(textOf(res), "app:crm:write") {
		t.Fatalf("result = %s", textOf(res))
	}
	if res.StructuredContent != nil {
		t.Fatal("error result with structuredContent")
	}
	// 读能力可以经 catalog_invoke 调用
	res, _ = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "opportunity_history", "arguments": map[string]any{}}})
	if res.IsError {
		t.Fatalf("history: %s", textOf(res))
	}
}

func TestExposureFull(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/full", "t-write", v2026, nil)
	lt, _ := cs.ListTools(t.Context(), nil)
	got := toolNames(lt.Tools)
	if !slices.Contains(got, "opportunity_delete") || slices.Contains(got, "catalog_search") || slices.Contains(got, "secret_list") {
		t.Fatalf("tools = %v", got)
	}
}

func TestStageReadonly(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/ro", "t-write", v2026, nil)
	lt, _ := cs.ListTools(t.Context(), nil)
	got := toolNames(lt.Tools)
	if !slices.Contains(got, "opportunity_query") || slices.Contains(got, "opportunity_win") {
		t.Fatalf("tools = %v", got)
	}
	res, _ := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_search", Arguments: map[string]any{"query": "删除"}})
	if strings.Contains(textOf(res), "opportunity_delete") {
		t.Fatal("mutation found in readonly stage")
	}
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke",
		Arguments: map[string]any{"name": "opportunity_delete", "arguments": map[string]any{}}}); err == nil {
		t.Fatal("mutation invokable in readonly stage")
	}
}

func TestResultTextTruncation(t *testing.T) {
	big := strings.Repeat("长", 10000)
	r := mapResult(&contract.Result{Value: map[string]any{"s": big}}, "", 0, "com.example.paas/snapshot")
	text := textOf(r)
	if len(text) > textLimit+200 || !strings.Contains(text, "完整结果见 structuredContent") {
		t.Fatalf("len=%d", len(text))
	}
	if r.StructuredContent == nil {
		t.Fatal("structuredContent missing")
	}
	// 有 Text、无 Value：只带文本（例如审批型确认的 pending_approval）
	r = mapResult(&contract.Result{Text: `{"status":"pending_approval"}`}, "crm", 3, "k")
	if r.StructuredContent != nil || textOf(r) != `{"status":"pending_approval"}` {
		t.Fatalf("text-only: %+v", r)
	}
	// 幂等重放提示
	r = mapResult(&contract.Result{Value: map[string]any{"id": "1"}, Replayed: true}, "crm", 3, "k")
	if !strings.Contains(textOf(r), "这是重复请求，记录内容请用 get 读取") {
		t.Fatalf("replay text = %s", textOf(r))
	}
}

// ---------- 确认（第 10.6.3 节） ----------

var urlCaps = &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{URL: &mcp.URLElicitationCapabilities{}}}

func TestConfirmation_URLElicitation(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-write", v2026, &mcp.ClientOptions{
		Capabilities: urlCaps, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_confirm", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.NeedsInput() || res.RequestState == "" || len(res.Content) != 0 || res.StructuredContent != nil {
		t.Fatalf("result = %+v", res)
	}
	var ep *mcp.ElicitParams
	for _, ir := range res.InputRequests {
		ep, _ = ir.(*mcp.ElicitParams)
	}
	if ep == nil || ep.Mode != "url" || ep.URL != publicURL+"/confirm/"+confID.String() || ep.ElicitationID == "" {
		t.Fatalf("elicitation = %+v", ep)
	}
}

func TestConfirmation_Fallback(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		version string
		opts    *mcp.ClientOptions
	}{
		{v2025, nil},
		{v2026, nil}, // 未声明 elicitation.url
		{v2026, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}}}}},
	} {
		cs := e.connect(t, "/mcp/apps/crm", "t-write", c.version, c.opts)
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_confirm", Arguments: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		txt := textOf(res)
		if !res.IsError || res.NeedsInput() || res.StructuredContent != nil {
			t.Fatalf("%s: %+v", c.version, res)
		}
		for _, want := range []string{`"code":"confirmation_required"`, `"confirmUrl":"https://paas.example.com/confirm/`,
			`"confirmationId":"` + confID.String(), `"expiresAt":`, "请在浏览器中打开链接确认"} {
			if !strings.Contains(txt, want) {
				t.Errorf("%s: missing %s in %s", c.version, want, txt)
			}
		}
	}
}

func TestConfirmation_RetryExecuted(t *testing.T) {
	e := newEnv(t)
	e.confs.set(&Confirmation{ID: confID, UserID: testUser, ClientID: testClient, CapabilityID: "crm.opportunity.confirm",
		Status: ConfirmationExecuted, ExpiresAt: time.Now().Add(time.Minute),
		Result: &contract.Result{Value: map[string]any{"done": true}, Meta: map[string]any{MetaSnapshotNo: int64(43)}}})
	var elicited atomic.Int32
	cs := e.connect(t, "/mcp/apps/crm", "t-write", v2026, &mcp.ClientOptions{
		Capabilities: urlCaps,
		ElicitationHandler: func(_ context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			elicited.Add(1)
			return &mcp.ElicitResult{Action: "accept"}, nil
		},
	})
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_confirm", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || elicited.Load() != 1 {
		t.Fatalf("res = %s, elicited %d", textOf(res), elicited.Load())
	}
	sc, _ := json.Marshal(res.StructuredContent)
	if string(sc) != `{"done":true}` {
		t.Fatalf("structured = %s", sc)
	}
	if n := len(e.reg.called()); n != 1 {
		t.Fatalf("registry invoked %d times", n)
	}
}

func TestConfirmation_RetryPendingAndTerminal(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-write", v2026, &mcp.ClientOptions{
		Capabilities: urlCaps, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	first, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_confirm", Arguments: map[string]any{}})
	if err != nil || first.RequestState == "" {
		t.Fatalf("first: %v %+v", err, first)
	}
	e.confs.set(&Confirmation{ID: confID, UserID: testUser, ClientID: testClient, CapabilityID: "crm.opportunity.confirm",
		Status: ConfirmationPending, ExpiresAt: time.Now().Add(time.Minute)})

	// 仍为 pending：等待后返回 confirmation_pending，不再次返回 URL elicitation；带 progressToken 时发进度通知
	var progress atomic.Int32
	cs2 := e.connect(t, "/mcp/apps/crm", "t-write", v2026, &mcp.ClientOptions{
		Capabilities: urlCaps, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
		ProgressNotificationHandler: func(context.Context, *mcp.ProgressNotificationClientRequest) { progress.Add(1) },
	})
	p := &mcp.CallToolParams{Name: "opportunity_confirm", Arguments: map[string]any{}, RequestState: first.RequestState}
	p.SetProgressToken("tok")
	start := time.Now()
	res, err := cs2.CallTool(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || res.NeedsInput() || !strings.Contains(textOf(res), `"code":"confirmation_pending"`) ||
		!strings.Contains(textOf(res), confID.String()) {
		t.Fatalf("pending: %+v %s", res, textOf(res))
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Fatal("did not wait for decision")
	}
	if progress.Load() < 2 {
		t.Fatalf("progress notifications = %d", progress.Load())
	}

	// 等待期间被执行
	e.confs.set(&Confirmation{ID: confID, UserID: testUser, ClientID: testClient, CapabilityID: "crm.opportunity.confirm",
		Status: ConfirmationPending, ExpiresAt: time.Now().Add(time.Minute)})
	timer := time.AfterFunc(60*time.Millisecond, func() {
		e.confs.set(&Confirmation{ID: confID, UserID: testUser, ClientID: testClient, CapabilityID: "crm.opportunity.confirm",
			Status: ConfirmationExecuted, Result: &contract.Result{Value: map[string]any{"late": true}}})
	})
	defer timer.Stop()
	res, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_confirm", Arguments: map[string]any{}, RequestState: first.RequestState})
	if err != nil || res.IsError || !strings.Contains(textOf(res), `"late":true`) {
		t.Fatalf("late execute: %v %s", err, textOf(res))
	}

	for status, code := range map[ConfirmationStatus]string{
		ConfirmationRejected: "forbidden", ConfirmationExpired: "conflict", ConfirmationFailed: "rule_violated",
	} {
		c := &Confirmation{ID: confID, UserID: testUser, ClientID: testClient, CapabilityID: "crm.opportunity.confirm", Status: status}
		if status == ConfirmationFailed {
			c.Error = contract.Errorf(contract.CodeRuleViolated, "规则不满足")
		}
		e.confs.set(c)
		res, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_confirm", Arguments: map[string]any{}, RequestState: first.RequestState})
		if err != nil || !res.IsError || !strings.Contains(textOf(res), `"code":"`+code+`"`) {
			t.Fatalf("%s: %v %s", status, err, textOf(res))
		}
	}
	if n := len(e.reg.called()); n != 1 {
		t.Fatalf("registry invoked %d times, want 1", n)
	}
}

func TestConfirmation_RetryMismatchTreatedAsNew(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-write", v2026, &mcp.ClientOptions{
		Capabilities: urlCaps, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	first, _ := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_confirm", Arguments: map[string]any{}})
	base := Confirmation{ID: confID, UserID: testUser, ClientID: testClient, CapabilityID: "crm.opportunity.confirm",
		Status: ConfirmationExecuted, Result: &contract.Result{Value: map[string]any{"done": true}}}

	other := e.connect(t, "/mcp/apps/crm", "t-other", v2026, &mcp.ClientOptions{
		Capabilities: urlCaps, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	cases := []struct {
		name string
		cs   *mcp.ClientSession
		mut  func(c *Confirmation)
		tool string
		args map[string]any
	}{
		{"other user", other, func(*Confirmation) {}, "opportunity_confirm", map[string]any{}},
		{"other client", cs, func(c *Confirmation) { c.ClientID = "x" }, "opportunity_confirm", map[string]any{}},
		{"other capability", cs, func(c *Confirmation) { c.CapabilityID = "crm.opportunity.win" }, "opportunity_confirm", map[string]any{}},
		{"bad state", cs, func(*Confirmation) {}, "", nil},
	}
	for i, c := range cases {
		cf := base
		c.mut(&cf)
		e.confs.set(&cf)
		state := first.RequestState
		if c.tool == "" {
			state = "garbage." + first.RequestState
			c.tool, c.args = "opportunity_confirm", map[string]any{}
		}
		res, err := c.cs.CallTool(t.Context(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args, RequestState: state})
		if err != nil {
			t.Fatal(err)
		}
		if !res.NeedsInput() { // 按新请求处理：再次走确认闸门
			t.Fatalf("%s: %+v %s", c.name, res, textOf(res))
		}
		if n := len(e.reg.called()); n != i+2 {
			t.Fatalf("%s: registry invoked %d times", c.name, n)
		}
	}
}

func TestConfirmation_ViaCatalogInvoke(t *testing.T) {
	e := newEnv(t)
	e.confs.set(&Confirmation{ID: confID, UserID: testUser, ClientID: testClient, CapabilityID: "crm.opportunity.confirm",
		Status: ConfirmationExecuted, Result: &contract.Result{Value: map[string]any{"done": true}}})
	cs := e.connect(t, "/mcp/apps/crm", "t-write", v2026, &mcp.ClientOptions{
		Capabilities: urlCaps, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	args := map[string]any{"name": "opportunity_confirm", "arguments": map[string]any{}}
	first, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke", Arguments: args})
	if err != nil || !first.NeedsInput() {
		t.Fatalf("first: %v %+v", err, first)
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_invoke", Arguments: args, RequestState: first.RequestState})
	if err != nil || res.IsError || !strings.Contains(textOf(res), `"done":true`) {
		t.Fatalf("retry: %v %s", err, textOf(res))
	}
}

func TestConfirmation_NoSignerFallsBack(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Signer = nil })
	cs := e.connect(t, "/mcp/apps/crm", "t-write", v2026, &mcp.ClientOptions{
		Capabilities: urlCaps, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_confirm", Arguments: map[string]any{}})
	if err != nil || !res.IsError || res.NeedsInput() {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestNewValidatesOptions(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("expected error")
	}
	if _, err := New(Options{PublicURL: "relative", Tokens: &fakeTokens{}, Registry: &fakeRegistry{}}); err == nil {
		t.Fatal("expected error for bad public url")
	}
}

type brokenTokens struct{}

func (brokenTokens) VerifyBearer(context.Context, string, string) (*contract.Principal, error) {
	return nil, errors.New("db down")
}

func TestVerifierInfrastructureErrorIsNot401(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Tokens = brokenTokens{} })
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tools/list", nil, nil)
	if r.status != 500 || r.header.Get("WWW-Authenticate") != "" || strings.Contains(r.body, "db down") {
		t.Fatalf("%d %q %s", r.status, r.header.Get("WWW-Authenticate"), r.body)
	}
}

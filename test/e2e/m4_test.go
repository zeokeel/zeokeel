package e2e

// M4/M5 与 P2 功能接入 cmd/zeokeel 后的端到端冒烟（第 18 章）：每个功能至少一条走通真实二进制的路径。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// m4DSL：BI 开启；member 含加密字段（第 5.5.10 节）与长文本；一个 Prompt（第 5.13 节）。
const m4DSL = `apiVersion: paas.example.com/v1alpha1
kind: Application
metadata: {name: ops, title: 运营}
spec:
  timezone: Asia/Shanghai
  mcp: {stage: write}
  bi: {enabled: true}
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: member, title: 会员}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 姓名}
      phone: {type: string, title: 手机, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}
      note: {type: string, title: 备注, x-zeokeel-type: longtext}
---
apiVersion: paas.example.com/v1alpha1
kind: Prompt
metadata: {name: weekly, title: 会员周报}
spec:
  arguments:
    - {name: week, description: 起始日期, required: true}
  messages:
    - {role: user, text: "汇总从 {{week}} 开始新增的会员"}
`

// callOK 调用能力，遇到限流（429）时按 retryAfterMs 等待后重试；要求最终 200。
func (e *env) callOK(sid, capability string, args any) map[string]any {
	e.t.Helper()
	for i := 0; ; i++ {
		code, out := e.call(sid, capability, args)
		if code == http.StatusTooManyRequests && i < 50 {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		require.Equal(e.t, 200, code, "%s: %v", capability, out)
		return out
	}
}

// confirm 同 confirmAndCall，但容忍限流（本测试连续执行多个写操作）。
func (e *env) confirm(sid, capability string, args any) map[string]any {
	e.t.Helper()
	var code int
	var out map[string]any
	for i := 0; i < 50; i++ {
		if code, out = e.call(sid, capability, args); code != http.StatusTooManyRequests {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if code == 200 {
		return out
	}
	require.Equal(e.t, "confirmation_required", out["code"], "%s: %v", capability, out)
	id, _ := out["confirmationId"].(string)
	res := e.callOK(sid, "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"})
	require.Equal(e.t, "executed", res["status"], "%v", res)
	r, _ := res["result"].(map[string]any)
	return r
}

// publishDSL 保存草稿并发布（人工确认），等待迁移完成。
func (e *env) publishDSL(sid, app, src string) {
	e.t.Helper()
	saved := e.callOK(sid, app+".dsl.draft.save", map[string]any{"source": src})
	require.Equal(e.t, true, saved["valid"], "%v", saved["diagnostics"])
	e.confirm(sid, app+".dsl.publish", map[string]any{})
	migs := items(e.t, e.callOK(sid, app+".migration.list", map[string]any{"limit": 1}))
	require.Len(e.t, migs, 1)
	id := migs[0]["id"].(string)
	e.eventually(90*time.Second, "迁移完成", func() bool {
		_, m := e.call(sid, app+".migration.get", map[string]any{"id": id})
		if m["status"] == "failed" || m["status"] == "aborted" {
			e.t.Fatalf("迁移失败：%v", m)
		}
		return m["status"] == "completed"
	})
}

// createApp 新建应用并发布 DSL（沿用创建时生成的 Application 稳定 ID）。
func (e *env) createApp(sid, key, title, src string) {
	e.t.Helper()
	e.confirm(sid, "platform.app.create", map[string]any{"key": key, "name": title})
	e.eventually(60*time.Second, "应用 "+key+" 变为 active", func() bool {
		_, out := e.call(sid, "platform.app.get", map[string]any{"key": key})
		return out["status"] == "active"
	})
	e.eventually(30*time.Second, "应用能力已注册", func() bool {
		code, _ := e.call(sid, key+".dsl.get", map[string]any{})
		return code != 404
	})
	cur := e.callOK(sid, key+".dsl.get", map[string]any{})
	appID := ""
	for _, r := range cur["content"].(map[string]any)["resources"].([]any) {
		r := r.(map[string]any)
		if r["kind"] == "Application" {
			appID = r["metadata"].(map[string]any)["id"].(string)
		}
	}
	require.NotEmpty(e.t, appID)
	old := fmt.Sprintf("metadata: {name: %s, title: %s}", key, title)
	require.Contains(e.t, src, old)
	e.publishDSL(sid, key, strings.Replace(src, old, fmt.Sprintf("metadata: {name: %s, id: %s, title: %s}", key, appID, title), 1))
}

// fakeExternalMCP 是 httptest 伪造的外部 MCP 服务器（一个只读工具 echo）。
func fakeExternalMCP(t *testing.T) string {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	ro := true
	mcp.AddTool(srv, &mcp.Tool{Name: "echo", Description: "原样返回文本", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: ro}},
		func(_ context.Context, _ *mcp.CallToolRequest, in struct {
			Text string `json:"text"`
		}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "echo:" + in.Text}}}, nil, nil
		})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts.URL + "/mcp"
}

func TestM4Features(t *testing.T) {
	// 助手开启；httptest 伪造的外部 MCP 服务在回环地址上，出站请求默认允许（第 16.6 节、ADR-027）。
	t.Setenv("ZEOKEEL_ASSISTANT__ENABLED", "true")
	e := setup(t)
	ctx := context.Background()
	admin := e.login("admin", adminPass)
	// 本测试连续执行大量写操作：放宽调用频率（第 8.12 节，设置变更经 settings_changed 事件生效）。
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}

	// 新建应用：BI、加密字段、长文本字段一次发布成功（部署默认支持全部 DSL 功能）。
	e.createApp(admin, "ops", "运营", m4DSL)
	e.eventually(30*time.Second, "对象能力已注册", func() bool {
		code, _ := e.call(admin, "ops.member.query", map[string]any{})
		return code == 200
	})

	t.Run("加密字段写入与等值查询", func(t *testing.T) {
		e.callOK(admin, "ops.member.create", map[string]any{"name": "张三", "phone": "13800000001", "note": "第一行\n第二行"})
		e.callOK(admin, "ops.member.create", map[string]any{"name": "李四", "phone": "13900000002"})
		got := items(t, e.callOK(admin, "ops.member.query", map[string]any{"filter": map[string]any{"field": "phone", "op": "eq", "value": "13800000001"}}))
		require.Len(t, got, 1)
		assert.Equal(t, "张三", got[0]["name"])
		assert.Equal(t, "13800000001", got[0]["phone"], "读取时解密")
		assert.Equal(t, "第一行\n第二行", got[0]["note"])
		// 库中只有密文。
		conn, err := pgx.Connect(ctx, e.super)
		require.NoError(t, err)
		defer conn.Close(ctx)
		var n int
		require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM app_ops.member m WHERE m::text LIKE '%13800000001%'`).Scan(&n))
		assert.Zero(t, n, "明文不应出现在表中")
	})

	t.Run("保存的视图", func(t *testing.T) {
		spec := map[string]any{"sort": []any{map[string]any{"field": "updated_at", "desc": true}}, "pageSize": 20}
		out := e.callOK(admin, "ops.view.save", map[string]any{"object": "member", "name": "最近更新", "spec": spec, "isDefault": true})
		require.NotEmpty(t, out["id"])
		// 同名视图：validation_failed。
		code, dup := e.call(admin, "ops.view.save", map[string]any{"object": "member", "name": "最近更新", "spec": spec})
		assert.Equal(t, 422, code, "%v", dup)
		conn, err := pgx.Connect(ctx, e.super)
		require.NoError(t, err)
		defer conn.Close(ctx)
		var n int
		require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM app_ops_sys.saved_view WHERE is_default`).Scan(&n))
		assert.Equal(t, 1, n)
	})

	t.Run("BI 凭据重置后 BI 登录读视图", func(t *testing.T) {
		res := e.confirm(admin, "ops.bi.credentials.reset", map[string]any{})
		pw, _ := res["password"].(string)
		require.NotEmpty(t, pw, "确认后的响应中返回一次性密码")
		u, _ := url.Parse(e.super)
		u.User = url.UserPassword("zeokeel_bi_ops", pw)
		conn, err := pgx.Connect(ctx, u.String())
		require.NoError(t, err)
		defer conn.Close(ctx)
		var n int
		require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM app_ops_bi.member`).Scan(&n))
		assert.Equal(t, 2, n)
		_, err = conn.Exec(ctx, `SELECT count(*) FROM app_ops.member`)
		assert.Error(t, err, "BI 登录读不到业务表")

		// 只读 SQL 工具（BI 开启时生成）。
		out := e.callOK(admin, "ops.sql.query", map[string]any{"sql": "SELECT count(*) AS n FROM app_ops_bi.member"})
		assert.Equal(t, []any{[]any{float64(2)}}, out["rows"], "%v", out)
	})

	t.Run("外部表 adopt 后查询", func(t *testing.T) {
		e.sql(`CREATE SCHEMA legacy_erp;
CREATE TABLE legacy_erp.customer_master (cust_no bigint PRIMARY KEY, name varchar(100) NOT NULL, city text, active boolean, since date);
INSERT INTO legacy_erp.customer_master VALUES (1, '甲公司', '上海', true, '2020-01-01'), (2, '乙公司', '北京', false, NULL);
GRANT USAGE ON SCHEMA legacy_erp TO zeokeel_app_ops_rw;
GRANT SELECT ON legacy_erp.customer_master TO zeokeel_app_ops_rw;`)
		out := e.callOK(admin, "ops.dsl.adopt", map[string]any{"connection": "local", "schema": "legacy_erp",
			"names": map[string]any{"customer_master": "legacy_customer"}})
		objs, _ := out["objects"].([]any)
		require.Len(t, objs, 1, "%v", out)
		yaml := objs[0].(map[string]any)["yaml"].(string)
		require.Contains(t, yaml, "legacy_erp.customer_master")
		cur := e.callOK(admin, "ops.dsl.get", map[string]any{})
		src := strings.TrimRight(cur["source"].(string), "\n") + "\n---\n" + yaml
		e.publishDSL(admin, "ops", src)
		var rows []map[string]any
		var last map[string]any
		deadline := time.Now().Add(30 * time.Second)
		for {
			code, out := e.call(admin, "ops.legacy_customer.query", map[string]any{}) // 默认按 id（主键）升序
			if code == 200 {
				rows = items(t, out)
				break
			}
			last = out
			require.True(t, time.Now().Before(deadline), "外部对象查询：%d %v", code, last)
			time.Sleep(200 * time.Millisecond)
		}
		require.Len(t, rows, 2)
		assert.Equal(t, "1", rows[0]["id"], "外部对象 id 为主键的文本形式")
		assert.Equal(t, "甲公司", rows[0]["name"])
		code, _ := e.call(admin, "ops.legacy_customer.create", map[string]any{"name": "丙"})
		assert.Equal(t, 404, code, "外部对象只读")
	})

	t.Run("助手状态与会话列表", func(t *testing.T) {
		st := e.callOK(admin, "ops.assistant.status", map[string]any{})
		assert.Equal(t, false, st["configured"], "%v", st)
		list := e.callOK(admin, "ops.assistant.conversation.list", map[string]any{})
		assert.Empty(t, items(t, list))
	})

	e.sql(`INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, status, created_at)
		VALUES ($1, 'registered', 'E2E Agent', $2, 'active', now())`, clientID, []string{redirectURI})

	t.Run("应用端点的 prompts 与资源", func(t *testing.T) {
		resource := e.base + "/mcp/apps/ops"
		s := e.mcpSession(ctx, resource, e.oauthToken(admin, resource, "app:ops:read"))
		pl, err := s.ListPrompts(ctx, nil)
		require.NoError(t, err)
		require.Len(t, pl.Prompts, 1)
		assert.Equal(t, "weekly", pl.Prompts[0].Name)
		pr, err := s.GetPrompt(ctx, &mcp.GetPromptParams{Name: "weekly", Arguments: map[string]string{"week": "2026-12-07"}})
		require.NoError(t, err)
		assert.Contains(t, pr.Messages[0].Content.(*mcp.TextContent).Text, "2026-12-07")
		rl, err := s.ListResources(ctx, nil)
		require.NoError(t, err)
		var uris []string
		for _, r := range rl.Resources {
			uris = append(uris, r.URI)
		}
		assert.Contains(t, uris, "app://ops/schema/member")
	})

	t.Run("聚合端点 tools/list", func(t *testing.T) {
		resource := e.base + "/mcp"
		s := e.mcpSession(ctx, resource, e.oauthToken(admin, resource, "platform:read"))
		tl, err := s.ListTools(ctx, nil)
		require.NoError(t, err)
		var tools []string
		for _, tool := range tl.Tools {
			tools = append(tools, tool.Name)
		}
		assert.Contains(t, tools, "catalog_search")
		r, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "catalog_search", Arguments: map[string]any{"query": "会员"}})
		require.NoError(t, err)
		found, _ := json.Marshal(structured(t, r))
		assert.Contains(t, string(found), `"name":"ops.member.`, "聚合目录以能力 ID 命名")
	})

	t.Run("联邦外部 MCP 服务", func(t *testing.T) {
		reg := e.confirm(admin, "platform.federation.register", map[string]any{"prefix": "fake", "kind": "mcp", "title": "伪造服务",
			"url": fakeExternalMCP(t)})
		id, _ := reg["id"].(string)
		if id == "" { // 确认后的结果只保留标识性字段时，从列表中取
			for _, s := range e.callOK(admin, "platform.federation.list", map[string]any{})["servers"].([]any) {
				if s.(map[string]any)["prefix"] == "fake" {
					id = s.(map[string]any)["id"].(string)
				}
			}
		}
		require.NotEmpty(t, id)
		sync := e.confirm(admin, "platform.federation.sync", map[string]any{"id": id})
		_ = sync
		e.confirm(admin, "platform.federation.tool.approve", map[string]any{"id": id, "tools": []any{"echo"}})
		// ext:<server> 的按人授权只收紧（ADR-198）：无授权时已批准的外部工具默认可用。
		got := e.callOK(admin, "platform.federation.get", map[string]any{"id": id})
		var capID string
		for _, tl := range got["tools"].([]any) {
			if tl.(map[string]any)["name"] == "echo" {
				capID, _ = tl.(map[string]any)["capabilityId"].(string)
			}
		}
		require.True(t, strings.HasPrefix(capID, "platform.ext.fake."), "%v", got)
		var out map[string]any
		e.eventually(10*time.Second, "外部能力出现在注册表", func() bool {
			var code int
			code, out = e.call(admin, capID, map[string]any{"text": "你好"})
			return code == 200
		})
		b, _ := json.Marshal(out)
		assert.Contains(t, string(b), "echo:你好")
	})

	// 读审计（敏感字段读取写字段级审计，异步批量写入应用审计链，第 10.8 节）。
	e.eventually(10*time.Second, "读审计已写入", func() bool {
		conn, err := pgx.Connect(ctx, e.super)
		require.NoError(t, err)
		defer conn.Close(ctx)
		var n int
		require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM app_ops_sys.audit WHERE field_reads IS NOT NULL AND cardinality(field_reads) > 0`).Scan(&n))
		return n > 0
	})
}

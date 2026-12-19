package e2e

// 第 17.3 节 e2e 14（测试环境隔离）：测试版中触发带 Webhook 与 call: http 的流程 → 外部假服务没有收到请求，
// testenv.effects 列出两条拦截记录；测试版 MCP 端点 /mcp/apps/<key>/test 用正式版令牌访问返回 401；
// 清空测试版后记录数为 0、正式版不变；同步受阻（不可执行的变更）→ 重置后恢复。
//
// 为证明 "零请求" 来自拦截而不是出站规则，先在正式版触发同一流程，确认外部假服务确实收到 call: http 的请求。

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// iso14DSL：record.created 触发 Webhook 与一个 call: http 流程（连接器指向外部假服务）。
func iso14DSL(appID, sinkURL string) string {
	host := strings.TrimPrefix(sinkURL, "http://")
	return fmt.Sprintf(`apiVersion: zeokeel.com/v1
kind: Application
metadata: {name: iso14, id: %s, title: 隔离}
spec:
  timezone: Asia/Shanghai
  mcp: {stage: write}
  webhooks:
    - name: erp_sync
      url: https://%s/hooks/zeokeel
      events: [com.zeokeel.record.created]
      secretRef: hook_key
---
apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: ticket, title: 工单}
spec:
  titleField: subject
  schema:
    type: object
    required: [subject]
    properties:
      subject: {type: string, title: 主题}
      note: {type: string, title: 备注}
---
apiVersion: zeokeel.com/v1
kind: Connector
metadata: {name: ext, title: 外部系统}
spec:
  baseUrl: %s
  auth: {type: none}
  allowedPaths: ["/api/*"]
---
apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: notify_ext, title: 通知外部系统}
spec:
  document: {dsl: '1.1.0', namespace: iso14, name: notify-ext, version: '1.0.0'}
  evaluate: {language: cel}
  schedule:
    on:
      one:
        with:
          type: com.zeokeel.record.created
          subject: iso14/ticket
  do:
    - ping:
        call: http
        with:
          method: post
          endpoint: %s/api/tickets
          body: {subject: "${ event.data.record.subject }"}
`, appID, host, sinkURL, sinkURL)
}

func appResourceID(t *testing.T, dslOut map[string]any) string {
	t.Helper()
	for _, r := range dslOut["content"].(map[string]any)["resources"].([]any) {
		r := r.(map[string]any)
		if r["kind"] == "Application" {
			return r["metadata"].(map[string]any)["id"].(string)
		}
	}
	t.Fatalf("没有 Application：%v", dslOut)
	return ""
}

func TestV2E2E14TestEnvIsolation(t *testing.T) {
	e := setupV2(t, v2Options{})
	e.needInput(t, e.admin, "WP5", "", "platform.app.create", "stage")
	const app = "iso14"
	e.createDraftApp(e.admin, app, "隔离", "", "")
	e.needCaps(t, e.admin, "WP1", app, app+".testenv.get", app+".testenv.effects", app+".testenv.clear", app+".testenv.reset")

	e.putAppSecret(app, "hook_key", []byte("whsec-e2e"))
	src := iso14DSL(appResourceID(t, e.callOK(e.admin, app+".dsl.get", map[string]any{})), e.sink.URL)
	saved := e.callOK(e.admin, app+".dsl.draft.save", map[string]any{"source": src})
	require.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])
	e.publishDraft(e.admin, app)
	e.waitTestEnv(e.admin, app, "同步发布内容", testEnvReady)
	// 迁移完成后正式版能力注册表异步刷新：等新对象的能力出现再调用（不用 waitCapability，调用本身有副作用）
	e.eventually(30*time.Second, "能力 "+app+".ticket.create 已注册", func() bool {
		_, ok := e.capabilities(e.admin, app, "")[app+".ticket.create"]
		return ok
	})

	t.Run("正式版确实发出请求", func(t *testing.T) {
		e.callOK(e.admin, app+".ticket.create", map[string]any{"subject": "正式版工单"})
		e.eventually(60*time.Second, "外部假服务收到 call: http", func() bool {
			for _, r := range e.sink.Requests() {
				if r.Path == "/api/tickets" {
					return true
				}
			}
			return false
		})
	})
	e.sink.Reset()

	t.Run("测试版拦截外部副作用", func(t *testing.T) {
		e.callTestOK(e.admin, app+".ticket.create", map[string]any{"subject": "测试版工单"}, "")
		var effects []map[string]any
		e.eventually(60*time.Second, "两条拦截记录", func() bool {
			effects = items(t, e.callOK(e.admin, app+".testenv.effects", map[string]any{}))
			return len(effects) >= 2
		})
		kinds := names(effects, "kind")
		assert.Len(t, effects, 2, "%v", effects)
		assert.Contains(t, kinds, "webhook")
		assert.Contains(t, kinds, "http")
		for _, ef := range effects {
			assert.NotContains(t, ef["target"], "?", "URL 去掉查询串")
		}
		time.Sleep(3 * time.Second) // 给可能的漏网请求留出时间
		assert.Zero(t, e.sink.Count(), "测试环境中外部服务零请求：%v", e.sink.Requests())
		st := e.callOK(e.admin, app+".testenv.get", map[string]any{})
		assert.Equal(t, 2.0, st["interceptedEffects"], "%v", st)
	})

	t.Run("测试版 MCP 端点与正式版令牌互不通用", func(t *testing.T) {
		e.sql(`INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, status, created_at)
			VALUES ($1, 'registered', 'E2E Agent', $2, 'active', now()) ON CONFLICT DO NOTHING`, clientID, []string{redirectURI})
		prodRes := e.base + "/mcp/apps/" + app
		testRes := prodRes + "/test"
		prodTok := e.oauthToken(e.admin, prodRes, "app:"+app+":read")
		assert.Equal(t, http.StatusUnauthorized, mcpStatus(t, testRes, prodTok), "正式版令牌访问测试版端点")
		assert.Equal(t, http.StatusOK, mcpStatus(t, prodRes, prodTok), "正式版令牌访问正式版端点")
		testTok := e.oauthToken(e.admin, testRes, "app:"+app+":read")
		assert.Equal(t, http.StatusUnauthorized, mcpStatus(t, prodRes, testTok), "测试版令牌访问正式版端点")
		assert.Equal(t, http.StatusOK, mcpStatus(t, testRes, testTok))
	})

	t.Run("清空测试版", func(t *testing.T) {
		before := len(items(t, e.callOK(e.admin, app+".ticket.query", map[string]any{})))
		e.runAppJob(e.admin, app+".testenv.clear", map[string]any{})
		assert.Empty(t, items(t, e.callTestOK(e.admin, app+".ticket.query", map[string]any{}, "")))
		assert.Empty(t, items(t, e.callOK(e.admin, app+".testenv.effects", map[string]any{})))
		assert.Len(t, items(t, e.callOK(e.admin, app+".ticket.query", map[string]any{})), before, "正式版不变")
	})

	t.Run("同步受阻后重置恢复", func(t *testing.T) {
		e.callTestOK(e.admin, app+".ticket.create", map[string]any{"subject": "有数据", "note": "abc"}, "")
		// 有损类型变更（text → integer，无 USING）：计划不可执行 → blocked（第 6.20.2 节）。
		cur := e.callOK(e.admin, app+".dsl.get", map[string]any{})["source"].(string)
		bad := strings.Replace(cur, "type: string, title: 备注}", "type: integer, title: 备注}", 1) // 源码中字段带 x-zeokeel-id
		require.NotEqual(t, cur, bad)
		e.callOK(e.admin, app+".dsl.draft.save", map[string]any{"source": bad})
		st := e.waitTestEnv(e.admin, app, "blocked", func(s map[string]any) bool { return s["status"] == "blocked" })
		assert.NotEmpty(t, st["blockedBy"], "%v", st)
		e.runAppJob(e.admin, app+".testenv.reset", map[string]any{})
		e.waitTestEnv(e.admin, app, "重置后就绪", testEnvReady)
	})
}

// mcpStatus 以 Bearer 令牌向 MCP 端点发送 initialize，返回 HTTP 状态码。
func mcpStatus(t *testing.T, endpoint, token string) int {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"e2e","version":"1"}}}`
	req, _ := http.NewRequest("POST", endpoint, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	return resp.StatusCode
}

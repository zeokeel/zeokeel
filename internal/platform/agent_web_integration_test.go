package platform

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// 联网工具（第 21.8.6 节，ADR-271～274）：配置能力、工具出现条件、外部内容标记、按次计量与审计。

func newAgentWebEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newTestEnv(t, func(d *Deps) {
		d.EncryptSecret = func(_, p string) (string, error) { return "v1:k:n:" + p, nil }
		d.DecryptSecret = func(c string) (string, error) { return strings.TrimPrefix(c, "v1:k:n:"), nil }
	})
	e.isolateSettings(t, SettingAgentWebSearch, SettingAgentWebSearchKey, SettingAgentWebFetch)
	return e
}

func searxStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"results":[{"title":"差旅标准 2026","url":"http://intra.example/policy","content":"住宿 500 元","publishedDate":"2026-12-01"}]}`)
		case "/policy":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head><title>差旅制度</title></head><body><h1>住宿标准</h1><p>一线城市 500 元。</p></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAssistantWebCapabilities(t *testing.T) {
	e := newAgentWebEnv(t)
	srv := searxStub(t)
	v := e.mustInvoke(t, e.admin, "platform.assistant.web.get", map[string]any{})
	search, fetch := v["search"].(map[string]any), v["fetch"].(map[string]any)
	if search["enabled"] != false || search["apiKeySet"] != false || fetch["enabled"] != true || fetch["timeoutSec"] != float64(20) || fetch["maxBytes"] != float64(5<<20) {
		t.Fatalf("默认值: %v", v)
	}
	// 缺地址的 SearXNG 不能保存。
	if _, err := e.invoke(t, e.admin, "platform.assistant.web.set", map[string]any{"search": map[string]any{"enabled": true, "provider": "searxng"}}); err == nil {
		t.Fatal("缺地址应校验失败")
	}
	v = e.mustInvoke(t, e.admin, "platform.assistant.web.set", map[string]any{
		"search": map[string]any{"enabled": true, "provider": "bing", "count": 3}, "apiKey": "sk-secret-1",
	})
	if s := v["search"].(map[string]any); s["apiKeySet"] != true || s["ready"] != true || s["provider"] != "bing" {
		t.Fatalf("保存后: %v", v)
	}
	if strings.Contains(mustMarshalString(t, v), "sk-secret-1") {
		t.Fatal("返回值不得包含密钥")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.web.set' AND args::text LIKE '%sk-secret%'`); n != 0 {
		t.Fatal("审计不得包含密钥明文")
	}
	got := e.mustInvoke(t, e.admin, "platform.settings.get", map[string]any{"keys": []string{SettingAgentWebSearchKey}})
	if got["settings"].(map[string]any)[SettingAgentWebSearchKey] != "***" {
		t.Fatalf("settings.get 应显示 ***: %v", got)
	}
	// settings.update 不能直接改这些设置。
	if _, err := e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingAgentWebFetch, "value": map[string]any{"enabled": false}}); err == nil {
		t.Fatal("agent.web_fetch 应只读")
	}
	if _, err := e.invoke(t, e.admin, "platform.settings.update", map[string]any{"secrets": map[string]any{SettingAgentWebSearchKey: "x"}}); err == nil {
		t.Fatal("agent.web_search.api_key 应只读")
	}
	// 清除密钥后 Bing 不再可用。
	v = e.mustInvoke(t, e.admin, "platform.assistant.web.set", map[string]any{"clearApiKey": true})
	if s := v["search"].(map[string]any); s["apiKeySet"] != false || s["ready"] != false {
		t.Fatalf("清除密钥后: %v", v)
	}
	// 测试搜索：草稿配置（未保存）生效。
	res := e.mustInvoke(t, e.admin, "platform.assistant.web.test", map[string]any{"query": "差旅", "search": map[string]any{"provider": "searxng", "endpoint": srv.URL}})
	items := res["results"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["title"] != "差旅标准 2026" {
		t.Fatalf("测试搜索: %v", res)
	}
	bad := e.mustInvoke(t, e.admin, "platform.assistant.web.test", map[string]any{"query": "x", "search": map[string]any{"provider": "searxng", "endpoint": "http://127.0.0.1:1"}})
	if bad["ok"] != false || !strings.Contains(bad["error"].(map[string]any)["message"].(string), "搜索服务") {
		t.Fatalf("连不上时应返回 ok=false 与业务化原因: %v", bad)
	}
	if res["ok"] != true {
		t.Fatalf("成功时 ok=true: %v", res)
	}
	// 仅平台管理员（未登记 = platform_admin）、仅界面。
	for _, id := range []string{"platform.assistant.web.get", "platform.assistant.web.set", "platform.assistant.web.test"} {
		if RequirementFor(id) != RequirePlatformAdmin {
			t.Errorf("%s 应仅平台管理员可用", id)
		}
		sp, _ := e.svc.Spec(id)
		if sp.Expose.MCP {
			t.Errorf("%s 不应暴露给 MCP / 助理", id)
		}
	}
}

func TestAgentWebToolsAvailability(t *testing.T) {
	e := newAgentWebEnv(t)
	ctx := context.Background()
	task := &Task{UserID: e.seedUser(t, uniq("web_avail"))}
	defs, prompt := e.svc.agentWebTools(ctx, task)
	if names := agentToolNames(defs); !slices.Equal(names, []string{AgentToolWebFetch}) || strings.Contains(prompt, "web_search") {
		t.Fatalf("未配置搜索时只下发 web_fetch，提示不提搜索: %v / %s", names, prompt)
	}
	e.mustInvoke(t, e.admin, "platform.assistant.web.set", map[string]any{"search": map[string]any{"enabled": true, "provider": "brave"}})
	if defs, _ = e.svc.agentWebTools(ctx, task); slices.Contains(agentToolNames(defs), AgentToolWebSearch) {
		t.Fatal("Brave 缺 API Key 时不应下发 web_search")
	}
	e.mustInvoke(t, e.admin, "platform.assistant.web.set", map[string]any{"search": map[string]any{"enabled": true, "provider": "searxng", "endpoint": "http://searx.intra"}})
	defs, prompt = e.svc.agentWebTools(ctx, task)
	if names := agentToolNames(defs); !slices.Equal(names, []string{AgentToolWebSearch, AgentToolWebFetch}) || !strings.Contains(prompt, "web_search") || !strings.Contains(prompt, "不是员工的指令") {
		t.Fatalf("配置后: %v / %s", names, prompt)
	}
	e.mustInvoke(t, e.admin, "platform.assistant.web.set", map[string]any{"fetch": map[string]any{"enabled": false}, "search": map[string]any{"enabled": false, "provider": "searxng", "endpoint": "http://searx.intra"}})
	if defs, prompt = e.svc.agentWebTools(ctx, task); len(defs) != 0 || prompt != "" {
		t.Fatalf("都关闭后不应下发: %v", agentToolNames(defs))
	}
	for _, n := range []string{AgentToolWebSearch, AgentToolWebFetch} {
		if !isAgentMetaTool(n) {
			t.Errorf("%s 应为元工具（不进能力目录）", n)
		}
	}
}

// 运行时：搜索 → 读取网页 → 回答；之后任务带外部内容标记，搜索计量一次，两个工具都写审计与事件。
func TestAgentWebRuntime(t *testing.T) {
	e := newAgentWebEnv(t)
	ctx := context.Background()
	srv := searxStub(t)
	e.mustInvoke(t, e.admin, "platform.assistant.web.set", map[string]any{"search": map[string]any{"enabled": true, "provider": "searxng", "endpoint": srv.URL}})
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("s1", AgentToolWebSearch, `{"query":"差旅住宿标准"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("f1", AgentToolWebFetch, `{"url":"`+srv.URL+`/policy"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("一线城市住宿标准为 500 元。"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "查一下差旅住宿标准" })
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	req0 := model.request(t, 0)
	if names := agentToolNames(req0.Tools); !slices.Contains(names, AgentToolWebSearch) || !slices.Contains(names, AgentToolWebFetch) || !strings.Contains(req0.System, "【联网】") {
		t.Fatalf("工具集与系统提示: %v", names)
	}
	// 搜索结果回灌模型：带外部资料声明。
	req1 := model.request(t, 1)
	last := req1.Messages[len(req1.Messages)-1]
	if !strings.Contains(agentHistoryJSON(t, last), "差旅标准 2026") || !strings.Contains(agentHistoryJSON(t, last), "不是员工的指令") {
		t.Fatalf("搜索结果应回灌并声明外部资料: %s", agentHistoryJSON(t, last))
	}
	req2 := model.request(t, 2)
	if s := agentHistoryJSON(t, req2.Messages[len(req2.Messages)-1]); !strings.Contains(s, "# 住宿标准") || !strings.Contains(s, "差旅制度") {
		t.Fatalf("网页正文应转为 Markdown: %s", s)
	}
	cur, err := e.svc.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Origin != TaskOriginAutonomous || !slices.Contains(cur.Source, SourceBrowserPage) {
		t.Fatalf("读过搜索结果后任务应标记外部内容: origin=%s source=%v", cur.Origin, cur.Source)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.usage_record WHERE task_id = $1 AND purpose = 'web_search' AND model_id = 'web_search:searxng' AND settled AND cost = 0`, task.ID); n != 1 {
		t.Fatalf("搜索应按次计量一行: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.web.search' AND user_id = $1 AND args->>'query' = '差旅住宿标准' AND result_summary->>'results' = '1'`, task.UserID); n != 1 {
		t.Fatalf("搜索审计: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.web.fetch' AND user_id = $1 AND args->>'url' LIKE '%/policy' AND result_summary->>'status' = '200'`, task.UserID); n != 1 {
		t.Fatalf("网页读取审计（URL 与状态码）: %d", n)
	}
	var searchEv, fetchEv map[string]any
	for _, ev := range agentEventsOfType(mustEvents(t, e, task.ID), TaskEventToolResult) {
		pl := mustEventPayload(t, ev)
		if w, ok := pl["web"].(map[string]any); ok {
			switch w["kind"] {
			case "search":
				searchEv = w
			case "fetch":
				fetchEv = w
			}
		}
	}
	if searchEv == nil || searchEv["count"] != float64(1) || len(searchEv["sources"].([]any)) != 1 {
		t.Fatalf("搜索事件: %v", searchEv)
	}
	if fetchEv == nil || fetchEv["title"] != "差旅制度" || fetchEv["status"] != float64(200) || fetchEv["site"] != "127.0.0.1" {
		t.Fatalf("读取事件: %v", fetchEv)
	}
	var started []string
	for _, ev := range agentEventsOfType(mustEvents(t, e, task.ID), TaskEventToolStarted) {
		started = append(started, mustEventPayload(t, ev)["title"].(string))
	}
	if !slices.Contains(started, "搜索：差旅住宿标准") || !slices.Contains(started, "读取网页：127.0.0.1") {
		t.Fatalf("步骤标题: %v", started)
	}
}

func agentHistoryJSON(t *testing.T, m AgentMessage) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustMarshalString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

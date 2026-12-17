package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
)

type fakeAgentSettingsSource struct {
	s     assistant.Settings
	err   error
	calls int
}

func (f *fakeAgentSettingsSource) AssistantSettings(context.Context) (assistant.Settings, error) {
	f.calls++
	return f.s, f.err
}

func testAgentDoer(t *testing.T) assistant.Doer {
	t.Helper()
	c, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatalf("outbound.New: %v", err)
	}
	return c
}

// 模型未配置：适配器返回业务错误（unavailable + 配置提示），由运行时映射为 failed/model_unavailable，不 panic。
func TestAgentModelAdapterUnconfigured(t *testing.T) {
	adapter := &agentModelAdapter{settings: &fakeAgentSettingsSource{s: assistant.Settings{}}, doer: testAgentDoer(t)}
	_, err := adapter.Stream(context.Background(), platform.AgentModelRequest{
		System: "sys", Messages: []platform.AgentMessage{{Role: platform.AgentRoleUser, Content: []platform.AgentContentBlock{{Type: platform.AgentBlockText, Text: "hi"}}}},
	}, nil)
	if err == nil {
		t.Fatal("未配置模型应返回错误")
	}
	ce := contract.AsError(err)
	if ce.Code != contract.CodeUnavailable {
		t.Fatalf("错误码 = %s，want unavailable（%v）", ce.Code, err)
	}
	if ce.Hint == "" || !strings.Contains(ce.Message, "未配置") {
		t.Fatalf("错误应可读并带配置提示: message=%q hint=%q", ce.Message, ce.Hint)
	}
}

// 已配置：经 assistant.NewProvider 调 OpenAI 兼容端点；请求/响应/工具调用/usage 映射正确。
func TestAgentModelAdapterConfigured(t *testing.T) {
	var body map[string]any
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("解码请求: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range []string{
			`data: {"choices":[{"delta":{"content":"让我查一下"}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"crm.customer.query","arguments":"{\"id\":\"c1\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":7}}`,
			`data: [DONE]`,
		} {
			_, _ = io.WriteString(w, e+"\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	}))
	defer srv.Close()

	src := &fakeAgentSettingsSource{s: assistant.Settings{
		Provider: assistant.ProviderOpenAICompatible, BaseURL: srv.URL + "/v1", APIKey: "k-test", Model: "m-test",
	}}
	adapter := &agentModelAdapter{settings: src, doer: testAgentDoer(t)}
	out, err := adapter.Stream(context.Background(), platform.AgentModelRequest{
		System:    "你是个人助理",
		Messages:  []platform.AgentMessage{{Role: platform.AgentRoleUser, Content: []platform.AgentContentBlock{{Type: platform.AgentBlockText, Text: "查一下客户 c1"}}}},
		Tools:     []platform.AgentToolDef{{Name: "crm.customer.query", Title: "查询客户", Description: "查询客户：按 ID 查", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		MaxTokens: 500,
	}, nil)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("请求路径 = %q", gotPath)
	}
	if gotAuth != "Bearer k-test" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if body["model"] != "m-test" || body["max_tokens"] != float64(500) {
		t.Fatalf("请求体 model/max_tokens = %v/%v", body["model"], body["max_tokens"])
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("请求 messages = %v", body["messages"])
	}
	sys, _ := msgs[0].(map[string]any)
	if sys["role"] != "system" || sys["content"] != "你是个人助理" {
		t.Fatalf("system 消息 = %v", sys)
	}
	usr, _ := msgs[1].(map[string]any)
	if usr["role"] != "user" || usr["content"] != "查一下客户 c1" {
		t.Fatalf("user 消息 = %v", usr)
	}
	tools, _ := body["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %v", body["tools"])
	}
	fn, _ := tools[0].(map[string]any)["function"].(map[string]any)
	// 提供方只接受 [A-Za-z0-9_-]：带点号的名称（旧数据/未映射）发送前规整为下划线（ADR-195）。
	if fn["name"] != "crm_customer_query" || !strings.Contains(fn["description"].(string), "查询客户") {
		t.Fatalf("tool def = %v", fn)
	}
	// 响应映射：text + tool_use（ID/Name/Input）、stopReason、usage。
	if out.StopReason != string(assistant.StopToolUse) {
		t.Fatalf("StopReason = %q", out.StopReason)
	}
	if out.Usage.InputTokens != 20 || out.Usage.OutputTokens != 7 {
		t.Fatalf("usage = %+v", out.Usage)
	}
	if len(out.Content) != 2 {
		t.Fatalf("content = %+v", out.Content)
	}
	if out.Content[0].Type != platform.AgentBlockText || out.Content[0].Text != "让我查一下" {
		t.Fatalf("text block = %+v", out.Content[0])
	}
	tu := out.Content[1]
	if tu.Type != platform.AgentBlockToolUse || tu.ID != "call_1" || tu.Name != "crm.customer.query" || string(tu.Input) != `{"id":"c1"}` {
		t.Fatalf("tool_use block = %+v (input=%s)", tu, tu.Input)
	}
}

// 消息映射：user/assistant 原样；external 以 user 包裹「非指令」标记（提供方仅支持 user/assistant）；tool_use/tool_result 保留。
func TestToAssistantMessageMapping(t *testing.T) {
	ext := toAssistantMessage(platform.AgentMessage{Role: platform.AgentRoleExternal, Content: []platform.AgentContentBlock{{Type: platform.AgentBlockText, Text: "Skill 说明"}}})
	if ext.Role != assistant.RoleUser || len(ext.Content) != 1 || !strings.Contains(ext.Content[0].Text, "外部资料") || !strings.Contains(ext.Content[0].Text, "Skill 说明") {
		t.Fatalf("external 映射 = %+v", ext)
	}
	hist := toAssistantMessage(platform.AgentMessage{Role: platform.AgentRoleUser, Content: []platform.AgentContentBlock{
		{Type: platform.AgentBlockToolResult, ToolUseID: "call_1", Content: `{"ok":true}`},
	}})
	if hist.Role != assistant.RoleUser || len(hist.Content) != 1 || hist.Content[0].Type != assistant.BlockToolResult || hist.Content[0].ToolUseID != "call_1" || hist.Content[0].Content != `{"ok":true}` {
		t.Fatalf("tool_result 映射 = %+v", hist)
	}
	asst := toAssistantMessage(platform.AgentMessage{Role: platform.AgentRoleAssistant, Content: []platform.AgentContentBlock{
		{Type: platform.AgentBlockText, Text: "先查"},
		{Type: platform.AgentBlockToolUse, ID: "call_2", Name: "crm.customer.query", Input: json.RawMessage(`{"id":"c1"}`)},
	}})
	if asst.Role != assistant.RoleAssistant || len(asst.Content) != 2 || asst.Content[1].Type != assistant.BlockToolUse || asst.Content[1].Name != "crm_customer_query" { // 旧检查点的点号名发送前规整（ADR-195）
		t.Fatalf("assistant 映射 = %+v", asst)
	}
}

// registry 能力 → 平台工具元数据映射（含 nil 跳过、Kind/Risk/Input 透传）。
func TestAgentToolInfosFromCaps(t *testing.T) {
	caps := []*registry.Capability{
		{ID: "crm.customer.query", Title: "查询客户", Description: "按条件查询", Kind: contract.KindQuery, Risk: contract.RiskLow, InputDoc: json.RawMessage(`{"type":"object"}`)},
		nil,
		{ID: "crm.customer.update", App: "crm", Verb: contract.VerbUpdate, Title: "更新客户", Description: "修改客户信息", Kind: contract.KindMutation, Risk: contract.RiskMedium, InputDoc: json.RawMessage(`{"type":"object","properties":{}}`)},
	}
	infos := agentToolInfosFromCaps(caps)
	if len(infos) != 2 {
		t.Fatalf("infos = %+v", infos)
	}
	if infos[0].ID != "crm.customer.query" || infos[0].Kind != contract.KindQuery || infos[0].Risk != contract.RiskLow || string(infos[0].Input) != `{"type":"object"}` {
		t.Fatalf("infos[0] = %+v", infos[0])
	}
	if infos[1].ID != "crm.customer.update" || infos[1].Kind != contract.KindMutation || infos[1].Risk != contract.RiskMedium {
		t.Fatalf("infos[1] = %+v", infos[1])
	}
	if infos[1].App != "crm" || infos[1].Verb != contract.VerbUpdate {
		t.Fatalf("应带上应用与动词（总是允许规则判定用，ADR-264）：%+v", infos[1])
	}
}

// setupAgentRuntime 防护/门控：nil、未启用、无 worker 角色、平台未就绪时安全跳过，不 panic、不启动 worker。
func TestSetupAgentRuntimeGuards(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	base := func() *serveEnv {
		return &serveEnv{cfg: &config.Config{Server: config.Server{Roles: []string{config.RoleWorker}}}, log: log}
	}
	// nil 安全
	setupAgentRuntime(nil, nil)
	setupAgentRuntime(&wiring{}, nil)
	setupAgentRuntime(nil, base())

	// assistant.enabled=false：不启动
	env := base()
	env.cfg.Assistant.Enabled = false
	spawned := 0
	env.spawn = func(string, func(context.Context) error) { spawned++ }
	setupAgentRuntime(&wiring{}, env)
	if spawned != 0 {
		t.Fatalf("assistant 未启用不应启动 worker: spawned=%d", spawned)
	}

	// 无 worker 角色：不启动
	env = base()
	env.cfg.Assistant.Enabled = true
	env.cfg.Server.Roles = []string{config.RoleAPI}
	spawned = 0
	env.spawn = func(string, func(context.Context) error) { spawned++ }
	setupAgentRuntime(&wiring{}, env)
	if spawned != 0 {
		t.Fatalf("无 worker 角色不应启动 worker: spawned=%d", spawned)
	}

	// 平台服务未就绪：跳过（不 panic、不启动）
	env = base()
	env.cfg.Assistant.Enabled = true
	spawned = 0
	env.spawn = func(string, func(context.Context) error) { spawned++ }
	setupAgentRuntime(&wiring{}, env) // w.platform == nil
	if spawned != 0 {
		t.Fatalf("平台服务未就绪不应启动 worker: spawned=%d", spawned)
	}
	// 方法形式等价且安全
	(&wiring{}).setupAgentRuntime(env)
	if spawned != 0 {
		t.Fatalf("方法形式不应启动 worker: spawned=%d", spawned)
	}
}

// 沙箱 bash 元工具输出合并：head/tail 去重、省略标记、单流 8KB/合计 ≤16KB（另加截断标记）、UTF-8 边界（20.3.11/20.3.12）。
func TestCombineShellOutput(t *testing.T) {
	if got := combineShellOutput("hello\n", ""); got != "hello\n" {
		t.Fatalf("仅 head: %q", got)
	}
	if got := combineShellOutput("same", "same"); got != "same" {
		t.Fatalf("head==tail 应去重: %q", got)
	}
	got := combineShellOutput("head", "tail")
	if !strings.Contains(got, "head") || !strings.Contains(got, "tail") || !strings.Contains(got, "中间输出已省略") {
		t.Fatalf("head+tail: %q", got)
	}
	// 单流上限 8KB（stdout+stderr 合计 ≤16KB）+ 截断标记；UTF-8 多字节不得被切坏。
	long := strings.Repeat("x", 20*1024)
	got = combineShellOutput(long, "")
	if len(got) > 8*1024+64 || !strings.Contains(got, "输出已截断") {
		t.Fatalf("单流超长输出应截断到 8KB 左右: len=%d", len(got))
	}
	cjk := strings.Repeat("中", 5000) // 15000 字节 > 8KB
	got = combineShellOutput(cjk, "")
	if !utf8.ValidString(got) || len(got) > 8*1024+64 || !strings.Contains(got, "输出已截断") {
		t.Fatalf("CJK 输出应按 UTF-8 边界截断: valid=%v len=%d", utf8.ValidString(got), len(got))
	}
}

type fakeAssistantSettings struct {
	s   assistant.Settings
	err error
}

func (f fakeAssistantSettings) AssistantSettings(context.Context) (assistant.Settings, error) {
	return f.s, f.err
}

// 审计 B1：agentBillingModel 必须先 Resolve 再取模型——Anthropic 默认模型（model 为空）是合法配置且会实际调用，
// 不得跳过计费；Resolve 失败（模型未配置/参数非法）时模型适配器同样不调用，返回空串跳过计费；读取设置错误失败关闭。
func TestAgentBillingModelResolve(t *testing.T) {
	base := assistant.Settings{Provider: assistant.ProviderAnthropic, BaseURL: "https://api.example.com", APIKey: "k"}
	b := &agentBillingModel{settings: fakeAssistantSettings{s: base}}
	model, err := b.BillingModel(context.Background())
	if err != nil || model != assistant.DefaultAnthropicModel {
		t.Fatalf("Anthropic 默认模型应返回 %q 参与计费: model=%q err=%v", assistant.DefaultAnthropicModel, model, err)
	}
	b2 := &agentBillingModel{settings: fakeAssistantSettings{s: assistant.Settings{Provider: assistant.ProviderOpenAICompatible, BaseURL: "https://api.example.com", APIKey: "k", Model: "m-1"}}}
	if m, err := b2.BillingModel(context.Background()); err != nil || m != "m-1" {
		t.Fatalf("openai 显式模型: model=%q err=%v", m, err)
	}
	b3 := &agentBillingModel{settings: fakeAssistantSettings{s: assistant.Settings{Provider: assistant.ProviderAnthropic, BaseURL: "https://api.example.com"}}} // 缺 api_key → Resolve 失败
	if m, err := b3.BillingModel(context.Background()); err == nil || m != "" {
		t.Fatalf("Resolve 失败应失败关闭（不调用模型/不计费）: model=%q err=%v", m, err)
	}
	b4 := &agentBillingModel{settings: fakeAssistantSettings{err: errors.New("settings db down")}}
	if _, err := b4.BillingModel(context.Background()); err == nil {
		t.Fatal("读取设置错误应失败关闭")
	}
}

// 审计 M1：计费预扣时冻结的模型 ID（req.Model）必须传给上游，避免预扣模型 A、实际调用模型 B 的价目错配。
func TestAgentModelAdapterFrozenModel(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = io.WriteString(w, `data: [DONE]`+"\n\n")
	}))
	defer srv.Close()
	src := &fakeAgentSettingsSource{s: assistant.Settings{
		Provider: assistant.ProviderOpenAICompatible, BaseURL: srv.URL + "/v1", APIKey: "k", Model: "settings-model",
	}}
	adapter := &agentModelAdapter{settings: src, doer: testAgentDoer(t)}
	if _, err := adapter.Stream(context.Background(), platform.AgentModelRequest{
		Model: "frozen-model", Messages: []platform.AgentMessage{{Role: platform.AgentRoleUser, Content: []platform.AgentContentBlock{{Type: platform.AgentBlockText, Text: "hi"}}}},
	}, nil); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if body["model"] != "frozen-model" {
		t.Fatalf("上游 model = %v，want frozen-model", body["model"])
	}
}

// 审计第十轮 H2：任务人工控制能力（answer/resume/cancel）不出现在 Agent 工具集（agentToolInfosFromCaps / CallableCapabilities）。
func TestAgentToolsExcludeHumanControlCapabilities(t *testing.T) {
	caps := []*registry.Capability{
		{ID: "platform.agent.task.list", Kind: contract.KindQuery},
		{ID: "platform.agent.task.resume", Kind: contract.KindMutation},
		{ID: "platform.agent.task.cancel", Kind: contract.KindMutation},
		{ID: "platform.agent.task.answer", Kind: contract.KindMutation},
		{ID: "crm.customer.get", Kind: contract.KindQuery},
	}
	infos := agentToolInfosFromCaps(caps)
	got := map[string]bool{}
	for _, in := range infos {
		got[in.ID] = true
	}
	for _, id := range []string{"platform.agent.task.resume", "platform.agent.task.cancel", "platform.agent.task.answer"} {
		if got[id] {
			t.Fatalf("Agent 工具集不应包含人工控制能力 %s: %v", id, infos)
		}
	}
	if !got["platform.agent.task.list"] || !got["crm.customer.get"] {
		t.Fatalf("普通能力应保留: %v", infos)
	}
}

// 审计第十轮 M1：BillingBinding 一次 Resolve 返回冻结的设置快照；适配器按 req.Binding 调用，不再二次读取设置
// （即使设置源随后报错/变化，provider/baseURL/凭据/模型仍与预扣一致）。
func TestAgentModelAdapterUsesBillingBinding(t *testing.T) {
	var body map[string]any
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = io.WriteString(w, `data: [DONE]`+"\n\n")
	}))
	defer srv.Close()
	bound := assistant.Settings{Provider: assistant.ProviderOpenAICompatible, BaseURL: srv.URL + "/v1", APIKey: "k-bound", Model: "bound-model"}
	// 设置源故意报错：若适配器第二次读取设置会失败；按 Binding 调用则成功。
	src := &fakeAgentSettingsSource{err: errors.New("settings changed/read failed")}
	adapter := &agentModelAdapter{settings: src, doer: testAgentDoer(t)}
	if _, err := adapter.Stream(context.Background(), platform.AgentModelRequest{
		Model: bound.Model, Binding: bound,
		Messages: []platform.AgentMessage{{Role: platform.AgentRoleUser, Content: []platform.AgentContentBlock{{Type: platform.AgentBlockText, Text: "hi"}}}},
	}, nil); err != nil {
		t.Fatalf("按冻结 Binding 调用应成功（不二次读取设置）: %v", err)
	}
	if gotPath != "/v1/chat/completions" || body["model"] != "bound-model" {
		t.Fatalf("应使用冻结 Binding: path=%q model=%v", gotPath, body["model"])
	}
	// BillingBinding 返回同一快照（Anthropic 默认模型场景）。
	bm := &agentBillingModel{settings: fakeAssistantSettings{s: assistant.Settings{Provider: assistant.ProviderAnthropic, BaseURL: "https://api.example.com", APIKey: "k"}}}
	model, binding, err := bm.BillingBinding(context.Background())
	if err != nil || model != assistant.DefaultAnthropicModel {
		t.Fatalf("BillingBinding 应返回默认模型与快照: model=%q err=%v", model, err)
	}
	if bs, ok := binding.(assistant.Settings); !ok || bs.Model != assistant.DefaultAnthropicModel || bs.APIKey != "k" {
		t.Fatalf("Binding 快照异常: %+v", binding)
	}
}

// read_file 读到的图片（ADR-311）：工具结果的 Images 透传给 assistant；Anthropic 协议的模型声明支持看图。
func TestToAssistantMessageImagesAndVision(t *testing.T) {
	m := toAssistantMessage(platform.AgentMessage{Role: platform.AgentRoleUser, Content: []platform.AgentContentBlock{
		{Type: platform.AgentBlockToolResult, ToolUseID: "t1", Content: "{}", Images: []platform.AgentImage{{MediaType: "image/png", Data: []byte{1}}}},
	}})
	if len(m.Content) != 1 || len(m.Content[0].Images) != 1 || m.Content[0].Images[0].MediaType != "image/png" {
		t.Fatalf("图片应透传: %+v", m.Content)
	}
	// 读图能力以模型配置的开关为准（ADR-430），不再按协议判断；按本次用途读取设置。
	for name, c := range map[string]struct {
		s    assistant.Settings
		want bool
	}{
		"openai 开启":    {assistant.Settings{Provider: assistant.ProviderOpenAICompatible, BaseURL: "http://x", APIKey: "k", Model: "m", Vision: true}, true},
		"anthropic 关闭": {assistant.Settings{Provider: assistant.ProviderAnthropic, BaseURL: "http://x", APIKey: "k", Model: "m"}, false},
		"未配置":          {assistant.Settings{Vision: true}, false},
	} {
		src := &purposeRecorder{s: c.s}
		a := &agentModelAdapter{settings: src}
		if got := a.SupportsImages(context.Background(), "routine"); got != c.want {
			t.Errorf("%s SupportsImages = %v, want %v", name, got, c.want)
		}
		if len(src.purposes) != 1 || src.purposes[0] != "routine" {
			t.Errorf("%s 应按用途读取设置: %v", name, src.purposes)
		}
	}
	// 用户消息里的图片块（员工附件，ADR-432）：加载到图片时转为 assistant 图片块；没有字节的不发送
	m = toAssistantMessage(platform.AgentMessage{Role: platform.AgentRoleUser, Content: []platform.AgentContentBlock{
		{Type: platform.AgentBlockText, Text: "看图"},
		{Type: platform.AgentBlockImage, ImageRef: "uploads/a.png", Images: []platform.AgentImage{{MediaType: "image/png", Data: []byte{1}}}},
		{Type: platform.AgentBlockImage, ImageRef: "uploads/b.png"},
	}})
	if len(m.Content) != 2 || m.Content[1].Type != assistant.BlockImage || len(m.Content[1].Images) != 1 {
		t.Fatalf("图片块应透传、空图片块跳过: %+v", m.Content)
	}
}

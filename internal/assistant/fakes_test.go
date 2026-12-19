package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeModel 是用 httptest 伪造的 Anthropic Messages API：按脚本逐次返回回复，并记录请求体。
type fakeModel struct {
	mu       sync.Mutex
	srv      *httptest.Server
	script   []modelTurn
	requests []map[string]any
	fallback modelTurn // 脚本用完后的回复（为 nil 时返回 500）
}

type modelTurn func(n int) []string

func newFakeModel(t *testing.T, turns ...modelTurn) *fakeModel {
	t.Helper()
	m := &fakeModel{script: turns}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		n := len(m.requests)
		m.requests = append(m.requests, body)
		var turn modelTurn
		if n < len(m.script) {
			turn = m.script[n]
		} else {
			turn = m.fallback
		}
		m.mu.Unlock()
		if turn == nil {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"脚本已用完"}}`))
			return
		}
		lines := turn(n)
		if len(lines) == 1 && strings.HasPrefix(lines[0], httpErrorPrefix) { // errorReply：返回 HTTP 400 错误体
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(strings.TrimPrefix(lines[0], httpErrorPrefix)))
			return
		}
		sse(w, lines...)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *fakeModel) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.requests)
}

func (m *fakeModel) request(i int) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requests[i]
}

const httpErrorPrefix = "HTTP400:"

// errorReply 让模型服务以 HTTP 400 返回给定错误体。
func errorReply(body string) modelTurn {
	return func(int) []string { return []string{httpErrorPrefix + body} }
}

// textReply 生成只含文本的回复（两段增量）。
func textReply(text string) modelTurn {
	return func(int) []string {
		half := len([]rune(text)) / 2
		a, b := string([]rune(text)[:half]), string([]rune(text)[half:])
		return []string{
			anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":100,"output_tokens":1}}}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
			anthropicEvent("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, a)),
			anthropicEvent("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, b)),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":20}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`),
		}
	}
}

// toolReply 生成调用一个或多个工具的回复。calls 为 工具名, 参数JSON 交替。
func toolReply(calls ...string) modelTurn {
	return func(n int) []string {
		ev := []string{anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":100,"output_tokens":1}}}`)}
		for i := 0; i+1 < len(calls); i += 2 {
			idx := i / 2
			ev = append(ev,
				anthropicEvent("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"tool_use","id":"tu_%d_%d","name":%q,"input":{}}}`, idx, n, idx, calls[i])),
				anthropicEvent("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"input_json_delta","partial_json":%q}}`, idx, calls[i+1])),
				anthropicEvent("content_block_stop", fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, idx)),
			)
		}
		return append(ev,
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":10}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`))
	}
}

// fakeInvoker 记录调用并按能力 ID 返回预设结果。
type fakeInvoker struct {
	mu       sync.Mutex
	handlers map[string]func(args json.RawMessage) (*contract.Result, error)
	calls    []invokedCall
}

type invokedCall struct {
	P    contract.Principal
	ID   string
	Args json.RawMessage
}

func (f *fakeInvoker) Invoke(_ context.Context, p *contract.Principal, id string, raw json.RawMessage) (*contract.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, invokedCall{P: *p, ID: id, Args: raw})
	h := f.handlers[id]
	f.mu.Unlock()
	if h == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "能力 %s 不存在", id)
	}
	return h(raw)
}

func (f *fakeInvoker) ids() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = c.ID
	}
	return out
}

func value(v any) func(json.RawMessage) (*contract.Result, error) {
	return func(json.RawMessage) (*contract.Result, error) { return &contract.Result{Value: v}, nil }
}

type fakeCatalog struct {
	caps   []CapabilityInfo
	got    *contract.Principal   // 最近一次以助手调用者身份列出时的调用者
	all    []*contract.Principal // 全部列出请求的调用者
	onList func()                // 列出时回调（测试事件顺序）
}

func (c *fakeCatalog) ListFor(_ context.Context, p *contract.Principal, app string) ([]CapabilityInfo, error) {
	if c.onList != nil {
		c.onList()
	}
	c.all = append(c.all, p)
	if p.Channel == contract.ChannelAssistant {
		c.got = p
	}
	var out []CapabilityInfo
	for _, ci := range c.caps {
		if app == "" || len(ci.ID) > len(app) && ci.ID[:len(app)+1] == app+"." {
			out = append(out, ci)
		}
	}
	return out, nil
}

type fixedSettings struct {
	s   Settings
	err error
}

func (f fixedSettings) AssistantSettings(context.Context) (Settings, error) { return f.s, f.err }

// sinkEvent 是一条记录下来的流式事件。
type sinkEvent struct {
	Name string
	Data map[string]any
}

// recordingSink 实现 contract.StreamSink，记录事件。
type recordingSink struct {
	mu     sync.Mutex
	events []sinkEvent
}

func (r *recordingSink) Emit(_ context.Context, name string, data json.RawMessage) error {
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, sinkEvent{Name: name, Data: m})
	return nil
}

// types 返回事件名序列（连续的 text_delta 合并为一个）。
func (r *recordingSink) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		if len(out) > 0 && out[len(out)-1] == e.Name && e.Name == EventTextDelta {
			continue
		}
		out = append(out, e.Name)
	}
	return out
}

func (r *recordingSink) byName(name string) []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []map[string]any
	for _, e := range r.events {
		if e.Name == name {
			out = append(out, e.Data)
		}
	}
	return out
}

// harness 组装一个测试用的助手服务。
type harness struct {
	svc     *Service
	model   *fakeModel
	inv     *fakeInvoker
	catalog *fakeCatalog
	store   *MemoryStore
	sink    *recordingSink
	user    *contract.Principal
	now     time.Time
}

const draftYAML = "apiVersion: zeokeel.com/v1\nkind: Object\nmetadata:\n  name: customer\n"

func defaultCaps() []CapabilityInfo {
	caps := []CapabilityInfo{
		{ID: "crm.customer.query", Title: "查询客户", Kind: contract.KindQuery, Input: json.RawMessage(`{"type":"object"}`)},
		{ID: "crm.customer.create", Title: "新建客户", Kind: contract.KindMutation, Input: json.RawMessage(`{"type":"object"}`)},
		{ID: "crm.dsl.publish", Title: "发布 DSL", Kind: contract.KindMutation, Input: json.RawMessage(`{"type":"object"}`)},
		{ID: "crm.dsl.draft.save", Title: "保存草稿", Kind: contract.KindMutation, Input: json.RawMessage(`{"type":"object"}`)},
		{ID: "oa.dsl.get", Title: "其他应用", Kind: contract.KindQuery, Input: json.RawMessage(`{"type":"object"}`)},
	}
	for rest, kind := range fixedTools {
		caps = append(caps, CapabilityInfo{ID: "crm." + rest, Title: rest, Description: "能力 " + rest, Kind: kind, Input: json.RawMessage(`{"type":"object"}`)})
	}
	return caps
}

func defaultHandlers() map[string]func(json.RawMessage) (*contract.Result, error) {
	return map[string]func(json.RawMessage) (*contract.Result, error){
		"crm.dsl.get":            value(map[string]any{"id": "v1", "status": "published", "source": draftYAML}),
		"crm.dsl.schema":         value(map[string]any{"schemas": map[string]any{"Object": map[string]any{"title": "OBJECT_SCHEMA_MARKER"}}}),
		"crm.dsl.draft.save":     value(map[string]any{"id": "d1", "contentHash": "h1", "valid": true, "diagnostics": []any{}}),
		"crm.dsl.draft.validate": value(map[string]any{"valid": true, "diagnostics": []any{}}),
		"crm.dsl.draft.plan": value(map[string]any{"risk": "low", "text": "新增字段 phone", "executable": true, "contentHash": "h1",
			"changes": []any{map[string]any{"change": "modified", "kind": "Object", "name": "customer", "id": "o1"}}}),
		"crm.dsl.publish":    value(map[string]any{"migrationId": "m1"}),
		"crm.customer.query": value(map[string]any{"items": []any{map[string]any{"name": "甲公司"}}}),
	}
}

func newHarness(t *testing.T, turns ...modelTurn) *harness {
	t.Helper()
	h := &harness{
		model:   newFakeModel(t, turns...),
		inv:     &fakeInvoker{handlers: defaultHandlers()},
		catalog: &fakeCatalog{caps: defaultCaps()},
		store:   NewMemoryStore(),
		sink:    &recordingSink{},
		user:    &contract.Principal{UserID: uuid.New(), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI},
		now:     time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC),
	}
	svc, err := New(Options{
		Invoker:  h.inv,
		Catalog:  h.catalog,
		Settings: fixedSettings{s: Settings{Provider: ProviderAnthropic, BaseURL: h.model.srv.URL, APIKey: "k", MaxTokensPerDay: 1_000_000}},
		Doer:     testDoer(t),
		Store:    h.store,
		Usage:    h.store,
		Knowledge: Knowledge{
			DSLSummary:   "DSL_SUMMARY_MARKER",
			CELFunctions: "CEL_FUNCTIONS_MARKER",
		},
		Now: func() time.Time { return h.now },
	})
	require.NoError(t, err)
	h.svc = svc
	return h
}

func (h *harness) ctx() context.Context {
	return contract.WithStreamSink(context.Background(), h.sink)
}

func (h *harness) chat(t *testing.T, in ChatInput) (*ChatOutput, error) {
	t.Helper()
	return h.svc.Chat(h.ctx(), h.user, "crm", in, "")
}

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	require.NoError(t, err)
	return l
}

func h0() time.Time { return time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC) }

// Port of DSH packages/session/session-title-llm/tests/llm.spec.ts.

package sessiontitlellm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

// recordingAdapter replays a script and records each dispatched request.
type recordingAdapter struct {
	script     []llm.StreamChunk
	onDispatch func()
	efforts    []string
	delay      time.Duration
	cooperate  bool

	mu       sync.Mutex
	requests []*llm.GenerateOptions
}

func (a *recordingAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	info := llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}
	if len(a.efforts) > 0 {
		reasoning := &llm.LlmModelReasoningInfo{}
		for _, id := range a.efforts {
			reasoning.Efforts = append(reasoning.Efforts, llm.LlmReasoningEffortInfo{ID: llm.ReasoningEffortID(id), Name: id})
		}
		info.Reasoning = reasoning
	}
	return info, nil
}

func (a *recordingAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		if a.onDispatch != nil {
			a.onDispatch()
		}
		a.mu.Lock()
		a.requests = append(a.requests, options)
		a.mu.Unlock()
		if a.cooperate {
			<-options.Signal.Done()
			yield(llm.StreamChunk{}, context.Cause(options.Signal))
			return
		}
		if a.delay > 0 {
			time.Sleep(a.delay)
		}
		for _, chunk := range a.script {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

func (a *recordingAdapter) all() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions{}, a.requests...)
}

var script = []llm.StreamChunk{
	llm.BlockStartChunk(0, llm.BlockText),
	llm.TextDeltaChunk(0, "  五个字标题  "),
	llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
}

func baseConfig(overrides map[string]any) map[string]any {
	config := map[string]any{"maxInputBytes": 1000.0, "maxOutputTokens": 32.0, "timeoutMs": 1000.0}
	for key, value := range overrides {
		config[key] = value
	}
	return config
}

func resolved(t *testing.T, overrides map[string]any) ResolvedSessionTitleLlmConfig {
	t.Helper()
	return must(ResolveSessionTitleLlmConfig(baseConfig(overrides)))
}

func floorSelector(model llm.LlmResolvedModelInfo) llm.ReasoningEffortID {
	if model.Reasoning == nil || len(model.Reasoning.Efforts) == 0 {
		return ""
	}
	return model.Reasoning.Efforts[0].ID
}

func ceilingSelector(model llm.LlmResolvedModelInfo) llm.ReasoningEffortID {
	if model.Reasoning == nil || len(model.Reasoning.Efforts) == 0 {
		return ""
	}
	return model.Reasoning.Efforts[len(model.Reasoning.Efforts)-1].ID
}

const titleProvider = sessiontitle.SessionTitleProviderId("test-title-provider")

type harness struct {
	ctx      cordis.Context
	sessions *session.SessionStore
	runtime  *llm.LlmRuntime
	next     int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(root.Plugin(session.Plugin{}, nil))
	must(root.Plugin(llm.Plugin{}, nil))
	h := &harness{ctx: root}
	h.sessions, _ = cordis.Get(root, session.Key)
	h.runtime, _ = cordis.Get(root, llm.Key)
	return h
}

func withAdapter(t *testing.T, adapter *recordingAdapter, routes ...string) *harness {
	t.Helper()
	h := newHarness(t)
	if len(routes) == 0 {
		routes = []string{"current-route"}
	}
	must(h.runtime.RegisterAdapter(h.ctx, routes, adapter))
	return h
}

var appendIntent = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

func (h *harness) request(signal context.Context, headerMaxTokens int) sessiontitle.SessionTitleProviderRequest {
	h.next++
	s := must(h.sessions.Create(h.ctx, session.SessionID(fmt.Sprintf("title-call-%d", h.next)), nil))
	must(s.Append(session.EventTurnStart, map[string]any{"turn": 1}, nil))
	if headerMaxTokens > 0 {
		must(s.Append(session.EventRequestHeader, map[string]any{
			"header": map[string]any{"config": map[string]any{"provider": "current-route", "model": "current-model", "maxTokens": headerMaxTokens}},
			"reason": "initial",
		}, nil))
	}
	first := must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("first prompt")}, llm.MessageSource{Kind: llm.SourceUser}), appendIntent))
	second := must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("第二个问题")}, llm.MessageSource{Kind: llm.SourceUser}), appendIntent))
	must(s.Append(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil))
	if signal == nil {
		signal = context.Background()
	}
	return sessiontitle.SessionTitleProviderRequest{
		Session:  s,
		Messages: []sessiontitle.SessionTitleUserMessage{{Seq: first.Seq, Text: "first prompt"}, {Seq: second.Seq, Text: "第二个问题"}},
		Route:    &sessiontitle.SessionTitleModelIdentity{Provider: "current-route", Model: "current-model"},
		Signal:   signal,
	}
}

func prepared(request sessiontitle.SessionTitleProviderRequest, edit func(*SessionTitleLlmPreparedRequest)) SessionTitleLlmPreparedRequest {
	out := SessionTitleLlmPreparedRequest{System: "Exact provider system prompt", Input: "Exact provider user input",
		SelectReasoningEffort: func(llm.LlmResolvedModelInfo) llm.ReasoningEffortID { return "" }}
	for _, message := range request.Messages {
		out.MessageSeqs = append(out.MessageSeqs, message.Seq)
	}
	if edit != nil {
		edit(&out)
	}
	return out
}

func loggedRequest(s *session.Session) (*SessionTitleLlmRequestEventData, json.RawMessage) {
	events := s.Events()
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == EventTitleLlmRequest {
			data := must(session.DecodeData[SessionTitleLlmRequestEventData](events[i]))
			raw := must(events[i].MarshalJSON())
			return &data, raw
		}
	}
	return nil, nil
}

func TestDispatchesThePreparedRequestAndLogsAttribution(t *testing.T) {
	adapter := &recordingAdapter{script: script, efforts: []string{"off", "low", "high", "max"}}
	h := withAdapter(t, adapter)
	request := h.request(nil, 0)
	loggedAtDispatch := false
	adapter.onDispatch = func() { data, _ := loggedRequest(request.Session); loggedAtDispatch = data != nil }
	preparedRequest := prepared(request, func(p *SessionTitleLlmPreparedRequest) {
		p.System = "Provider-owned system instruction"
		p.Input = "Provider-owned user payload with 第二个问题"
		p.SelectReasoningEffort = floorSelector
	})
	result := must(ExecuteSessionTitleLlm(h.ctx, resolved(t, nil), request, titleProvider, preparedRequest))
	if !reflect.DeepEqual(result.Blocks, []llm.ContentBlock{llm.TextBlock("  五个字标题  ")}) || result.Finish.Kind != llm.FinishStop ||
		result.Model != (sessiontitle.SessionTitleModelIdentity{Provider: "current-route", Model: "current-model"}) || !loggedAtDispatch {
		t.Fatalf("%+v", result)
	}
	requests := adapter.all()
	options := requests[0]
	if len(requests) != 1 || llm.IsAgentLoopRequest(options) || options.Provider != "current-route" || options.Model != "current-model" ||
		*options.MaxTokens != 32 || options.SessionID != string(request.Session.ID()) || options.Purpose != "session-title" ||
		options.ReasoningEffort != "off" || *options.System != preparedRequest.System || options.Messages[0].Content[0].Text != preparedRequest.Input {
		t.Fatalf("%+v", options)
	}
	if options.Messages[0].Source.Kind != MessageSourceKind {
		t.Fatalf("%+v", options.Messages[0].Source)
	}
	data, raw := loggedRequest(request.Session)
	if data.TitleProvider != titleProvider || !reflect.DeepEqual(data.MessageSeqs, preparedRequest.MessageSeqs) || data.System != preparedRequest.System ||
		data.MaxTokens != 32 || data.ReasoningEffort != "off" || data.Messages[0].ID != options.Messages[0].ID {
		t.Fatalf("%+v", data)
	}
	want := fmt.Sprintf(`"data":{"titleProvider":"test-title-provider","messageSeqs":[1,2],"route":{"provider":"current-route","model":"current-model"},"system":"Provider-owned system instruction","messages":[{"role":"user","id":%q,"content":[{"type":"text","text":"Provider-owned user payload with 第二个问题"}],"source":{"kind":"dsh-session-title-llm"}}],"maxTokens":32,"reasoningEffort":"off"}`, options.Messages[0].ID)
	if !strings.Contains(string(raw), want) {
		t.Fatalf("%s\nwant %s", raw, want)
	}
}

func TestForwardsADifferentReasoningSelector(t *testing.T) {
	adapter := &recordingAdapter{script: script, efforts: []string{"off", "low", "high", "max"}}
	h := withAdapter(t, adapter)
	request := h.request(nil, 0)
	must(ExecuteSessionTitleLlm(h.ctx, resolved(t, nil), request, titleProvider, prepared(request, func(p *SessionTitleLlmPreparedRequest) { p.SelectReasoningEffort = ceilingSelector })))
	data, _ := loggedRequest(request.Session)
	if options := adapter.all()[0]; *options.MaxTokens != 32 || data.MaxTokens != 32 || options.ReasoningEffort != "max" || data.ReasoningEffort != "max" {
		t.Fatalf("%+v %+v", options, data)
	}
}

func TestTitleOutputCapIsIndependentOfTheConversationCap(t *testing.T) {
	for _, header := range []int{8, 4096} {
		adapter := &recordingAdapter{script: script}
		h := withAdapter(t, adapter)
		request := h.request(nil, header)
		result := must(ExecuteSessionTitleLlm(h.ctx, resolved(t, nil), request, titleProvider, prepared(request, nil)))
		data, _ := loggedRequest(request.Session)
		if result.Model.Provider != "current-route" || *adapter.all()[0].MaxTokens != 32 || data.MaxTokens != 32 {
			t.Fatal(header)
		}
	}
}

func TestEnforcesTheExactMultibyteInputLimit(t *testing.T) {
	adapter := &recordingAdapter{script: script}
	h := withAdapter(t, adapter)
	request := h.request(nil, 0)
	input := `标题输入："番茄"`
	inputBytes := len(input)
	_, err := ExecuteSessionTitleLlm(h.ctx, resolved(t, map[string]any{"maxInputBytes": float64(inputBytes - 1)}), request, titleProvider,
		prepared(request, func(p *SessionTitleLlmPreparedRequest) { p.Input = input }))
	if err == nil || !strings.Contains(err.Error(), "exceeding maxInputBytes") || len(adapter.all()) != 0 {
		t.Fatalf("%v", err)
	}
	if data, _ := loggedRequest(request.Session); data != nil {
		t.Fatal("logged")
	}
	result := must(ExecuteSessionTitleLlm(h.ctx, resolved(t, map[string]any{"maxInputBytes": float64(inputBytes)}), request, titleProvider,
		prepared(request, func(p *SessionTitleLlmPreparedRequest) { p.Input = input })))
	if len(result.Blocks) != 1 || len(adapter.all()) != 1 {
		t.Fatal("not dispatched")
	}
}

func TestRejectsAnUnregisteredRouteBeforeRecording(t *testing.T) {
	h := newHarness(t)
	var streamed int
	must(h.ctx.OnWaterfall(llm.EventStream, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		streamed++
		return next.Next()
	}))
	request := h.request(nil, 0)
	_, err := ExecuteSessionTitleLlm(h.ctx, resolved(t, nil), request, titleProvider, prepared(request, nil))
	var failure *llm.LlmError
	if !errors.As(err, &failure) || failure.Failure.Code != "NO_ADAPTER" || streamed != 0 {
		t.Fatalf("%v", err)
	}
	if data, _ := loggedRequest(request.Session); data != nil {
		t.Fatal("logged")
	}
}

func TestSendsNoEffortWhenTheSelectorLeavesItUnset(t *testing.T) {
	adapter := &recordingAdapter{script: script, efforts: []string{"off", "low"}}
	h := withAdapter(t, adapter)
	request := h.request(nil, 0)
	must(ExecuteSessionTitleLlm(h.ctx, resolved(t, nil), request, titleProvider, prepared(request, nil)))
	if effort := adapter.all()[0].ReasoningEffort; effort != "" {
		t.Fatalf("%q", effort)
	}
}

func TestExplicitOverridesAndFinalInputBound(t *testing.T) {
	adapter := &recordingAdapter{script: script}
	h := withAdapter(t, adapter, "explicit-route")
	oversized := h.request(nil, 0)
	config := resolved(t, map[string]any{"provider": "explicit-route", "model": "explicit-model", "maxInputBytes": 20.0})
	_, err := ExecuteSessionTitleLlm(h.ctx, config, oversized, titleProvider, prepared(oversized, func(p *SessionTitleLlmPreparedRequest) { p.Input = strings.Repeat("x", 21) }))
	if err == nil || !strings.Contains(err.Error(), "maxInputBytes") || len(adapter.all()) != 0 {
		t.Fatalf("%v", err)
	}
	config.MaxInputBytes = 1000
	within := h.request(nil, 0)
	must(ExecuteSessionTitleLlm(h.ctx, config, within, titleProvider, prepared(within, func(p *SessionTitleLlmPreparedRequest) { p.Input = strings.Repeat("x", 21) })))
	if options := adapter.all()[0]; options.Provider != "explicit-route" || options.Model != "explicit-model" {
		t.Fatalf("%+v", options)
	}
}

func TestRequiresEveryLimitAndACompleteRoutePair(t *testing.T) {
	cases := []struct {
		config map[string]any
		want   string
	}{
		{nil, "configuration is required"},
		{baseConfig(map[string]any{"extra": true}), `unknown config key "extra"`},
		{baseConfig(map[string]any{"maxInputBytes": 0.0}), "maxInputBytes must be a positive integer"},
		{baseConfig(map[string]any{"maxOutputTokens": 1.5}), "maxOutputTokens must be a positive integer"},
		{baseConfig(map[string]any{"timeoutMs": 0.0}), "timeoutMs must be a positive integer"},
		{baseConfig(map[string]any{"provider": "only-provider"}), "provider and model must be supplied together"},
		{baseConfig(map[string]any{"model": "only-model"}), "provider and model must be supplied together"},
		{baseConfig(map[string]any{"provider": "", "model": "model"}), "overrides must be non-empty strings"},
		{baseConfig(map[string]any{"provider": "provider", "model": ""}), "overrides must be non-empty strings"},
		{baseConfig(map[string]any{"provider": 1.0, "model": "model"}), "overrides must be non-empty strings"},
		{baseConfig(map[string]any{"provider": "provider", "model": 1.0}), "overrides must be non-empty strings"},
		{baseConfig(map[string]any{"timeoutMs": float64(timeout.MaxTimerDelayMs + 1)}), "timeoutMs must not exceed"},
	}
	for _, item := range cases {
		if _, err := ResolveSessionTitleLlmConfig(item.config); err == nil || !strings.Contains(err.Error(), item.want) {
			t.Fatalf("%v: %v", item.config, err)
		}
	}
	if _, err := ResolveSessionTitleLlmConfig(baseConfig(nil)); err != nil {
		t.Fatal(err)
	}
}

func TestRejectsAbsentRouteEmptyAttributionAndPreAbortedCaller(t *testing.T) {
	adapter := &recordingAdapter{script: script}
	h := withAdapter(t, adapter)
	config := resolved(t, nil)
	unrouted := h.request(nil, 0)
	unrouted.Route = nil
	_, err := ExecuteSessionTitleLlm(h.ctx, config, unrouted, titleProvider, prepared(unrouted, nil))
	if err == nil || !strings.Contains(err.Error(), "no logged request route") {
		t.Fatalf("%v", err)
	}
	empty := h.request(nil, 0)
	_, err = ExecuteSessionTitleLlm(h.ctx, config, empty, titleProvider, prepared(empty, func(p *SessionTitleLlmPreparedRequest) { p.MessageSeqs = nil }))
	if err == nil || !strings.Contains(err.Error(), "at least one source message") {
		t.Fatalf("%v", err)
	}
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("caller stopped"))
	stopped := h.request(cancelled, 0)
	_, err = ExecuteSessionTitleLlm(h.ctx, config, stopped, titleProvider, prepared(stopped, nil))
	if err == nil || err.Error() != "caller stopped" || len(adapter.all()) != 0 {
		t.Fatalf("%v", err)
	}
}

func TestPreservesTerminalFailureDetails(t *testing.T) {
	for _, item := range []struct{ kind, message, code string }{
		{llm.FinishError, "provider failed", "SERVER"},
		{llm.FinishAborted, "provider aborted", "ABORTED"},
	} {
		adapter := &recordingAdapter{script: []llm.StreamChunk{llm.FinishChunk(llm.FinishReason{Kind: item.kind, Failure: &llm.LlmFailure{Message: item.message, Code: item.code}}, nil)}}
		h := withAdapter(t, adapter)
		request := h.request(nil, 0)
		_, err := ExecuteSessionTitleLlm(h.ctx, resolved(t, nil), request, titleProvider, prepared(request, nil))
		var failure *FinishError
		if !errors.As(err, &failure) || failure.Message != item.message || failure.Code != item.code {
			t.Fatalf("%v", err)
		}
		if data, _ := loggedRequest(request.Session); data == nil {
			t.Fatal("not logged")
		}
	}
}

func TestReturnsMaxTokensAndToolCallFinishes(t *testing.T) {
	adapter := &recordingAdapter{script: []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText), llm.TextDeltaChunk(0, "partial title"),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishMaxTokens}, nil),
	}}
	h := withAdapter(t, adapter)
	request := h.request(nil, 0)
	result := must(ExecuteSessionTitleLlm(h.ctx, resolved(t, nil), request, titleProvider, prepared(request, nil)))
	if result.Finish.Kind != llm.FinishMaxTokens || !reflect.DeepEqual(result.Blocks, []llm.ContentBlock{llm.TextBlock("partial title")}) {
		t.Fatalf("%+v", result)
	}
	name := "unexpected"
	tools := &recordingAdapter{script: []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText), llm.TextDeltaChunk(0, "text beside a tool call"),
		llm.BlockStartChunk(1, llm.BlockToolCall), llm.ToolCallDeltaChunk(1, "title-tool", &name, "{}"),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}}
	h = withAdapter(t, tools)
	request = h.request(nil, 0)
	result = must(ExecuteSessionTitleLlm(h.ctx, resolved(t, nil), request, titleProvider, prepared(request, nil)))
	if result.Finish.Kind != llm.FinishToolCalls || !reflect.DeepEqual(result.Blocks, []llm.ContentBlock{
		llm.TextBlock("text beside a tool call"), llm.ToolCallBlock("title-tool", "unexpected", "{}"),
	}) {
		t.Fatalf("%+v", result)
	}
}

func TestDeadlineAbortsCooperativeAndLateStreams(t *testing.T) {
	for _, adapter := range []*recordingAdapter{{cooperate: true}, {script: script, delay: 40 * time.Millisecond}} {
		h := withAdapter(t, adapter)
		request := h.request(nil, 0)
		_, err := ExecuteSessionTitleLlm(h.ctx, resolved(t, map[string]any{"timeoutMs": 10.0}), request, titleProvider, prepared(request, nil))
		reason := timeout.TimeoutOf(err, SessionTitleTimeoutCode)
		if reason == nil || reason.TimeoutMs != 10 {
			t.Fatalf("%v", err)
		}
	}
}

func TestCallerCancellationPropagatesThroughTheComposedSignal(t *testing.T) {
	adapter := &recordingAdapter{cooperate: true}
	h := withAdapter(t, adapter)
	caller, cancel := context.WithCancelCause(context.Background())
	request := h.request(caller, 0)
	go func() {
		for len(adapter.all()) == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel(errors.New("caller stopped"))
	}()
	_, err := ExecuteSessionTitleLlm(h.ctx, resolved(t, nil), request, titleProvider, prepared(request, nil))
	if err == nil || err.Error() != "caller stopped" {
		t.Fatalf("%v", err)
	}
}

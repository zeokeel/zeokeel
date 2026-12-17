package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func acceptSSE() reqOpt {
	return func(r *http.Request) { r.Header.Set("Accept", "text/event-stream, application/json") }
}

type sseEvent struct{ name, data string }

func parseEvents(t *testing.T, raw string) []sseEvent {
	t.Helper()
	var out []sseEvent
	for _, block := range strings.Split(strings.TrimSpace(raw), "\n\n") {
		var ev sseEvent
		for _, line := range strings.Split(block, "\n") {
			switch {
			case line == ": ping":
				continue
			case strings.HasPrefix(line, "event: "):
				ev.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				if ev.data != "" {
					t.Fatalf("data 应只有一行: %q", block)
				}
				ev.data = strings.TrimPrefix(line, "data: ")
			default:
				t.Fatalf("意外的行 %q", line)
			}
		}
		if ev.name != "" {
			out = append(out, ev)
		}
	}
	return out
}

func emitting(events ...string) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		sink := contract.StreamSinkFrom(ctx)
		if sink == nil {
			return nil
		}
		for i := 0; i+1 < len(events); i += 2 {
			if err := sink.Emit(ctx, events[i], json.RawMessage(events[i+1])); err != nil {
				return err
			}
		}
		return nil
	}
}

func TestCallStreamSuccess(t *testing.T) {
	emit := emitting("conversation", `{"conversationId":"c1"}`, "text_delta", "{\n  \"delta\": \"你好\"\n}")
	reg := &fakeReg{fn: func(ctx context.Context) (*contract.Result, error) {
		if err := emit(ctx); err != nil {
			return nil, err
		}
		return &contract.Result{Value: map[string]any{"conversationId": "c1"}}, nil
	}}
	resp, _, raw := do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/crm.assistant.chat", `{}`, acceptSSE())
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") ||
		resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Request-Id") == "" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	ev := parseEvents(t, raw)
	want := []sseEvent{{"conversation", `{"conversationId":"c1"}`}, {"text_delta", `{"delta":"你好"}`}, {"result", `{"conversationId":"c1"}`}}
	if len(ev) != len(want) {
		t.Fatalf("事件 = %+v", ev)
	}
	for i := range want {
		if ev[i] != want[i] {
			t.Fatalf("事件 %d = %+v，期望 %+v", i, ev[i], want[i])
		}
	}
}

func TestCallStreamErrorAfterStart(t *testing.T) {
	e := contract.Errorf(contract.CodeConfirmationRequired, "需要确认")
	e.Details = map[string]any{"confirmationId": "abc", "confirmUrl": site + "/confirm/abc", "expiresAt": "2026-12-10T08:10:00Z"}
	reg := &fakeReg{fn: func(ctx context.Context) (*contract.Result, error) {
		_ = emitting("conversation", `{"conversationId":"c1"}`)(ctx)
		return nil, e
	}}
	resp, _, raw := do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/x.y", `{}`, acceptSSE())
	if resp.StatusCode != 200 {
		t.Fatalf("流开始后状态码已发送: %d", resp.StatusCode)
	}
	ev := parseEvents(t, raw)
	if len(ev) != 2 || ev[1].name != "error" {
		t.Fatalf("%+v", ev)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(ev[1].data), &m)
	if m["code"] != "confirmation_required" || m["confirmationId"] != "abc" || m["details"] != nil {
		t.Fatalf("统一错误结构（确认指引在顶层）: %v", m)
	}

	// 内部错误不暴露细节，带 traceId
	reg = &fakeReg{fn: func(ctx context.Context) (*contract.Result, error) {
		_ = emitting("text_delta", `{"delta":"x"}`)(ctx)
		return nil, context.DeadlineExceeded
	}}
	_, _, raw = do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/x.y", `{}`, acceptSSE(),
		func(r *http.Request) { r.Header.Set("X-Request-Id", "req-9") })
	ev = parseEvents(t, raw)
	_ = json.Unmarshal([]byte(ev[len(ev)-1].data), &m)
	if ev[len(ev)-1].name != "error" || m["code"] != "internal" || m["traceId"] != "req-9" {
		t.Fatalf("%+v %v", ev, m)
	}
}

// 尚未输出任何事件时（例如 "助手未配置"、幂等重放、普通能力），响应与非流式相同。
func TestCallStreamBeforeStartFallsBackToJSON(t *testing.T) {
	reg := &fakeReg{err: contract.Errorf(contract.CodeUnavailable, "助手未配置")}
	resp, m, _ := do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/x.y", `{}`, acceptSSE())
	if resp.StatusCode != 503 || m["code"] != "unavailable" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
	reg = &fakeReg{res: &contract.Result{Value: map[string]any{"id": "r1"}, Replayed: true}}
	resp, m, _ = do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/x.y", `{}`, acceptSSE())
	if resp.StatusCode != 200 || m["id"] != "r1" || resp.Header.Get("ZeoKeel-Replayed") != "true" {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
}

func TestCallNonStreamHasNoSink(t *testing.T) {
	var got contract.StreamSink
	reg := &fakeReg{fn: func(ctx context.Context) (*contract.Result, error) {
		got = contract.StreamSinkFrom(ctx)
		return &contract.Result{Value: 1}, nil
	}}
	resp, _, raw := do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/x.y", `{}`)
	if got != nil || resp.StatusCode != 200 || raw != "1" {
		t.Fatalf("非流式请求不放入 sink: %v %d %s", got, resp.StatusCode, raw)
	}
}

func TestStreamSinkRejectsBadEventsAndAfterClose(t *testing.T) {
	var sink contract.StreamSink
	reg := &fakeReg{fn: func(ctx context.Context) (*contract.Result, error) {
		sink = contract.StreamSinkFrom(ctx)
		for _, name := range []string{"", "a\nb", "result", "error"} {
			if sink.Emit(ctx, name, json.RawMessage(`{}`)) == nil {
				t.Errorf("事件名 %q 应被拒绝", name)
			}
		}
		if sink.Emit(ctx, "x", json.RawMessage(`{bad`)) == nil {
			t.Error("非法 JSON 应被拒绝")
		}
		return &contract.Result{Value: 1}, nil
	}}
	do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/x.y", `{}`, acceptSSE())
	if sink.Emit(context.Background(), "x", json.RawMessage(`{}`)) == nil {
		t.Fatal("请求结束后 Emit 应返回错误")
	}
}

func TestCallStreamHeartbeat(t *testing.T) {
	if DefaultSSEHeartbeat != 15*time.Second {
		t.Fatal("默认心跳间隔为 15 秒")
	}
	reg := &fakeReg{fn: func(ctx context.Context) (*contract.Result, error) {
		_ = emitting("conversation", `{"conversationId":"c1"}`)(ctx)
		time.Sleep(120 * time.Millisecond)
		return &contract.Result{Value: 1}, nil
	}}
	s, err := New(Options{Registry: reg, Sessions: fakeSessions{}, PublicURL: site, SSEHeartbeat: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	_, _, raw := do(t, s, http.MethodPost, "/api/call/x.y", `{}`, acceptSSE())
	if !strings.Contains(raw, "\n\n: ping\n\n") {
		t.Fatalf("流开始后应定期写出心跳注释行: %q", raw)
	}
	if ev := parseEvents(t, raw); len(ev) != 2 || ev[1].name != "result" {
		t.Fatalf("%+v", ev)
	}
	if strings.HasSuffix(strings.TrimSpace(raw), ": ping") {
		t.Fatal("结束事件之后不再写心跳")
	}

	// 流开始之前不写心跳（仍可能按普通 JSON 响应）
	reg = &fakeReg{fn: func(ctx context.Context) (*contract.Result, error) {
		time.Sleep(60 * time.Millisecond)
		return &contract.Result{Value: 1}, nil
	}}
	s, _ = New(Options{Registry: reg, Sessions: fakeSessions{}, PublicURL: site, SSEHeartbeat: 10 * time.Millisecond})
	_, _, raw = do(t, s, http.MethodPost, "/api/call/x.y", `{}`, acceptSSE())
	if raw != "1" {
		t.Fatalf("%q", raw)
	}
}

// 审计 M1：follow 流在没有任何事件时也必须先建立响应头并启动心跳（StreamStarter），而不是等首个事件。
func TestCallStreamStarterHeartbeatWithoutEvents(t *testing.T) {
	reg := &fakeReg{fn: func(ctx context.Context) (*contract.Result, error) {
		sink := contract.StreamSinkFrom(ctx)
		starter, ok := sink.(contract.StreamStarter)
		if !ok {
			return nil, errors.New("SSE sink 未实现 StreamStarter")
		}
		if err := starter.Start(ctx); err != nil {
			return nil, err
		}
		// 模拟“已追平且暂无新事件”：只等待，不 Emit。
		time.Sleep(80 * time.Millisecond)
		return &contract.Result{Value: map[string]any{"ok": true}}, nil
	}}
	s, err := New(Options{Registry: reg, Sessions: fakeSessions{}, PublicURL: site, SSEHeartbeat: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	resp, _, raw := do(t, s, http.MethodPost, "/api/call/x.y", `{}`, acceptSSE())
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("Start 后应立即返回 SSE 响应头: %d %v", resp.StatusCode, resp.Header)
	}
	if !strings.Contains(raw, ": ping") {
		t.Fatalf("无事件期间应有心跳: %q", raw)
	}
	ev := parseEvents(t, raw)
	if len(ev) != 1 || ev[0].name != "result" || !strings.Contains(ev[0].data, `"ok":true`) {
		t.Fatalf("事件 = %+v", ev)
	}
}

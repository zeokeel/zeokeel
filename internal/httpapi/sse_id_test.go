package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 带 id 的事件写出 `id: <id>` 行（ADR-326），浏览器 / 客户端据此在重连时带 Last-Event-ID。
func TestCallStreamEmitWithID(t *testing.T) {
	reg := &fakeReg{fn: func(ctx context.Context) (*contract.Result, error) {
		sink, ok := contract.StreamSinkFrom(ctx).(contract.StreamIDSink)
		if !ok {
			t.Fatal("SSE sink 应实现 StreamIDSink")
		}
		if err := sink.EmitWithID(ctx, "42", "task_event", json.RawMessage(`{"seq":42}`)); err != nil {
			return nil, err
		}
		if err := sink.EmitWithID(ctx, "bad\nid", "task_event", json.RawMessage(`{}`)); err == nil {
			t.Fatal("含换行的 id 应拒绝")
		}
		return &contract.Result{Value: map[string]any{}}, nil
	}}
	_, _, raw := do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/platform.agent.task.events", `{}`, acceptSSE())
	if !strings.Contains(raw, "id: 42\nevent: task_event\ndata: {\"seq\":42}\n\n") {
		t.Fatalf("应写出 id 行：%q", raw)
	}
}

// Last-Event-ID 请求头经上下文传给能力（ADR-326）。
func TestCallLastEventIDInContext(t *testing.T) {
	var got string
	reg := &fakeReg{fn: func(ctx context.Context) (*contract.Result, error) {
		got = contract.LastEventIDFrom(ctx)
		return &contract.Result{Value: map[string]any{}}, nil
	}}
	do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/platform.agent.task.events", `{}`, acceptSSE(),
		func(r *http.Request) { r.Header.Set("Last-Event-ID", " 17 ") })
	if got != "17" {
		t.Fatalf("LastEventIDFrom = %q", got)
	}
	if contract.LastEventIDFrom(context.Background()) != "" {
		t.Fatal("没有时应为空")
	}
}

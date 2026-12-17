package contract

import (
	"context"
	"encoding/json"
)

// StreamSink 接收能力执行过程中的增量事件（例如 AI 助手的流式输出）。
// 适配器在客户端请求流式响应时（HTTP：Accept: text/event-stream）把它放入上下文；
// handler 用 StreamSinkFrom 取得，为 nil 时表示不流式，只返回最终结果。
type StreamSink interface {
	Emit(ctx context.Context, event string, data json.RawMessage) error
}

// StreamStarter 是可选能力：流式能力在还没有事件写出时也需要立即建立流（响应头 + 心跳），
// 避免“已追平且暂无新事件”的 follow 长时间无字节被代理断开（20.6.4/审计 M1）。
// 调用方通过类型断言使用；未实现时保持“首个事件才写响应头”的兼容行为。
type StreamStarter interface {
	Start(ctx context.Context) error
}

type streamSinkKey struct{}

// WithStreamSink 返回携带 sink 的上下文。
func WithStreamSink(ctx context.Context, s StreamSink) context.Context {
	return context.WithValue(ctx, streamSinkKey{}, s)
}

// StreamSinkFrom 返回上下文中的 sink，没有时为 nil。
func StreamSinkFrom(ctx context.Context) StreamSink {
	s, _ := ctx.Value(streamSinkKey{}).(StreamSink)
	return s
}

// StreamIDSink 是可选能力（ADR-326）：写出带事件 ID 的流式事件（SSE `id:` 行），客户端重连时以 Last-Event-ID 带回。
// 调用方通过类型断言使用；未实现时退回 Emit（无 id）。id 不得含换行。
type StreamIDSink interface {
	EmitWithID(ctx context.Context, id, event string, data json.RawMessage) error
}

type lastEventIDKey struct{}

// WithLastEventID 返回携带客户端上次收到的事件 ID（HTTP 请求头 Last-Event-ID）的上下文。
func WithLastEventID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, lastEventIDKey{}, id)
}

// LastEventIDFrom 返回客户端上次收到的事件 ID，没有时为空串。
func LastEventIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(lastEventIDKey{}).(string)
	return id
}

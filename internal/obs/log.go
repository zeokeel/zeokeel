package obs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"go.opentelemetry.io/otel/trace"
)

// LogOptions 是日志配置（observability.log_level / log_format，第 15.6 节）。
type LogOptions struct {
	Level    string // debug | info | warn | error
	Format   string // json | text
	Instance string // 实例 ID，作为每条日志的 instance 字段
}

// ParseLevel 解析日志级别。
func ParseLevel(s string) (slog.Level, error) {
	switch s {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("无效的日志级别 %q（debug | info | warn | error）", s)
}

// NewLogger 创建 slog 日志器。每条日志带 instance，以及上下文中的 trace_id、request_id、user_id、
// client_id、app、capability（非空时）。调用方不得记录密码、token、Cookie、密钥与请求响应 body。
func NewLogger(w io.Writer, o LogOptions) (*slog.Logger, error) {
	lvl, err := ParseLevel(o.Level)
	if err != nil {
		return nil, err
	}
	ho := &slog.HandlerOptions{Level: lvl}
	var h slog.Handler
	switch o.Format {
	case "json":
		h = slog.NewJSONHandler(w, ho)
	case "text":
		h = slog.NewTextHandler(w, ho)
	default:
		return nil, fmt.Errorf("无效的日志格式 %q（json | text）", o.Format)
	}
	h = h.WithAttrs([]slog.Attr{slog.String("instance", o.Instance)})
	return slog.New(&contextHandler{inner: h}), nil
}

// LogFields 是从上下文注入日志的公共字段。
type LogFields struct {
	RequestID  string
	UserID     string
	ClientID   string
	App        string
	Capability string
}

type logFieldsKey struct{}

// WithLogFields 把非空字段合并到上下文中（覆盖已有的同名字段）。
func WithLogFields(ctx context.Context, f LogFields) context.Context {
	cur := LogFieldsFrom(ctx)
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	set(&cur.RequestID, f.RequestID)
	set(&cur.UserID, f.UserID)
	set(&cur.ClientID, f.ClientID)
	set(&cur.App, f.App)
	set(&cur.Capability, f.Capability)
	return context.WithValue(ctx, logFieldsKey{}, cur)
}

// LogFieldsFrom 取出上下文中的日志字段。
func LogFieldsFrom(ctx context.Context) LogFields {
	f, _ := ctx.Value(logFieldsKey{}).(LogFields)
	return f
}

// contextHandler 在输出前加入上下文中的公共字段。
// 注意：在 WithGroup 之后记录的日志，公共字段会落在该分组内（slog 的限制）；平台代码不使用 WithGroup。
type contextHandler struct {
	inner slog.Handler
}

func (h *contextHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.inner.Enabled(ctx, l)
}

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn && canceledRecord(ctx, r) {
		// 客户端取消请求（页面跳转、停止）是正常操作，不按 ERROR / WARN 记录（B15，ADR-365）
		if !h.inner.Enabled(ctx, slog.LevelDebug) {
			return nil
		}
		d := slog.NewRecord(r.Time, slog.LevelDebug, r.Message, r.PC)
		r.Attrs(func(a slog.Attr) bool { d.AddAttrs(a); return true })
		r = d
	}
	if ctx != nil {
		if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
			r.AddAttrs(slog.String("trace_id", sc.TraceID().String()))
		}
		f := LogFieldsFrom(ctx)
		for _, a := range []struct{ k, v string }{
			{"request_id", f.RequestID}, {"user_id", f.UserID}, {"client_id", f.ClientID},
			{"app", f.App}, {"capability", f.Capability},
		} {
			if a.v != "" {
				r.AddAttrs(slog.String(a.k, a.v))
			}
		}
	}
	return h.inner.Handle(ctx, r)
}

func (h *contextHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return &contextHandler{inner: h.inner.WithAttrs(as)}
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	return &contextHandler{inner: h.inner.WithGroup(name)}
}

// canceledRecord 判断这条日志是否由取消引起：上下文已被取消，或某个错误属性包裹了 context.Canceled。
// 超时（context.DeadlineExceeded）不算，照常记录。
func canceledRecord(ctx context.Context, r slog.Record) bool {
	if ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		return true
	}
	found := false
	r.Attrs(func(a slog.Attr) bool {
		if err, ok := a.Value.Any().(error); ok && errors.Is(err, context.Canceled) {
			found = true
			return false
		}
		return true
	})
	return found
}

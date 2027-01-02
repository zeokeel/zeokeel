package obs

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// RequestIDHeader 是请求 ID 头；客户端提供合法值时沿用，否则生成 UUIDv7。
// 同一请求的访问日志、业务日志、调用日志与错误结构的 traceId 都用这一个 ID（ADR-041、ADR-467）。
const RequestIDHeader = "X-Request-Id"

// ValidRequestID 报告入站请求 ID 是否可沿用：1–128 个可见 ASCII 字符（不含空格与控制字符）。
func ValidRequestID(id string) bool {
	return id != "" && len(id) <= 128 && !strings.ContainsFunc(id, func(c rune) bool { return c < 0x21 || c > 0x7e })
}

// NewRequestID 生成新的请求 ID（UUIDv7）。
func NewRequestID() string { return uuid.Must(uuid.NewV7()).String() }

// RequestIDFrom 返回 HTTPMiddleware 放入上下文的请求 ID；没有时为空串。
func RequestIDFrom(ctx context.Context) string { return LogFieldsFrom(ctx).RequestID }

// HTTPMiddleware 为每个请求记录一条访问日志（方法、路由模板、状态码、耗时、大小；不记录原始路径与查询串）
// 并更新 HTTP 指标。路由模板取自 http.ServeMux 设置的 Request.Pattern，未匹配时为 "unmatched"。
// m 可以为 nil。
func HTTPMiddleware(log *slog.Logger, m *Metrics, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rid := r.Header.Get(RequestIDHeader)
		if !ValidRequestID(rid) {
			rid = NewRequestID()
		}
		w.Header().Set(RequestIDHeader, rid)
		r = r.WithContext(WithLogFields(r.Context(), LogFields{RequestID: rid}))
		rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)

		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		d := time.Since(start)
		status := strconv.Itoa(rw.status)
		if m != nil {
			m.HTTPRequests.WithLabelValues(route, status).Inc()
			m.HTTPDuration.WithLabelValues(route, status).Observe(d.Seconds())
		}
		log.LogAttrs(r.Context(), slog.LevelInfo, "http 请求",
			slog.String("method", r.Method),
			slog.String("route", route),
			slog.Int("status", rw.status),
			slog.Float64("duration_ms", float64(d.Microseconds())/1000),
			slog.Int64("bytes", rw.bytes),
		)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.wroteHeader = true
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Hijack 供 WebSocket 升级（浏览器插件桥接等）：golang.org/x/net/websocket 直接对 ResponseWriter 做
// http.Hijacker 类型断言，不经 http.ResponseController，包装层必须自己实现。接管后访问日志记为 101。
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, fmt.Errorf("接管连接: %w", err)
	}
	if !w.wroteHeader {
		w.status, w.wroteHeader = http.StatusSwitchingProtocols, true
	}
	return c, rw, nil
}

// Unwrap 让 http.ResponseController 访问底层 ResponseWriter（Flush 等）。
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

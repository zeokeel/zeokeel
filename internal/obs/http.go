package obs

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// RequestIDHeader 是请求 ID 头；客户端提供时沿用，否则生成。
const RequestIDHeader = "X-Request-Id"

// HTTPMiddleware 为每个请求记录一条访问日志（方法、路由模板、状态码、耗时、大小；不记录原始路径与查询串）
// 并更新 HTTP 指标。路由模板取自 http.ServeMux 设置的 Request.Pattern，未匹配时为 "unmatched"。
// m 可以为 nil。
func HTTPMiddleware(log *slog.Logger, m *Metrics, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rid := r.Header.Get(RequestIDHeader)
		if rid == "" || len(rid) > 128 {
			rid = newRequestID()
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

func newRequestID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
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
	w.wroteHeader = true
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Unwrap 让 http.ResponseController 访问底层 ResponseWriter（Flush 等）。
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

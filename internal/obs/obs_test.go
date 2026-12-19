package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

func decodeLines(t *testing.T, b *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &m), line)
		out = append(out, m)
	}
	return out
}

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn, "error": slog.LevelError} {
		got, err := ParseLevel(in)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	_, err := ParseLevel("trace")
	assert.ErrorContains(t, err, "日志级别")
}

func TestNewLogger_JSONWithCommonFields(t *testing.T) {
	var buf bytes.Buffer
	log, err := NewLogger(&buf, LogOptions{Level: "info", Format: "json", Instance: "inst-1"})
	require.NoError(t, err)

	ctx := WithLogFields(context.Background(), LogFields{RequestID: "r1", UserID: "u1"})
	ctx = WithLogFields(ctx, LogFields{ClientID: "c1", App: "crm", Capability: "crm.opportunity.win"})
	tid, _ := trace.TraceIDFromHex("0102030405060708090a0b0c0d0e0f10")
	sid, _ := trace.SpanIDFromHex("0102030405060708")
	ctx = trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled}))

	log.InfoContext(ctx, "你好", "k", "v")
	log.DebugContext(ctx, "不输出")
	lines := decodeLines(t, &buf)
	require.Len(t, lines, 1)
	m := lines[0]
	assert.Equal(t, "你好", m["msg"])
	assert.Equal(t, "INFO", m["level"])
	assert.NotEmpty(t, m["time"])
	assert.Equal(t, "inst-1", m["instance"])
	assert.Equal(t, "0102030405060708090a0b0c0d0e0f10", m["trace_id"])
	assert.Equal(t, "r1", m["request_id"])
	assert.Equal(t, "u1", m["user_id"])
	assert.Equal(t, "c1", m["client_id"])
	assert.Equal(t, "crm", m["app"])
	assert.Equal(t, "crm.opportunity.win", m["capability"])
	assert.Equal(t, "v", m["k"])

	assert.Equal(t, LogFields{RequestID: "r1", UserID: "u1", ClientID: "c1", App: "crm", Capability: "crm.opportunity.win"}, LogFieldsFrom(ctx))
}

func TestNewLogger_OmitsEmptyContextFields(t *testing.T) {
	var buf bytes.Buffer
	log, err := NewLogger(&buf, LogOptions{Level: "debug", Format: "json", Instance: "i"})
	require.NoError(t, err)
	log.With("a", 1).WithGroup("g").Debug("x", "b", 2)
	m := decodeLines(t, &buf)[0]
	assert.NotContains(t, m, "trace_id")
	assert.NotContains(t, m, "user_id")
	assert.Equal(t, float64(1), m["a"])
	assert.Equal(t, map[string]any{"b": float64(2)}, m["g"])
}

func TestNewLogger_TextAndErrors(t *testing.T) {
	var buf bytes.Buffer
	log, err := NewLogger(&buf, LogOptions{Level: "warn", Format: "text", Instance: "i"})
	require.NoError(t, err)
	log.Warn("w")
	assert.Contains(t, buf.String(), "msg=w")
	assert.Contains(t, buf.String(), "instance=i")

	_, err = NewLogger(&buf, LogOptions{Level: "info", Format: "xml"})
	assert.ErrorContains(t, err, "日志格式")
	_, err = NewLogger(&buf, LogOptions{Level: "x", Format: "json"})
	assert.Error(t, err)
}

func TestNewMetrics_AllSpecMetricsRegistered(t *testing.T) {
	reg := NewRegistry()
	m, err := NewMetrics(reg)
	require.NoError(t, err)
	assert.ElementsMatch(t, MetricNames, reg.Names())
	assert.Len(t, MetricNames, 25)
	// 第 15.7 节 Agent / 计费 / 沙箱指标（ADR-248）
	for _, n := range []string{"zeokeel_agent_tasks", "zeokeel_agent_turn_duration_seconds", "zeokeel_budget_rejections_total",
		"zeokeel_sandbox_runtimes_active", "zeokeel_sandbox_exec_duration_seconds", "zeokeel_sandbox_egress_bytes_total"} {
		assert.Contains(t, MetricNames, n)
	}
	m.AgentTasks.WithLabelValues("blocked").Set(1)
	m.AgentTurnDuration.WithLabelValues("done").Observe(1)
	m.BudgetRejections.WithLabelValues("org").Inc()
	m.SandboxRuntimesActive.WithLabelValues("running").Set(1)
	m.SandboxExecDuration.WithLabelValues("ok").Observe(1)
	m.SandboxEgressBytes.WithLabelValues("out").Add(10)
	assert.Contains(t, MetricNames, "zeokeel_audit_dropped_total")
	m.AuditDropped.Inc()
	assert.Contains(t, MetricNames, "zeokeel_migration_paused")
	m.MigrationPaused.WithLabelValues("crm").Set(1)

	_, err = NewMetrics(reg)
	assert.ErrorContains(t, err, "重复注册")
	_ = m
}

func TestRegistry_CounterGaugeHistogram(t *testing.T) {
	reg := NewRegistry()
	m, err := NewMetrics(reg)
	require.NoError(t, err)

	m.CapabilityCalls.WithLabelValues("crm", "create", "mcp", "ok").Inc()
	m.CapabilityCalls.WithLabelValues("crm", "create", "mcp", "ok").Add(2)
	m.CapabilityCalls.WithLabelValues("crm", "create", "mcp", "ok").Add(-5) // 计数器不能减少，忽略
	v, ok := reg.Value("zeokeel_capability_calls_total", "crm", "create", "mcp", "ok")
	assert.True(t, ok)
	assert.Equal(t, 3.0, v)

	g := m.JobsQueued.WithLabelValues("default")
	g.Set(5)
	g.Inc()
	g.Dec()
	g.Add(-2)
	v, _ = reg.Value("zeokeel_jobs_queued", "default")
	assert.Equal(t, 3.0, v)

	m.ConfirmationsPending.Set(2)
	v, _ = reg.Value("zeokeel_confirmations_pending")
	assert.Equal(t, 2.0, v)

	m.DBPoolWait.WithLabelValues("runtime").Observe(0.003)
	m.DBPoolWait.WithLabelValues("runtime").Observe(2)
	v, _ = reg.Value("zeokeel_db_pool_wait_seconds", "runtime")
	assert.Equal(t, 2.0, v, "直方图的 Value 为样本数")

	// 标签数量不符时不 panic，返回空操作。
	m.JobsQueued.WithLabelValues("a", "b").Set(1)
	_, ok = reg.Value("zeokeel_jobs_queued", "a", "b")
	assert.False(t, ok)
	_, ok = reg.Value("not_exist")
	assert.False(t, ok)
}

func TestMetricsHandler_TextFormat(t *testing.T) {
	reg := NewRegistry()
	m, err := NewMetrics(reg)
	require.NoError(t, err)
	m.ConfirmationsPending.Set(3)
	m.HTTPRequests.WithLabelValues("GET /x", "200").Inc()
	m.BackfillRemainingRows.WithLabelValues("crm", "a\"b\nc").Set(1)
	m.HTTPDuration.WithLabelValues("GET /x", "200").Observe(0.2)

	rec := httptest.NewRecorder()
	MetricsHandler(reg).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	assert.Equal(t, 200, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/plain; version=0.0.4")
	body := rec.Body.String()
	assert.Contains(t, body, "# TYPE zeokeel_confirmations_pending gauge\n")
	assert.Contains(t, body, "zeokeel_confirmations_pending 3\n")
	assert.Contains(t, body, "# TYPE zeokeel_http_requests_total counter\n")
	assert.Contains(t, body, `zeokeel_http_requests_total{route="GET /x",status="200"} 1`)
	assert.Contains(t, body, `zeokeel_backfill_remaining_rows{app="crm",object="a\"b\nc"} 1`)
	assert.Contains(t, body, "# TYPE zeokeel_http_request_duration_seconds histogram\n")
	assert.Contains(t, body, `zeokeel_http_request_duration_seconds_bucket{route="GET /x",status="200",le="0.1"} 0`)
	assert.Contains(t, body, `zeokeel_http_request_duration_seconds_bucket{route="GET /x",status="200",le="0.25"} 1`)
	assert.Contains(t, body, `zeokeel_http_request_duration_seconds_bucket{route="GET /x",status="200",le="+Inf"} 1`)
	assert.Contains(t, body, `zeokeel_http_request_duration_seconds_sum{route="GET /x",status="200"} 0.2`)
	assert.Contains(t, body, `zeokeel_http_request_duration_seconds_count{route="GET /x",status="200"} 1`)
	assert.Contains(t, body, "# HELP zeokeel_http_requests_total HTTP 请求数\n")
	assert.NotContains(t, body, "zeokeel_job_lag_seconds", "client_golang 不输出没有序列的指标族")
}

func TestRegistry_PrometheusDefaultCollectors(t *testing.T) {
	reg := NewRegistry()
	var pr *prometheus.Registry = reg.Prometheus()
	require.NotNil(t, pr)
	fams, err := pr.Gather()
	require.NoError(t, err)
	names := map[string]bool{}
	for _, f := range fams {
		names[f.GetName()] = true
	}
	assert.True(t, names["go_goroutines"], "默认注册 Go 运行时收集器")
	assert.True(t, names["process_start_time_seconds"], "默认注册进程收集器")
	assert.Empty(t, reg.Names(), "Names 只列出经 obs 注册的指标")
}

func TestRegistry_ExternalCollectorExposed(t *testing.T) {
	reg := NewRegistry()
	_, err := NewMetrics(reg)
	require.NoError(t, err)
	g := prometheus.NewGauge(prometheus.GaugeOpts{Name: "test_external_gauge", Help: "外部收集器"})
	require.NoError(t, reg.Prometheus().Register(g))
	g.Set(7)

	rec := httptest.NewRecorder()
	MetricsHandler(reg).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	assert.Contains(t, body, "test_external_gauge 7\n")
	assert.Contains(t, body, "# TYPE go_goroutines gauge\n")
	assert.Contains(t, body, "zeokeel_confirmations_pending 0\n")
}

func TestHTTPMiddleware_AccessLogAndMetrics(t *testing.T) {
	var buf bytes.Buffer
	log, err := NewLogger(&buf, LogOptions{Level: "info", Format: "json", Instance: "i"})
	require.NoError(t, err)
	reg := NewRegistry()
	m, err := NewMetrics(reg)
	require.NoError(t, err)

	mux := http.NewServeMux()
	var seenReqID string
	mux.HandleFunc("GET /api/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		seenReqID = LogFieldsFrom(r.Context()).RequestID
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("hello"))
	})
	h := HTTPMiddleware(log, m, mux)

	req := httptest.NewRequest(http.MethodGet, "/api/items/secret-123?token=abc", nil)
	req.Header.Set("X-Request-Id", "req-9")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, 201, rec.Code)
	assert.Equal(t, "req-9", seenReqID)
	assert.Equal(t, "req-9", rec.Header().Get("X-Request-Id"))

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nope", nil))
	assert.Equal(t, 404, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("X-Request-Id"), "未提供时生成请求 ID")

	lines := decodeLines(t, &buf)
	require.Len(t, lines, 2)
	a := lines[0]
	assert.Equal(t, "GET", a["method"])
	assert.Equal(t, "GET /api/items/{id}", a["route"], "记录路由模板而非原始路径")
	assert.Equal(t, float64(201), a["status"])
	assert.Equal(t, float64(5), a["bytes"])
	assert.Contains(t, a, "duration_ms")
	assert.Equal(t, "req-9", a["request_id"])
	assert.NotContains(t, buf.String(), "secret-123")
	assert.NotContains(t, buf.String(), "token=abc")
	assert.Equal(t, "unmatched", lines[1]["route"])

	v, _ := reg.Value("zeokeel_http_requests_total", "GET /api/items/{id}", "201")
	assert.Equal(t, 1.0, v)
	v, _ = reg.Value("zeokeel_http_requests_total", "unmatched", "404")
	assert.Equal(t, 1.0, v)
	v, _ = reg.Value("zeokeel_http_request_duration_seconds", "unmatched", "404")
	assert.Equal(t, 1.0, v)
}

func TestHTTPMiddleware_NilMetrics(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	h := HTTPMiddleware(log, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, 200, rec.Code)
}

func TestInitTracing_DisabledUsesNoop(t *testing.T) {
	shutdown, err := InitTracing(context.Background(), TracingOptions{}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	require.NoError(t, shutdown(context.Background()))
	_, isNoop := otel.GetTracerProvider().(noop.TracerProvider)
	assert.True(t, isNoop)
	assert.Contains(t, otel.GetTextMapPropagator().Fields(), "traceparent")
}

type fakeTP struct {
	noop.TracerProvider
	shut bool
}

func TestInitTracing_WithFactory(t *testing.T) {
	tp := &fakeTP{}
	var got TracingOptions
	opts := TracingOptions{Endpoint: "http://otel:4318", SampleRatio: 0.5, ServiceVersion: "1.0.0",
		Factory: func(ctx context.Context, o TracingOptions) (trace.TracerProvider, func(context.Context) error, error) {
			got = o
			return tp, func(context.Context) error { tp.shut = true; return nil }, nil
		}}
	shutdown, err := InitTracing(context.Background(), opts, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assert.Equal(t, "http://otel:4318", got.Endpoint)
	assert.Same(t, tp, otel.GetTracerProvider())
	require.NoError(t, shutdown(context.Background()))
	assert.True(t, tp.shut)

	opts.Factory = func(context.Context, TracingOptions) (trace.TracerProvider, func(context.Context) error, error) {
		return nil, nil, errors.New("boom")
	}
	_, err = InitTracing(context.Background(), opts, slog.New(slog.DiscardHandler))
	assert.ErrorContains(t, err, "初始化追踪")
}

func TestInitTracing_DefaultOTLPFactory(t *testing.T) {
	// 收集端：记录收到的 OTLP/HTTP 请求路径。
	got := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	shutdown, err := InitTracing(context.Background(), TracingOptions{Endpoint: srv.URL, SampleRatio: 1, ServiceVersion: "1.0.0"},
		slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	_, isNoop := otel.GetTracerProvider().(noop.TracerProvider)
	assert.False(t, isNoop, "配置了 otlp_endpoint 时使用 SDK 导出")
	_, span := otel.Tracer("test").Start(context.Background(), "op")
	span.End()
	require.NoError(t, shutdown(context.Background()), "关闭时刷新已结束的 span")
	select {
	case p := <-got:
		assert.Equal(t, "/v1/traces", p)
	default:
		t.Fatal("收集端未收到追踪")
	}
	otel.SetTracerProvider(noop.NewTracerProvider())
}

func TestNewOTLPProvider_BadEndpoint(t *testing.T) {
	_, _, err := NewOTLPProvider(context.Background(), TracingOptions{Endpoint: "://bad"})
	assert.Error(t, err)
}

// B15（ADR-365）：客户端取消请求导致的错误（context canceled）不按 ERROR / WARN 记录，降为 DEBUG。
func TestNewLogger_CanceledDowngradedToDebug(t *testing.T) {
	var buf bytes.Buffer
	log, err := NewLogger(&buf, LogOptions{Level: "info", Format: "json", Instance: "i"})
	require.NoError(t, err)
	canceled := fmt.Errorf("列出能力: %w", context.Canceled)
	log.Error("列出能力失败", "error", canceled)
	log.Warn("读取失败", "err", canceled)
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	log.ErrorContext(cctx, "请求已取消时的错误", "error", errors.New("pq: canceling statement"))
	assert.Empty(t, strings.TrimSpace(buf.String()), "info 级别下取消导致的错误不应输出")

	// 超时、普通错误照常按 ERROR 记录
	log.Error("查询超时", "error", fmt.Errorf("x: %w", context.DeadlineExceeded))
	log.Error("真正的错误", "error", errors.New("boom"))
	lines := decodeLines(t, &buf)
	require.Len(t, lines, 2)
	assert.Equal(t, "ERROR", lines[0]["level"])
	assert.Equal(t, "ERROR", lines[1]["level"])

	// debug 级别下仍能看到，级别为 DEBUG
	buf.Reset()
	dlog, err := NewLogger(&buf, LogOptions{Level: "debug", Format: "json", Instance: "i"})
	require.NoError(t, err)
	dlog.Error("列出能力失败", "error", canceled)
	lines = decodeLines(t, &buf)
	require.Len(t, lines, 1)
	assert.Equal(t, "DEBUG", lines[0]["level"])
	assert.Equal(t, "列出能力失败", lines[0]["msg"])
}

// ADR-467：未提供或不合法的入站 X-Request-Id 时生成 UUIDv7；访问日志、响应头与下游 ctx 是同一个 ID。
func TestHTTPMiddleware_RequestIDIsUUIDv7AndShared(t *testing.T) {
	var buf bytes.Buffer
	log, err := NewLogger(&buf, LogOptions{Level: "info", Format: "json", Instance: "i"})
	require.NoError(t, err)
	var seen string
	h := HTTPMiddleware(log, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = RequestIDFrom(r.Context())
	}))
	for _, in := range []string{"", "含 空格", strings.Repeat("a", 129), "a\x01b"} {
		buf.Reset()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if in != "" {
			req.Header.Set(RequestIDHeader, in)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		got := rec.Header().Get(RequestIDHeader)
		assert.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`, got, "入站 %q", in)
		assert.Equal(t, got, seen, "下游 ctx 与响应头一致")
		lines := decodeLines(t, &buf)
		require.Len(t, lines, 1)
		assert.Equal(t, got, lines[0]["request_id"], "访问日志与响应头一致")
	}
}

func TestValidRequestID(t *testing.T) {
	assert.True(t, ValidRequestID("req-9"))
	assert.True(t, ValidRequestID("01a2895a-9b12-7c6a-baf4-a21f99cf438f"))
	assert.False(t, ValidRequestID(""))
	assert.False(t, ValidRequestID("a b"))
	assert.False(t, ValidRequestID(strings.Repeat("x", 129)))
	assert.Equal(t, "", RequestIDFrom(context.Background()))
}

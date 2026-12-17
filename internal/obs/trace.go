package obs

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// TracerProviderFactory 根据配置创建 TracerProvider 及其关闭函数。
type TracerProviderFactory func(ctx context.Context, o TracingOptions) (trace.TracerProvider, func(context.Context) error, error)

// TracingOptions 是追踪配置（observability.otlp_endpoint / trace_sample_ratio）。
type TracingOptions struct {
	Endpoint       string  // 为空时不导出追踪
	SampleRatio    float64 // 0–1
	ServiceVersion string
	// Factory 创建导出到 Endpoint 的 TracerProvider；为空时使用 NewOTLPProvider。
	Factory TracerProviderFactory
}

// InitTracing 设置全局 TracerProvider 与 W3C TraceContext / Baggage 传播器，返回关闭函数。
// Endpoint 为空时使用 noop（关闭追踪）。
func InitTracing(ctx context.Context, o TracingOptions, log *slog.Logger) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	noopShutdown := func(context.Context) error { return nil }
	if o.Endpoint == "" {
		otel.SetTracerProvider(noop.NewTracerProvider())
		return noopShutdown, nil
	}
	factory := o.Factory
	if factory == nil {
		factory = NewOTLPProvider
	}
	tp, shutdown, err := factory(ctx, o)
	if err != nil {
		return nil, fmt.Errorf("初始化追踪: %w", err)
	}
	otel.SetTracerProvider(tp)
	if shutdown == nil {
		shutdown = noopShutdown
	}
	return shutdown, nil
}

// NewOTLPProvider 是默认工厂（第 2.2.4 节）：OTLP/HTTP（protobuf）导出到 Endpoint（如 http://otel:4318），
// 采样为 ParentBased(TraceIDRatioBased(SampleRatio))，批量发送；service.name = zeokeel。
func NewOTLPProvider(ctx context.Context, o TracingOptions) (trace.TracerProvider, func(context.Context) error, error) {
	u, err := url.Parse(o.Endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, nil, fmt.Errorf("otlp_endpoint 必须是 http(s):// 地址：%q", o.Endpoint)
	}
	opts := []otlptracehttp.Option{otlptracehttp.WithEndpointURL(strings.TrimRight(o.Endpoint, "/") + "/v1/traces")}
	exp, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		return nil, nil, fmt.Errorf("创建 OTLP 导出器: %w", err)
	}
	res := resource.NewWithAttributes(semconv.SchemaURL,
		semconv.ServiceName("zeokeel"), semconv.ServiceVersion(o.ServiceVersion))
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(o.SampleRatio))),
	)
	return tp, tp.Shutdown, nil
}

// Port of DSH packages/host/product-telemetry-otel/src/index.ts.
//
// Product analytics policy adapter for the shared Cordis OTel service.

package producttelemetryotel

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/telemetry/otel"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.productTelemetry`).
const ServiceName = "productTelemetry"

// Key resolves `ctx.productTelemetry`.
var Key = cordis.NewServiceKey[*ProductTelemetry](ServiceName)

// Name is the plugin name (DSH: the ProductTelemetry Service class).
const Name = "ProductTelemetry"

// ScopeName is the instrumentation scope of every record.
const ScopeName = "@deepseek-ai/dsh-host-product-telemetry-otel"

// Inject lists the required services (DSH `static inject`).
var Inject = []string{otel.ServiceName}

func positiveInteger() *schemastery.Schema {
	return schemastery.Number().Step(1).Min(1).Max(2_147_483_647)
}

// Config is the loader validation and defaults for application compositions:
// collector routing, application identity, and bounded in-memory batch
// settings.
var Config = schemastery.Object(
	// ZeoKeel product decision (PORTING §7): no default collector — DSH defaults to
	// https://dsh-otel-collector.deepseeksvc.com/v1/logs; nothing is sent unless
	// the user configures an endpoint.
	schemastery.Field("endpoint", schemastery.String().Default("")),
	schemastery.Field("channel", schemastery.String().Min(1).Default("dsh_otel_report")),
	schemastery.Field("serviceName", schemastery.String().Required()),
	schemastery.Field("serviceVersion", schemastery.String().Required()),
	schemastery.Field("compression", schemastery.Union("none", "gzip")),
	schemastery.Field("maxExportBatchSize", positiveInteger().Default(512)),
	schemastery.Field("maxQueueSize", positiveInteger().Default(2048)),
	schemastery.Field("scheduledDelayMillis", positiveInteger().Default(30000)),
	schemastery.Field("timeoutMillis", positiveInteger().Default(15000)),
	schemastery.Field("exportTimeoutMillis", positiveInteger().Default(20000)),
	schemastery.Field("shutdownTimeoutMillis", positiveInteger().Default(21000)),
)

// Options is the decoded Config.
type Options struct {
	// Endpoint is the full HTTP(S) logs URL; "" mounts a channel that sends
	// nothing (Go-only, PORTING §7).
	Endpoint string `json:"endpoint"`
	// Channel is the collector routing header (`x-channel`).
	Channel string `json:"channel"`
	// ServiceName is the resource service.name supplied by the application composition.
	ServiceName string `json:"serviceName"`
	// ServiceVersion is the resource service.version supplied by the application composition.
	ServiceVersion string `json:"serviceVersion"`
	// Compression is "none" | "gzip"; "" honors
	// OTEL_EXPORTER_OTLP_LOGS_COMPRESSION / OTEL_EXPORTER_OTLP_COMPRESSION.
	Compression string `json:"compression,omitempty"`
	// MaxExportBatchSize is the maximum records per export; must not exceed MaxQueueSize.
	MaxExportBatchSize int `json:"maxExportBatchSize"`
	// MaxQueueSize is the maximum queued records; new records are dropped when full.
	MaxQueueSize int `json:"maxQueueSize"`
	// ScheduledDelayMillis is the delay before exporting a partial batch.
	ScheduledDelayMillis int `json:"scheduledDelayMillis"`
	// TimeoutMillis is the exporter HTTP deadline, including transient-error retries.
	TimeoutMillis int `json:"timeoutMillis"`
	// ExportTimeoutMillis is the processor deadline for one batch export.
	ExportTimeoutMillis int `json:"exportTimeoutMillis"`
	// ShutdownTimeoutMillis is the drain deadline; expiry cancels pending
	// exports before disposal completes.
	ShutdownTimeoutMillis int `json:"shutdownTimeoutMillis"`
}

// ParseOptions validates config against Config and applies its defaults.
func ParseOptions(value cordis.Value) (Options, error) {
	return schemastery.Parse[Options](Config, value)
}

// validHeaderValue is Node `validateHeaderValue`: HTAB, visible ASCII, space
// and obs-text (0x80-0xFF) only.
func validHeaderValue(value string) bool {
	for _, r := range value {
		if r != '\t' && (r < 0x20 || r == 0x7f || r > 0xff) {
			return false
		}
	}
	return true
}

// validate is the DSH constructor's checks, in its order.
func validate(options Options) error {
	endpoint, err := url.Parse(options.Endpoint)
	if err != nil || endpoint.Scheme == "" || (endpoint.Opaque == "" && endpoint.Host == "" && (endpoint.Scheme == "http" || endpoint.Scheme == "https")) {
		return fmt.Errorf("product-telemetry-otel: endpoint must be a valid HTTP(S) URL")
	}
	if !validHeaderValue(options.Channel) {
		return fmt.Errorf("product-telemetry-otel: channel must be a valid HTTP header value")
	}
	if endpoint.Scheme != "http" && endpoint.Scheme != "https" {
		return fmt.Errorf("product-telemetry-otel: endpoint must use HTTP or HTTPS")
	}
	if options.MaxExportBatchSize > options.MaxQueueSize {
		return fmt.Errorf("product-telemetry-otel: maxExportBatchSize must not exceed maxQueueSize")
	}
	return nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-host-product-telemetry-otel`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate validates the configuration before exposing the service, creates
// the ordinary-event channel, and drains it when the owning fiber unloads.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	options, err := ParseOptions(value)
	if err != nil {
		return err
	}
	service, err := New(ctx, options)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// ProductTelemetry is the host analytics sender. Mounting alone sends
// nothing; the owning fiber drains it on unload.
type ProductTelemetry struct {
	reporter *otel.EventLogReporter
}

// New builds the service owned by ctx (DSH constructor): it validates
// options, creates the channel through `ctx.otel`, and registers the drain.
func New(ctx cordis.Context, options Options) (*ProductTelemetry, error) {
	if options.Endpoint == "" {
		// Go-only: an empty endpoint mounts a channel that sends nothing.
		return &ProductTelemetry{}, nil
	}
	if err := validate(options); err != nil {
		return nil, err
	}
	service, err := cordis.Require(ctx, otel.Key)
	if err != nil {
		return nil, err
	}
	logger := ctx.Logger()
	reporter, err := service.CreateEventReporter(otel.EventLogOptions{
		Exporter: otel.LogExporterOptions{
			URL: options.Endpoint, Headers: map[string]string{"x-channel": options.Channel},
			TimeoutMillis: options.TimeoutMillis, Compression: options.Compression,
		},
		ResourceAttributes: otel.Attributes{{Key: "service.name", Value: options.ServiceName}, {Key: "service.version", Value: options.ServiceVersion}},
		Scope:              otel.Scope{Name: ScopeName},
		Processor: otel.BatchLogRecordProcessorOptions{
			MaxExportBatchSize: options.MaxExportBatchSize, MaxQueueSize: options.MaxQueueSize,
			ScheduledDelayMillis: options.ScheduledDelayMillis, ExportTimeoutMillis: options.ExportTimeoutMillis,
		},
		OnFailure: func(message string, err error) {
			fields := map[string]any{}
			if err != nil {
				fields["error"] = err.Error()
			}
			logger.Warn(message, fields)
		},
	})
	if err != nil {
		return nil, err
	}
	if _, err := ctx.EffectAsyncLabeled("productTelemetry.shutdown", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			cancellation, cancel := context.WithCancelCause(context.Background())
			var once sync.Once
			timer := time.AfterFunc(time.Duration(options.ShutdownTimeoutMillis)*time.Millisecond, func() {
				once.Do(func() {
					logger.Warn("Product telemetry shutdown deadline exceeded; pending events may be lost", nil)
					cancel(errors.New("Product telemetry shutdown deadline exceeded"))
				})
			})
			defer timer.Stop()
			defer cancel(nil)
			return reporter.Shutdown(cancellation)
		}}
	}); err != nil {
		_ = reporter.Shutdown(nil)
		return nil, err
	}
	return &ProductTelemetry{reporter: reporter}, nil
}

// EmitRecord enqueues one selected product event without waiting for network
// delivery. Queue admission and shutdown completion are not collector or
// warehouse acknowledgements.
func (p *ProductTelemetry) EmitRecord(record otel.OTelEventRecord) {
	if p.reporter == nil {
		return
	}
	p.reporter.Emit(record)
}

// Emit is DSH `emit(record)` for a JSON-shaped record (`eventName`,
// `attributes`, `timestamp`, `body`, `severityNumber`), the shape
// packages/client/product-analytics hands over. Top-level attributes are
// ordered by key (a Go map has no insertion order).
func (p *ProductTelemetry) Emit(record map[string]any) error {
	converted := otel.OTelEventRecord{}
	converted.EventName, _ = record["eventName"].(string)
	converted.Body, _ = record["body"].(string)
	if timestamp, ok := number(record["timestamp"]); ok {
		converted.Timestamp = timestamp
	}
	if severity, ok := number(record["severityNumber"]); ok {
		converted.SeverityNumber = otel.SeverityNumber(severity)
	}
	switch attributes := record["attributes"].(type) {
	case otel.Attributes:
		converted.Attributes = attributes
	case map[string]any:
		keys := make([]string, 0, len(attributes))
		for key := range attributes {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			converted.Attributes = append(converted.Attributes, otel.Attribute{Key: key, Value: attributes[key]})
		}
	}
	p.EmitRecord(converted)
	return nil
}

func number(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case int32:
		return float64(v), true
	}
	return 0, false
}

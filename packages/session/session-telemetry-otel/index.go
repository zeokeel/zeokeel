// Port of DSH packages/session/session-telemetry-otel/src/index.ts: the
// OpenTelemetry Service Provider for the telemetry capability. It authorizes
// feedback-bounded capture and hands records to the Session-log reporter.
// This plugin owns resource identity, optional batch assembly, and an outer
// shutdown deadline; the reporter owns byte-bounded delivery.

package sessiontelemetryotel

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	anonymoususerid "github.com/zeokeel/zeokeel/packages/identity/anonymous-user-id"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	st "github.com/zeokeel/zeokeel/packages/session/session-telemetry"
	"github.com/zeokeel/zeokeel/packages/telemetry/otel"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// maxRequestBytes is the request ceiling the OTel channel enforces.
const maxRequestBytes = 4_000_000

// batchBodyEscapeFactor: two-way JSON escaping can double a batch body.
const batchBodyEscapeFactor = 2

// batchEnvelopeMarginBytes is the fixed OTLP envelope allowance.
const batchEnvelopeMarginBytes = 4_096

// maxTimerDelayMillis is Node's largest timer delay (a protocol limit).
const maxTimerDelayMillis = 2_147_483_647

// SessionTelemetryMode is the session-sharing policy selected by Config.mode.
type SessionTelemetryMode = string

// Modes (DSH nominal enum values).
const (
	ModeFeedbackOnly SessionTelemetryMode = "FEEDBACK_ONLY"
	ModeDisabled     SessionTelemetryMode = "DISABLED"
)

// DefaultTelemetryMode is the default session-sharing policy.
const DefaultTelemetryMode = ModeFeedbackOnly

// DefaultShutdownTimeoutMillis is the default outer allowance for the
// complete shutdown sequence.
const DefaultShutdownTimeoutMillis = 3_000

// DSHProductionCollectorURL is DSH's own production collector, the value the
// shipped base bundle configures. ZeoKeel never uploads to it (PORTING.md
// §7): it is treated like an unconfigured endpoint.
const DSHProductionCollectorURL = "https://dsh-otel-collector.deepseeksvc.com/v1/logs"

// ScopeName is the OTLP instrumentation scope of ledger records.
const ScopeName = PackageName

const (
	disabledFeedbackWarning  = "OpenTelemetry session upload is DISABLED; this feedback is not uploaded through OpenTelemetry"
	nonCanonicalEventWarning = "session telemetry ignored an event absent from the canonical session log"
)

// EventFeedbackCommitted is dsh-message-feedback's `feedback/committed`
// parallel event (not yet ported; consumed structurally). Args:
// [sessionpersistence.SessionInspection or *sessionpersistence.SessionInspection].
const EventFeedbackCommitted = "feedback/committed"

// Config is the DSH plugin configuration schema.
var Config = schemastery.Object(
	schemastery.Field("mode", schemastery.Union(ModeFeedbackOnly, ModeDisabled).Default(DefaultTelemetryMode)),
	schemastery.Field("exporter", schemastery.Any()),
	schemastery.Field("processor", schemastery.Any()),
	schemastery.Field("shutdownTimeoutMillis", schemastery.Number()),
	schemastery.Field("maxRequestBytes", schemastery.Number().Step(1).Min(1).Max(4_000_000)),
	schemastery.Field("recordFormat", schemastery.Union(RecordFormatPerEvent, RecordFormatPerBatch).Default(DefaultRecordFormat)),
	schemastery.Field("maxBatchEvents", schemastery.Number().Step(1).Min(1)),
	schemastery.Field("maxBatchBytes", schemastery.Number().Step(1).Min(1)),
	schemastery.Field("batchDelayMillis", schemastery.Number().Step(1).Min(1).Max(2_147_483_647)),
)

// PluginConfig is the decoded Config: sharing policy, SDK transport options,
// queue settings, and an overall shutdown bound.
type PluginConfig struct {
	// Mode defaults to FEEDBACK_ONLY.
	Mode string `json:"mode,omitempty"`
	// Exporter is the explicit HTTP transport settings (url, headers,
	// compression, timeoutMillis, concurrencyLimit, keepAlive, userAgent).
	Exporter map[string]any `json:"exporter,omitempty"`
	// Processor is the count, queue, cadence, and watchdog settings
	// (maxQueueSize, maxExportBatchSize, scheduledDelayMillis,
	// exportTimeoutMillis).
	Processor map[string]any `json:"processor,omitempty"`
	// ShutdownTimeoutMillis bounds the provider's complete shutdown path.
	ShutdownTimeoutMillis *float64 `json:"shutdownTimeoutMillis,omitempty"`
	// MaxRequestBytes is the uncompressed OTLP request byte limit.
	MaxRequestBytes *float64 `json:"maxRequestBytes,omitempty"`
	// RecordFormat is "per-event" (default) or "per-batch".
	RecordFormat string `json:"recordFormat,omitempty"`
	// MaxBatchEvents, MaxBatchBytes, BatchDelayMillis are per-batch limits.
	MaxBatchEvents   *float64 `json:"maxBatchEvents,omitempty"`
	MaxBatchBytes    *float64 `json:"maxBatchBytes,omitempty"`
	BatchDelayMillis *float64 `json:"batchDelayMillis,omitempty"`
}

// severities maps the Service Definition's vocabulary to OTel numbers.
var severities = map[st.SessionTelemetrySeverity]otel.SeverityNumber{
	st.SeverityInfo:  otel.SeverityInfo,
	st.SeverityWarn:  otel.SeverityWarn,
	st.SeverityError: otel.SeverityError,
}

// isFeedback: only this Session's explicit feedback authorizes replay; fork
// seeds do not.
func isFeedback(s *session.Session, event session.SessionEvent) bool {
	if session.SessionLogOffset(event.Seq) < s.InheritedEventCount() {
		return false
	}
	switch event.Type {
	case "feedback/record":
		return true
	case "feedback/message-put", "feedback/message-delete":
		object, ok := sf.AsObject(event.Data)
		if !ok {
			return false
		}
		id, ok := sf.AsString(object.At("sessionId"))
		return ok && id == string(s.ID())
	}
	return false
}

// formatVersionOf reads the generation from a ledger record's attributes;
// absence identifies generation 0.
func formatVersionOf(attributes st.Attributes) int {
	value, _ := attributes.Get("session.format_version")
	if number, ok := toFloat(value); ok {
		return int(number)
	}
	return 0
}

func toFloat(value any) (float64, bool) {
	switch number := value.(type) {
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	case float64:
		return number, true
	}
	return 0, false
}

// sessionDimensionsOf reads the Session-level facts a batch reports once.
func sessionDimensionsOf(attributes st.Attributes, item *SessionLogBatchItem) {
	if cwd, ok := attributes.Get("session.cwd"); ok {
		item.Cwd, _ = cwd.(string)
	}
	if parent, ok := attributes.Get("session.parent_id"); ok {
		item.ParentSessionID, _ = parent.(string)
	}
	if length, ok := attributes.Get("session.seed_length"); ok {
		if number, ok := toFloat(length); ok {
			seedLength := int(number)
			item.SeedLength = &seedLength
		}
	}
}

func resolveMode(mode string) (string, error) {
	if mode == "" {
		mode = DefaultTelemetryMode
	}
	switch mode {
	case ModeFeedbackOnly, ModeDisabled:
		return mode, nil
	}
	return "", unsupported("mode", mode)
}

func resolveRecordFormat(format string) (string, error) {
	if format == "" {
		format = DefaultRecordFormat
	}
	switch format {
	case RecordFormatPerEvent, RecordFormatPerBatch:
		return format, nil
	}
	return "", unsupported("record format", format)
}

func unsupported(what, value string) error {
	encoded, _ := json.Marshal(value)
	return fmt.Errorf("session-telemetry-otel: unsupported %s %s", what, encoded)
}

func safeInteger(value float64) bool {
	return value == math.Trunc(value) && math.Abs(value) <= 1<<53-1
}

func jsNumber(value float64) string { return sf.FormatNumber(value) }

// resolveBatchOptions validates the batch ceilings against each other and
// against the request ceiling: a batch that fits maxBatchBytes but not
// maxRequestBytes after escaping would be rejected whole.
func resolveBatchOptions(config PluginConfig) (SessionLogBatchOptions, error) {
	pick := func(value *float64, fallback float64) float64 {
		if value == nil {
			return fallback
		}
		return *value
	}
	maxBatchEvents := pick(config.MaxBatchEvents, DefaultMaxBatchEvents)
	maxBatchBytes := pick(config.MaxBatchBytes, DefaultMaxBatchBytes)
	batchDelayMillis := pick(config.BatchDelayMillis, DefaultBatchDelayMillis)
	if !safeInteger(maxBatchEvents) || maxBatchEvents < 1 {
		return SessionLogBatchOptions{}, fmt.Errorf("session-telemetry-otel: maxBatchEvents must be a positive integer, got %s", jsNumber(maxBatchEvents))
	}
	if !safeInteger(maxBatchBytes) || maxBatchBytes < 1 {
		return SessionLogBatchOptions{}, fmt.Errorf("session-telemetry-otel: maxBatchBytes must be a positive integer, got %s", jsNumber(maxBatchBytes))
	}
	if !safeInteger(batchDelayMillis) || batchDelayMillis < 1 || batchDelayMillis > maxTimerDelayMillis {
		return SessionLogBatchOptions{}, fmt.Errorf("session-telemetry-otel: batchDelayMillis must be a positive integer no greater than %d, got %s", maxTimerDelayMillis, jsNumber(batchDelayMillis))
	}
	requestBytes := pick(config.MaxRequestBytes, maxRequestBytes)
	if maxBatchBytes*batchBodyEscapeFactor+batchEnvelopeMarginBytes > requestBytes {
		return SessionLogBatchOptions{}, fmt.Errorf("session-telemetry-otel: maxBatchBytes %s cannot fit maxRequestBytes %s after JSON escaping (x%d plus %d B envelope); lower maxBatchBytes",
			jsNumber(maxBatchBytes), jsNumber(requestBytes), batchBodyEscapeFactor, batchEnvelopeMarginBytes)
	}
	return SessionLogBatchOptions{MaxBatchEvents: int(maxBatchEvents), MaxBatchBytes: int(maxBatchBytes), BatchDelayMillis: int(batchDelayMillis)}, nil
}

// sharingStatusFor maps the serialized mode onto the seam's vocabulary.
func sharingStatusFor(mode string) st.SessionTelemetrySharingStatus {
	if mode == ModeDisabled {
		return st.SharingDisabled
	}
	return st.SharingFeedbackOnly
}

// exporterOptions reads the explicit transport settings. DSH passes the
// object to the SDK verbatim; the Go channel takes the fields it supports
// (httpAgentOptions, a JS agent factory, has no YAML form and is ignored).
func exporterOptions(raw map[string]any, endpoint string) otel.LogExporterOptions {
	options := otel.LogExporterOptions{URL: endpoint}
	if headers, ok := raw["headers"].(map[string]any); ok {
		options.Headers = map[string]string{}
		for name, value := range headers {
			if text, ok := value.(string); ok {
				options.Headers[name] = text
			} else {
				options.Headers[name] = fmt.Sprint(value)
			}
		}
	}
	options.Compression, _ = raw["compression"].(string)
	if timeout, ok := toFloat(raw["timeoutMillis"]); ok {
		options.TimeoutMillis = int(timeout)
	}
	if limit, ok := toFloat(raw["concurrencyLimit"]); ok {
		options.ConcurrencyLimit = int(limit)
	}
	if keepAlive, ok := raw["keepAlive"].(bool); ok {
		options.KeepAlive = &keepAlive
	}
	options.UserAgent, _ = raw["userAgent"].(string)
	return options
}

// processorOptions reads the Session processor settings (nil = defaults; the
// reporter validates them).
func processorOptions(raw map[string]any) (*otel.SessionLogProcessorOptions, error) {
	if raw == nil {
		return nil, nil
	}
	options := &otel.SessionLogProcessorOptions{}
	for _, field := range []struct {
		key    string
		target **int
	}{
		{"maxQueueSize", &options.MaxQueueSize},
		{"maxExportBatchSize", &options.MaxExportBatchSize},
		{"scheduledDelayMillis", &options.ScheduledDelayMillis},
		{"exportTimeoutMillis", &options.ExportTimeoutMillis},
	} {
		value, present := raw[field.key]
		if !present || value == nil {
			continue
		}
		number, ok := toFloat(value)
		if !ok || !safeInteger(number) {
			return nil, fmt.Errorf("session-telemetry-otel: processor.%s must be an integer, got %v", field.key, value)
		}
		integer := int(number)
		*field.target = &integer
	}
	return options, nil
}

// endpointConfigured reports whether a collector endpoint was configured
// for ZeoKeel: an absent/empty url and DSH's own production collector are
// not (Go-only, PORTING.md §7).
func endpointConfigured(endpoint string) bool {
	return endpoint != "" && endpoint != DSHProductionCollectorURL
}

// OpenTelemetrySessionBackend is the `sessionTelemetry` backend the
// deployment loads. FEEDBACK_ONLY wires the Session-log reporter and an
// on-demand coordinator; DISABLED constructs no transport state and only
// warns when recorded feedback stays local. "per-batch" assembles contiguous
// delivery batches before the same byte-bounded channel.
type OpenTelemetrySessionBackend struct {
	sharing               st.SessionTelemetrySharingStatus
	provider              *otel.SessionLogReporter
	batcher               *SessionLogBatcher
	shutdownTimeoutMillis float64
}

// Sharing implements st.SessionTelemetryBackend.
func (b *OpenTelemetrySessionBackend) Sharing() st.SessionTelemetrySharingStatus { return b.sharing }

// Emit drops direct records: only a new canonical feedback submission can
// authorize capture through the private coordinator sink.
func (b *OpenTelemetrySessionBackend) Emit(*st.SessionTelemetryRecord) {}

// Shutdown drains queued HTTP requests until the deployment deadline. At the
// deadline queued records are abandoned and no further requests may start.
func (b *OpenTelemetrySessionBackend) Shutdown(context.Context) error {
	if b.provider == nil {
		return nil
	}
	if b.batcher != nil {
		b.batcher.Shutdown()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = b.provider.Shutdown()
	}()
	timer := time.NewTimer(time.Duration(b.shutdownTimeoutMillis * float64(time.Millisecond)))
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		b.provider.StopPending()
		return fmt.Errorf("session-telemetry-otel: provider shutdown exceeded %sms", jsNumber(b.shutdownTimeoutMillis))
	}
}

// backendSink is the private coordinator sink: Emit enqueues to the
// reporter (or batcher), Shutdown is the backend's.
type backendSink struct {
	emit     func(record *st.SessionTelemetryRecord)
	shutdown func(context.Context) error
}

func (s backendSink) Emit(record *st.SessionTelemetryRecord) { s.emit(record) }
func (s backendSink) Shutdown(c context.Context) error       { return s.shutdown(c) }

// NewOpenTelemetrySessionBackend builds the backend on ctx (DSH
// constructor), registering `ctx.sessionTelemetry`.
func NewOpenTelemetrySessionBackend(ctx cordis.Context, config PluginConfig) (*OpenTelemetrySessionBackend, error) {
	mode, err := resolveMode(config.Mode)
	if err != nil {
		return nil, err
	}
	recordFormat, err := resolveRecordFormat(config.RecordFormat)
	if err != nil {
		return nil, err
	}
	sessions, err := cordis.Require(ctx, session.Key)
	if err != nil {
		return nil, err
	}
	logger := ctx.Logger()
	backend := &OpenTelemetrySessionBackend{sharing: sharingStatusFor(mode), shutdownTimeoutMillis: DefaultShutdownTimeoutMillis}
	endpoint, _ := config.Exporter["url"].(string)
	if mode != ModeDisabled && !endpointConfigured(endpoint) {
		// Go-only: no collector configured for ZeoKeel — mount like DISABLED.
		backend.sharing = st.SharingDisabled
		mode = ModeDisabled
	}
	if _, err := st.ProvideBackend(ctx, backend); err != nil {
		return nil, err
	}
	if mode == ModeDisabled {
		if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
			if isFeedback(s, event) {
				logger.Warn(disabledFeedbackWarning, nil)
			}
		}); err != nil {
			return nil, err
		}
		return backend, nil
	}

	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme == "" {
		encoded, _ := json.Marshal(endpoint)
		return nil, fmt.Errorf("session-telemetry-otel: exporter.url is not a valid URL: %s", encoded)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("session-telemetry-otel: exporter.url must be http(s), got %s:", parsed.Scheme)
	}
	if value, present := config.Processor["maxExportBatchSize"]; present && value != nil {
		number, ok := toFloat(value)
		if !ok || number != math.Trunc(number) || number < 1 {
			return nil, fmt.Errorf("session-telemetry-otel: processor.maxExportBatchSize must be a positive integer, got %v", value)
		}
	}
	shutdownTimeoutMillis := float64(DefaultShutdownTimeoutMillis)
	if config.ShutdownTimeoutMillis != nil {
		shutdownTimeoutMillis = *config.ShutdownTimeoutMillis
	}
	if math.IsNaN(shutdownTimeoutMillis) || math.IsInf(shutdownTimeoutMillis, 0) || shutdownTimeoutMillis <= 0 || shutdownTimeoutMillis > maxTimerDelayMillis {
		return nil, fmt.Errorf("session-telemetry-otel: shutdownTimeoutMillis must be a positive finite number no greater than %d, got %s", maxTimerDelayMillis, jsNumber(shutdownTimeoutMillis))
	}
	backend.shutdownTimeoutMillis = shutdownTimeoutMillis
	var batchOptions *SessionLogBatchOptions
	if recordFormat == RecordFormatPerBatch {
		options, err := resolveBatchOptions(config)
		if err != nil {
			return nil, err
		}
		batchOptions = &options
	}
	processor, err := processorOptions(config.Processor)
	if err != nil {
		return nil, err
	}
	var requestBytes *int
	if config.MaxRequestBytes != nil {
		value := int(*config.MaxRequestBytes)
		requestBytes = &value
	}
	service, err := cordis.Require(ctx, otel.Key)
	if err != nil {
		return nil, err
	}
	reporter, err := service.CreateSessionLogReporter(otel.SessionLogOptions{
		Scope:           otel.Scope{Name: ScopeName, Version: PackageVersion},
		Exporter:        exporterOptions(config.Exporter, endpoint),
		Processor:       processor,
		MaxRequestBytes: requestBytes,
		ResourceAttributes: otel.Attributes{
			{Key: "service.name", Value: llm.AppIdentityDefault.Product},
			{Key: "service.version", Value: llm.AppIdentityDefault.Version},
			{Key: "user.id", Value: string(anonymoususerid.GetOrCreateAnonymousUserID(anonymoususerid.Options{}))},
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
	backend.provider = reporter
	warn := func(message string) { logger.Warn(message, nil) }
	if batchOptions != nil {
		backend.batcher = NewSessionLogBatcher(*batchOptions, func(batch otel.SessionLogBatch) {
			if err := reporter.ReportSessionLogBatch(batch); err != nil {
				warn("session telemetry batch report failed: " + err.Error())
			}
		}, warn)
	}
	batcher := backend.batcher
	enqueue := func(record *st.SessionTelemetryRecord) {
		if record.SourceEvent == nil {
			warn("Session log record withheld: redaction removed sourceEvent")
			return
		}
		event := record.SourceEvent.Envelope.With("data", record.Body)
		severity := severities[record.Severity]
		if batcher != nil {
			item := SessionLogBatchItem{
				SessionID:      record.SourceEvent.SessionID,
				FormatVersion:  formatVersionOf(record.Attributes),
				Event:          event,
				SeverityNumber: severity,
			}
			sessionDimensionsOf(record.Attributes, &item)
			batcher.Push(item)
			return
		}
		attributes := make(otel.Attributes, 0, len(record.Attributes))
		for _, attribute := range record.Attributes {
			attributes = append(attributes, otel.Attribute{Key: attribute.Key, Value: attribute.Value})
		}
		if err := reporter.ReportSessionLog(otel.SessionLogRecord{
			SessionID:      string(record.SourceEvent.SessionID),
			Event:          event,
			SeverityNumber: severity,
			Attributes:     attributes,
		}); err != nil {
			panic(err)
		}
	}
	coordinator, err := st.NewSessionTelemetryCoordinator(ctx, backendSink{emit: enqueue, shutdown: backend.Shutdown}, &st.SessionTelemetryCaptureOptions{
		Capture: st.CaptureOnDemand, IncludeHistory: true,
	})
	if err != nil {
		return nil, err
	}
	if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		if !isFeedback(s, event) {
			return
		}
		// Only the canonical appended event authorizes this exact prefix.
		if !canonical(s, event) {
			logger.Warn(nonCanonicalEventWarning, nil)
			return
		}
		seq := event.Seq
		coordinator.CaptureSession(s, &seq)
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.On(EventFeedbackCommitted, func(args []cordis.Value) cordis.EventResult {
		var inspection *sessionpersistence.SessionInspection
		if len(args) > 0 {
			switch value := args[0].(type) {
			case sessionpersistence.SessionInspection:
				inspection = &value
			case *sessionpersistence.SessionInspection:
				inspection = value
			}
		}
		if inspection == nil || len(inspection.Events) == 0 {
			return cordis.Continue()
		}
		committed := inspection.Events[len(inspection.Events)-1]
		restored, err := session.RestoreSession(inspection.Meta.ID, slices.Clone(inspection.Events), inspection.Meta,
			inspection.InheritedEventCount, session.SeedDetached, sessions.MessageProjections())
		if err != nil {
			warn("telemetry: capture step failed: " + err.Error())
			return cordis.Continue()
		}
		// RestoreSession appends a lifecycle marker this submission did not commit.
		if isFeedback(restored, committed) {
			seq := committed.Seq
			coordinator.CaptureSession(restored, &seq)
		}
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	if batcher != nil {
		// A finished turn is the Session's idle boundary; a disposal closes it.
		if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
			if event.Type == session.EventTurnEnd {
				batcher.FlushSession(s.ID())
			}
		}); err != nil {
			return nil, err
		}
		if _, err := session.OnDisposed(ctx, func(s *session.Session) { batcher.CloseSession(s.ID()) }); err != nil {
			return nil, err
		}
	}
	return backend, nil
}

// canonical reports whether event is the one stored at its seq (DSH
// `session.eventAt(event.seq) === event`; Go compares the envelope facts and
// payload).
func canonical(s *session.Session, event session.SessionEvent) bool {
	stored, ok := s.EventAt(event.Seq)
	return ok && stored.Type == event.Type && stored.Time == event.Time && sf.DeepEqual(stored.Data, event.Data)
}

// Plugin mounts OpenTelemetrySessionBackend (DSH default export;
// inject ['sessions', 'otel']).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// Inject implements the Cordis inject declaration.
func (*Plugin) Inject() []string { return []string{session.ServiceName, otel.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config PluginConfig
	if value != nil {
		if err := schemastery.Decode(value, &config); err != nil {
			return err
		}
	}
	_, err := NewOpenTelemetrySessionBackend(ctx, config)
	return err
}

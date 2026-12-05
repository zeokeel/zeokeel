// Port of DSH packages/telemetry/otel/src/session-log.ts.
//
// Session-log records in an independent byte-bounded OTLP queue.

package otel

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// SessionLogMaxRequestBytes is the collector request ceiling in uncompressed
// UTF-8 bytes, including the OTLP envelope (SESSION_LOG_MAX_REQUEST_BYTES).
const SessionLogMaxRequestBytes = 4_000_000

const maxProcessorSetting = 2_147_483_647

// SessionLogRecord is one canonical event with its separately owned Session
// identity and redacted payload.
type SessionLogRecord struct {
	SessionID string
	// Event is the complete envelope (any value marshaling to the event JSON
	// object); its `time` member is the record timestamp.
	Event any
	// Attributes is additional capture metadata; sessionId and content are
	// always assigned by the reporter.
	Attributes Attributes
	// SeverityNumber defaults to INFO when zero.
	SeverityNumber SeverityNumber
}

// SessionLogProcessorOptions are the byte/count batching fields the Session
// processor implements; nil fields use the defaults (2048, 512, 1000 ms,
// 30000 ms).
type SessionLogProcessorOptions struct {
	MaxQueueSize         *int
	MaxExportBatchSize   *int
	ScheduledDelayMillis *int
	ExportTimeoutMillis  *int
}

// SessionLogOptions are the Session-log transport and queue settings.
type SessionLogOptions struct {
	Exporter  LogExporterOptions
	Processor *SessionLogProcessorOptions
	// MaxRequestBytes may lower, but never exceed, SessionLogMaxRequestBytes.
	MaxRequestBytes    *int
	Scope              Scope
	ResourceAttributes Attributes
	// OnFailure reports rejected records and network failures without their
	// content; err may be nil.
	OnFailure func(message string, err error)
}

// ResolveSessionLogLimits validates byte and queue settings before a
// pipeline is constructed and returns the resolved request limit.
func ResolveSessionLogLimits(maxRequestBytes *int, processor *SessionLogProcessorOptions) (int, error) {
	limit := SessionLogMaxRequestBytes
	if maxRequestBytes != nil {
		limit = *maxRequestBytes
	}
	if limit < 1 || limit > SessionLogMaxRequestBytes {
		return 0, fmt.Errorf("session log maxRequestBytes must be an integer between 1 and %d", SessionLogMaxRequestBytes)
	}
	if processor != nil {
		for _, field := range []struct {
			key   string
			value *int
		}{
			{"maxQueueSize", processor.MaxQueueSize},
			{"maxExportBatchSize", processor.MaxExportBatchSize},
			{"scheduledDelayMillis", processor.ScheduledDelayMillis},
			{"exportTimeoutMillis", processor.ExportTimeoutMillis},
		} {
			if field.value != nil && (*field.value < 1 || *field.value > maxProcessorSetting) {
				return 0, fmt.Errorf("session log processor.%s must be a positive integer no greater than 2147483647", field.key)
			}
		}
	}
	queue := optionOr(processor, func(p *SessionLogProcessorOptions) *int { return p.MaxQueueSize }, 2048)
	batch := optionOr(processor, func(p *SessionLogProcessorOptions) *int { return p.MaxExportBatchSize }, 512)
	if batch > queue {
		return 0, errors.New("session log maxExportBatchSize must not exceed maxQueueSize")
	}
	return limit, nil
}

func optionOr(processor *SessionLogProcessorOptions, pick func(*SessionLogProcessorOptions) *int, fallback int) int {
	if processor == nil {
		return fallback
	}
	if value := pick(processor); value != nil {
		return *value
	}
	return fallback
}

type sessionLogConfig struct {
	maxQueueSize         int
	maxExportBatchSize   int
	scheduledDelayMillis int
	exportTimeoutMillis  int
}

type queuedRecord struct {
	record *LogRecord
	bytes  int
}

// sessionLogProcessor is byte/count batching with one transport request in
// flight, including after a watchdog warning.
type sessionLogProcessor struct {
	exporter LogRecordExporter
	limit    int
	config   sessionLogConfig
	warn     func(string, error)

	mu       sync.Mutex
	queue    []queuedRecord
	bytes    int
	timer    *time.Timer
	active   chan struct{}
	stopped  bool
	shutOnce sync.Once
}

var closedChan = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

func (p *sessionLogProcessor) onEmit(record *LogRecord) {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	if len(p.queue) >= p.config.maxQueueSize {
		p.mu.Unlock()
		p.warn("Session log queue is full; record rejected", nil)
		return
	}
	p.mu.Unlock()
	data, err := serializeSafely([]*LogRecord{record})
	if err == nil && data == nil {
		err = errors.New("Session log serialization produced no request")
	}
	if err != nil {
		p.warn("Session log serialization failed; record rejected", err)
		return
	}
	bytes := len(data)
	if bytes > p.limit {
		p.warn("Session log record rejected; content was not truncated", fmt.Errorf("Session log record exceeds maxRequestBytes: %d > %d", bytes, p.limit))
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	p.queue = append(p.queue, queuedRecord{record: record, bytes: bytes})
	p.bytes += bytes
	if p.active != nil {
		return
	}
	if len(p.queue) >= p.config.maxExportBatchSize || p.bytes >= p.limit {
		p.forceFlushLocked()
	} else if p.timer == nil {
		p.timer = time.AfterFunc(time.Duration(p.config.scheduledDelayMillis)*time.Millisecond, func() { p.forceFlush() })
	}
}

// serializeSafely contains serializer panics as failures.
func serializeSafely(records []*LogRecord) (data []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	return serializeRequest(records)
}

func (p *sessionLogProcessor) forceFlush() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.forceFlushLocked()
}

func (p *sessionLogProcessor) forceFlushLocked() <-chan struct{} {
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	if p.active != nil {
		return p.active
	}
	if len(p.queue) == 0 {
		return closedChan
	}
	done := make(chan struct{})
	p.active = done
	go p.drain(done)
	return done
}

func (p *sessionLogProcessor) drain(done chan struct{}) {
	for {
		p.mu.Lock()
		if p.stopped || len(p.queue) == 0 {
			p.active = nil
			p.mu.Unlock()
			close(done)
			return
		}
		bytes, count := 0, 0
		for _, entry := range p.queue {
			if count == p.config.maxExportBatchSize || bytes+entry.bytes > p.limit {
				break
			}
			bytes += entry.bytes
			count++
		}
		// Each measured record includes its resource/scope envelope. The shared
		// envelope in this provider's multi-record request cannot exceed their sum.
		records := make([]*LogRecord, count)
		for i := range count {
			records[i] = p.queue[i].record
		}
		p.queue = p.queue[count:]
		p.bytes -= bytes
		p.mu.Unlock()
		p.send(records)
		// The export callback precedes removal from the SDK concurrency queue.
		_ = p.exporter.ForceFlush()
	}
}

func (p *sessionLogProcessor) send(records []*LogRecord) {
	result := make(chan error, 1)
	var once sync.Once
	finish := func(err error) { once.Do(func() { result <- err }) }
	watchdog := time.AfterFunc(time.Duration(p.config.exportTimeoutMillis)*time.Millisecond, func() {
		p.warn("Session log request exceeded exportTimeoutMillis; waiting for transport settlement", nil)
	})
	func() {
		defer func() {
			if r := recover(); r != nil {
				if err, ok := r.(error); ok {
					finish(err)
				} else {
					finish(fmt.Errorf("%v", r))
				}
			}
		}()
		p.exporter.Export(records, func(r ExportResult) {
			if r.Code == ExportSuccess {
				finish(nil)
				return
			}
			if r.Error != nil {
				finish(r.Error)
			} else {
				finish(errors.New("Session log HTTP export failed"))
			}
		})
	}()
	err := <-result
	watchdog.Stop()
	if err != nil {
		p.warn("Session log export failed", err)
	}
}

func (p *sessionLogProcessor) stopPending() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopped = true
	p.queue = nil
	p.bytes = 0
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
}

func (p *sessionLogProcessor) shutdown() {
	p.shutOnce.Do(func() {
		<-p.forceFlush()
		_ = p.exporter.Shutdown()
	})
}

// SessionLogReporter owns feedback-authorized Session logs; no product-event
// provider or queue is mounted.
type SessionLogReporter struct {
	processor *sessionLogProcessor
	resource  *resource
	scope     Scope

	mu   sync.Mutex
	shut bool
}

// NewSessionLogReporter validates the limits and builds the channel.
func NewSessionLogReporter(options SessionLogOptions) (*SessionLogReporter, error) {
	limit, err := ResolveSessionLogLimits(options.MaxRequestBytes, options.Processor)
	if err != nil {
		return nil, err
	}
	warn := options.OnFailure
	if warn == nil {
		warn = func(string, error) {}
	}
	pick := func(f func(*SessionLogProcessorOptions) *int, fallback int) int {
		return optionOr(options.Processor, f, fallback)
	}
	return &SessionLogReporter{
		processor: &sessionLogProcessor{
			exporter: createLogExporter(options.Exporter),
			limit:    limit,
			config: sessionLogConfig{
				maxQueueSize:         pick(func(p *SessionLogProcessorOptions) *int { return p.MaxQueueSize }, 2048),
				maxExportBatchSize:   pick(func(p *SessionLogProcessorOptions) *int { return p.MaxExportBatchSize }, 512),
				scheduledDelayMillis: pick(func(p *SessionLogProcessorOptions) *int { return p.ScheduledDelayMillis }, 1000),
				exportTimeoutMillis:  pick(func(p *SessionLogProcessorOptions) *int { return p.ExportTimeoutMillis }, 30000),
			},
			warn: warn,
		},
		resource: &resource{attributes: options.ResourceAttributes},
		scope:    options.Scope,
	}, nil
}

func (r *SessionLogReporter) emit(record *LogRecord) {
	r.mu.Lock()
	shut := r.shut
	r.mu.Unlock()
	if shut {
		return
	}
	record.resource = r.resource
	record.scope = r.scope
	r.processor.onEmit(record)
}

// eventTime reads the `time` member (Unix ms) of one event's JSON text.
func eventTime(text []byte) float64 {
	var probe struct {
		Time float64 `json:"time"`
	}
	_ = json.Unmarshal(text, &probe)
	return probe.Time
}

// ReportSessionLog enqueues one complete event without acknowledging network
// delivery. It fails only when the event cannot be serialized.
func (r *SessionLogReporter) ReportSessionLog(record SessionLogRecord) error {
	content, err := marshalJSON(record.Event)
	if err != nil {
		return err
	}
	severity := record.SeverityNumber
	if severity == 0 {
		severity = SeverityInfo
	}
	timestamp := msToNanos(eventTime(content))
	r.emit(&LogRecord{
		EventName:        "session-log",
		Body:             "session-log",
		TimeUnixNano:     timestamp,
		ObservedUnixNano: timestamp,
		SeverityNumber:   severity,
		SeverityText:     severity.String(),
		Attributes:       record.Attributes.with("sessionId", record.SessionID).with("content", string(content)),
	})
	return nil
}

// ReportSessionLogBatch enqueues one complete delivery batch as a single
// record: the body carries the canonical events JSON; the attributes identify
// the covered cursor range and its idempotency key.
func (r *SessionLogReporter) ReportSessionLogBatch(batch SessionLogBatch) error {
	if len(batch.Events) == 0 {
		return errors.New("Session log batch must carry at least one event")
	}
	events := make([]string, len(batch.Events))
	for i, event := range batch.Events {
		text, err := marshalJSON(event)
		if err != nil {
			return err
		}
		events[i] = string(text)
	}
	// The record timestamp is the batch's newest event time.
	timestamp := msToNanos(eventTime([]byte(events[len(events)-1])))
	severity := batch.SeverityNumber
	if severity == 0 {
		severity = SeverityInfo
	}
	attributes := Attributes{
		{"session.id", batch.SessionID},
		{"session.format_version", batch.FormatVersion},
	}
	if batch.Cwd != "" {
		attributes = append(attributes, Attribute{"session.cwd", batch.Cwd})
	}
	if batch.ParentSessionID != "" {
		attributes = append(attributes, Attribute{"session.parent_id", batch.ParentSessionID})
	}
	if batch.SeedLength != nil {
		attributes = append(attributes, Attribute{"session.seed_length", *batch.SeedLength})
	}
	attributes = append(attributes,
		Attribute{"delivery.batch_id", batch.BatchID},
		Attribute{"delivery.after_seq", batch.AfterSeq},
		Attribute{"delivery.through_seq", batch.ThroughSeq},
		Attribute{"delivery.event_count", len(batch.Events)},
		Attribute{"delivery.purpose", batch.Purpose},
	)
	r.emit(&LogRecord{
		EventName:        "session-log",
		Body:             `{"events":[` + strings.Join(events, ",") + `]}`,
		TimeUnixNano:     timestamp,
		ObservedUnixNano: timestamp,
		SeverityNumber:   severity,
		SeverityText:     severity.String(),
		Attributes:       attributes,
	})
	return nil
}

// StopPending stops queued requests after the owning backend's shutdown
// deadline; an active transport may still settle.
func (r *SessionLogReporter) StopPending() { r.processor.stopPending() }

// Shutdown drains queued requests and releases the transport. Records
// reported afterwards are dropped.
func (r *SessionLogReporter) Shutdown() error {
	r.mu.Lock()
	r.shut = true
	r.mu.Unlock()
	r.processor.shutdown()
	return nil
}

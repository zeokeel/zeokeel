// Port of DSH packages/telemetry/otel/src/event-log.ts.
//
// Ordinary event batching (SDK BatchLogRecordProcessor semantics) over a
// cancellable HTTP transport.

package otel

import (
	"context"
	"sync"
	"time"
)

// OTelEventRecord is one set of explicitly selected analytics fields.
type OTelEventRecord struct {
	// EventName is the product/DA-owned event name.
	EventName string
	// Body is a human-readable summary; never a prompt, response,
	// credential, or file contents.
	Body string
	// Timestamp is the occurrence time in Unix milliseconds.
	Timestamp float64
	// SeverityNumber defaults to INFO when zero.
	SeverityNumber SeverityNumber
	// Attributes are caller-selected business fields; values are scalars or
	// Attributes of scalars.
	Attributes Attributes
}

// BatchLogRecordProcessorOptions are the SDK count-batching settings; zero
// fields use the SDK defaults (2048, 512, 1000 ms, 30000 ms).
type BatchLogRecordProcessorOptions struct {
	MaxExportBatchSize   int
	MaxQueueSize         int
	ScheduledDelayMillis int
	ExportTimeoutMillis  int
}

// EventLogOptions are the ordinary-event transport, resource, scope, and
// count-batching options.
type EventLogOptions struct {
	Exporter           LogExporterOptions
	ResourceAttributes Attributes
	Scope              Scope
	Processor          BatchLogRecordProcessorOptions
	OnFailure          func(message string, err error)
}

// EventLogReporter is one caller-owned ordinary-event queue, independent of
// every Session-log queue.
type EventLogReporter struct {
	exporter  LogRecordExporter
	processor *batchProcessor
	resource  *resource
	scope     Scope
	cancel    context.CancelFunc

	mu   sync.Mutex
	shut bool
}

// NewEventLogReporter builds a channel; no request is made until a record is
// emitted.
func NewEventLogReporter(options EventLogOptions) (*EventLogReporter, error) {
	ctx, cancel := context.WithCancel(context.Background())
	exporter := createEventLogExporter(options.Exporter, ctx)
	onFailure := options.OnFailure
	if onFailure == nil {
		onFailure = func(string, error) {}
	}
	wrapped := &failureReportingExporter{LogRecordExporter: exporter, onFailure: onFailure}
	return &EventLogReporter{
		exporter:  exporter,
		processor: newBatchProcessor(wrapped, options.Processor),
		resource:  &resource{attributes: options.ResourceAttributes},
		scope:     options.Scope,
		cancel:    cancel,
	}, nil
}

// Emit enqueues caller-selected analytics fields without acknowledging
// delivery.
func (r *EventLogReporter) Emit(record OTelEventRecord) {
	r.mu.Lock()
	shut := r.shut
	r.mu.Unlock()
	if shut {
		return
	}
	severity := record.SeverityNumber
	if severity == 0 {
		severity = SeverityInfo
	}
	r.processor.onEmit(&LogRecord{
		EventName:        record.EventName,
		Body:             record.Body,
		TimeUnixNano:     msToNanos(record.Timestamp),
		ObservedUnixNano: time.Now().UnixNano(),
		SeverityNumber:   severity,
		SeverityText:     severity.String(),
		Attributes:       record.Attributes,
		resource:         r.resource,
		scope:            r.scope,
	})
}

// Shutdown drains the queue and releases its transport. When ctx is done
// (DSH: the signal aborts), remaining exports and retry waits are cancelled.
func (r *EventLogReporter) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	stop := context.AfterFunc(ctx, r.cancel)
	defer stop()
	r.mu.Lock()
	r.shut = true
	r.mu.Unlock()
	r.processor.shutdown()
	return r.exporter.Shutdown()
}

// failureReportingExporter reports failed exports to the channel diagnostic.
type failureReportingExporter struct {
	LogRecordExporter
	onFailure func(string, error)
}

func (e *failureReportingExporter) Export(records []*LogRecord, done func(ExportResult)) {
	e.LogRecordExporter.Export(records, func(result ExportResult) {
		if result.Code != ExportSuccess {
			e.onFailure("Product telemetry export failed", result.Error)
		}
		done(result)
	})
}

// batchProcessor is the SDK BatchLogRecordProcessor.
type batchProcessor struct {
	exporter LogRecordExporter
	config   BatchLogRecordProcessorOptions

	mu        sync.Mutex
	queue     []*LogRecord
	timer     *time.Timer
	exporting bool
	stopped   bool
	shutOnce  sync.Once
}

func newBatchProcessor(exporter LogRecordExporter, config BatchLogRecordProcessorOptions) *batchProcessor {
	if config.MaxExportBatchSize <= 0 {
		config.MaxExportBatchSize = 512
	}
	if config.MaxQueueSize <= 0 {
		config.MaxQueueSize = 2048
	}
	if config.ScheduledDelayMillis <= 0 {
		config.ScheduledDelayMillis = 1000
	}
	if config.ExportTimeoutMillis <= 0 {
		config.ExportTimeoutMillis = 30000
	}
	if config.MaxExportBatchSize > config.MaxQueueSize {
		config.MaxExportBatchSize = config.MaxQueueSize
	}
	return &batchProcessor{exporter: exporter, config: config}
}

func (p *batchProcessor) onEmit(record *LogRecord) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped || len(p.queue) >= p.config.MaxQueueSize {
		return
	}
	p.queue = append(p.queue, record)
	p.maybeStartTimerLocked()
}

func (p *batchProcessor) maybeStartTimerLocked() {
	if p.exporting {
		return
	}
	if len(p.queue) >= p.config.MaxExportBatchSize {
		p.exporting = true
		go p.timedFlush()
		return
	}
	if p.timer == nil {
		p.timer = time.AfterFunc(time.Duration(p.config.ScheduledDelayMillis)*time.Millisecond, func() {
			p.mu.Lock()
			if p.exporting {
				p.mu.Unlock()
				return
			}
			p.exporting = true
			p.mu.Unlock()
			p.timedFlush()
		})
	}
}

func (p *batchProcessor) timedFlush() {
	p.flushOneBatch()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exporting = false
	if len(p.queue) > 0 && !p.stopped {
		p.clearTimerLocked()
		p.maybeStartTimerLocked()
	}
}

func (p *batchProcessor) clearTimerLocked() {
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
}

// flushOneBatch exports one batch, waiting at most exportTimeoutMillis.
func (p *batchProcessor) flushOneBatch() {
	p.mu.Lock()
	p.clearTimerLocked()
	if len(p.queue) == 0 {
		p.mu.Unlock()
		return
	}
	count := min(len(p.queue), p.config.MaxExportBatchSize)
	batch := append([]*LogRecord(nil), p.queue[:count]...)
	p.queue = p.queue[count:]
	p.mu.Unlock()
	done := make(chan struct{})
	var once sync.Once
	func() {
		defer func() {
			if recover() != nil {
				once.Do(func() { close(done) })
			}
		}()
		p.exporter.Export(batch, func(ExportResult) { once.Do(func() { close(done) }) })
	}()
	timer := time.NewTimer(time.Duration(p.config.ExportTimeoutMillis) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// flushAll exports every queued batch concurrently (SDK _flushAll).
func (p *batchProcessor) flushAll() {
	p.mu.Lock()
	count := (len(p.queue) + p.config.MaxExportBatchSize - 1) / p.config.MaxExportBatchSize
	p.mu.Unlock()
	var wg sync.WaitGroup
	for range count {
		wg.Go(p.flushOneBatch)
	}
	wg.Wait()
}

func (p *batchProcessor) shutdown() {
	p.shutOnce.Do(func() {
		p.flushAll()
		p.mu.Lock()
		p.stopped = true
		p.clearTimerLocked()
		p.mu.Unlock()
		_ = p.exporter.Shutdown()
	})
}

// Port of DSH packages/telemetry/otel/tests/session-log.spec.ts.

package otel

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

const testScopeVersion = "0.2.3-alpha.3"

func sessionRecord(text string, seq int) SessionLogRecord {
	event := map[string]any{
		"type": "user/message", "seq": seq, "time": 1_800_000_000_000, "surfaceOp": "append",
		"data": map[string]any{
			"content": []any{map[string]any{"type": "text", "text": text}},
			"nested":  map[string]any{"items": []any{nil, true, false, 0, 1.5, map[string]any{"text": text}}},
		},
	}
	return SessionLogRecord{SessionID: "synthetic-session", Event: event}
}

func eventJSON(t *testing.T, record SessionLogRecord) string {
	t.Helper()
	text, err := marshalJSON(record.Event)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func contents(captures []capture) []string {
	var out []string
	for _, cp := range captures {
		for _, record := range logs(cp) {
			out = append(out, attribute(record, "content")["stringValue"].(string))
		}
	}
	return out
}

func sessionReporter(t *testing.T, endpoint string, mutate func(*SessionLogOptions)) (*SessionLogReporter, *failures) {
	t.Helper()
	f := &failures{}
	options := SessionLogOptions{
		Scope:              Scope{Name: "@deepseek-ai/dsh-session-telemetry-otel", Version: testScopeVersion},
		Exporter:           LogExporterOptions{URL: endpoint, TimeoutMillis: 1000},
		ResourceAttributes: Attributes{{"service.name", "session-test"}},
		Processor:          &SessionLogProcessorOptions{ScheduledDelayMillis: ptr(60000)},
		OnFailure:          f.record,
	}
	if mutate != nil {
		mutate(&options)
	}
	sender, err := NewSessionLogReporter(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sender.Shutdown() })
	return sender, f
}

func TestSessionPreservesFullNestedEventsAndScope(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer%20unrelated")
	c := newCollector(t)
	sender, _ := sessionReporter(t, c.endpoint, nil)
	record := sessionRecord("中文\n\"quote\"\\path 😀 <&>", 0)
	_ = sender.ReportSessionLog(record)
	_ = sender.Shutdown()
	got := contents(c.all())
	if len(got) != 1 {
		t.Fatalf("%v", got)
	}
	jsonEqual(t, got[0], eventJSON(t, record))
	cp := c.all()[0]
	if logs(cp)[0]["eventName"] != "session-log" || cp.headers.Get("Authorization") != "" || cp.headers.Get("x-channel") != "" {
		t.Fatalf("%v %v", logs(cp)[0], cp.headers)
	}
	scope := cp.body.ResourceLogs[0].ScopeLogs[0].Scope
	if scope["name"] != "@deepseek-ai/dsh-session-telemetry-otel" || scope["version"] != testScopeVersion {
		t.Fatalf("%v", scope)
	}
}

func TestSessionBoundsRequests(t *testing.T) {
	for _, compression := range []string{"gzip", "none"} {
		t.Run(compression, func(t *testing.T) {
			c := newCollector(t)
			sender, f := sessionReporter(t, c.endpoint, func(o *SessionLogOptions) {
				o.Exporter = LogExporterOptions{URL: c.endpoint, Compression: compression, ConcurrencyLimit: 1}
			})
			var records []SessionLogRecord
			for seq := range 3 {
				records = append(records, sessionRecord(strings.Repeat("中\"\\", 100000), seq))
			}
			for _, record := range records {
				_ = sender.ReportSessionLog(record)
			}
			_ = sender.Shutdown()
			captures := c.all()
			if len(captures) < 2 {
				t.Fatalf("captures %d", len(captures))
			}
			for _, cp := range captures {
				if cp.bytes > SessionLogMaxRequestBytes {
					t.Fatalf("bytes %d", cp.bytes)
				}
			}
			got := contents(captures)
			for i, record := range records {
				if got[i] != eventJSON(t, record) {
					t.Fatalf("content %d differs", i)
				}
			}
			if len(f.list()) != 0 {
				t.Fatal(f.list())
			}
		})
	}
}

func TestSessionAdmitsExactRequestAndDiagnosesOversizedOnce(t *testing.T) {
	c := newCollector(t)
	record := sessionRecord("边界\"\\", 0)
	baseline, _ := sessionReporter(t, c.endpoint, nil)
	_ = baseline.ReportSessionLog(record)
	_ = baseline.Shutdown()
	limit := c.all()[0].bytes
	exact, _ := sessionReporter(t, c.endpoint, func(o *SessionLogOptions) { o.MaxRequestBytes = ptr(limit) })
	_ = exact.ReportSessionLog(record)
	_ = exact.Shutdown()
	small, f := sessionReporter(t, c.endpoint, func(o *SessionLogOptions) { o.MaxRequestBytes = ptr(limit - 1) })
	_ = small.ReportSessionLog(record)
	_ = small.Shutdown()
	captures := c.all()
	if len(captures) != 2 || captures[1].bytes != limit {
		t.Fatalf("%d", len(captures))
	}
	calls := f.list()
	if len(calls) != 1 || calls[0].message != "Session log record rejected; content was not truncated" || calls[0].err == nil {
		t.Fatalf("%v", calls)
	}
}

func TestSessionContinuesAfterOversizedAndFailedRequest(t *testing.T) {
	c := newCollector(t, 400, 200)
	sender, f := sessionReporter(t, c.endpoint, func(o *SessionLogOptions) { o.MaxRequestBytes = ptr(1300) })
	records := []SessionLogRecord{
		sessionRecord(strings.Repeat("first", 25), 0),
		sessionRecord(strings.Repeat("x", 4000000), 1),
		sessionRecord(strings.Repeat("last", 25), 2),
	}
	for _, record := range records {
		_ = sender.ReportSessionLog(record)
	}
	_ = sender.Shutdown()
	got := contents(c.all())
	if len(got) != 2 || got[0] != eventJSON(t, records[0]) || got[1] != eventJSON(t, records[2]) {
		t.Fatalf("%d", len(got))
	}
	if len(f.list()) != 2 {
		t.Fatalf("%v", f.list())
	}
}

func TestSessionRejectsInvalidLimits(t *testing.T) {
	for _, limit := range []int{0, -1, 4000001} {
		if _, err := NewSessionLogReporter(SessionLogOptions{MaxRequestBytes: ptr(limit)}); err == nil || !strings.Contains(err.Error(), "maxRequestBytes") {
			t.Fatalf("%d: %v", limit, err)
		}
	}
	for _, key := range []string{"maxQueueSize", "maxExportBatchSize", "scheduledDelayMillis", "exportTimeoutMillis"} {
		p := &SessionLogProcessorOptions{}
		switch key {
		case "maxQueueSize":
			p.MaxQueueSize = ptr(0)
		case "maxExportBatchSize":
			p.MaxExportBatchSize = ptr(0)
		case "scheduledDelayMillis":
			p.ScheduledDelayMillis = ptr(0)
		case "exportTimeoutMillis":
			p.ExportTimeoutMillis = ptr(0)
		}
		if _, err := NewSessionLogReporter(SessionLogOptions{Processor: p}); err == nil || !strings.Contains(err.Error(), "processor."+key) {
			t.Fatalf("%s: %v", key, err)
		}
	}
	_, err := NewSessionLogReporter(SessionLogOptions{Processor: &SessionLogProcessorOptions{MaxQueueSize: ptr(1), MaxExportBatchSize: ptr(2)}})
	if err == nil || !strings.Contains(err.Error(), "maxExportBatchSize must not exceed maxQueueSize") {
		t.Fatal(err)
	}
}

func TestSessionHonorsExplicitHeaders(t *testing.T) {
	c := newCollector(t)
	sender, _ := sessionReporter(t, c.endpoint, func(o *SessionLogOptions) {
		o.Exporter = LogExporterOptions{URL: c.endpoint, UserAgent: "session-test", KeepAlive: ptr(false),
			HeadersFunc: func(context.Context) (map[string]string, error) {
				return map[string]string{"x-channel": "test-channel"}, nil
			}}
	})
	_ = sender.ReportSessionLog(sessionRecord("agent", 0))
	_ = sender.Shutdown()
	h := c.all()[0].headers
	if h.Get("x-channel") != "test-channel" || !strings.Contains(h.Get("User-Agent"), "session-test") {
		t.Fatalf("%v", h)
	}
}

func TestSessionContainsSerializerFailures(t *testing.T) {
	for _, mode := range []string{"error", "panic", "nil"} {
		t.Run(mode, func(t *testing.T) {
			sender, f := sessionReporter(t, "http://collector.test/logs", nil)
			original := serializeRequest
			serializeRequest = func([]*LogRecord) ([]byte, error) {
				switch mode {
				case "error":
					return nil, errors.New("serialize")
				case "panic":
					panic("serialize")
				}
				return nil, nil
			}
			defer func() { serializeRequest = original }()
			_ = sender.ReportSessionLog(sessionRecord("invalid", 0))
			calls := f.list()
			if len(calls) != 1 || calls[0].message != "Session log serialization failed; record rejected" || calls[0].err == nil {
				t.Fatalf("%v", calls)
			}
		})
	}
}

func TestSessionMeasuresEachRecordOnce(t *testing.T) {
	c := newCollector(t)
	sender, _ := sessionReporter(t, c.endpoint, func(o *SessionLogOptions) { o.MaxRequestBytes = ptr(1300) })
	var calls, multi atomic.Int32
	original := serializeRequest
	serializeRequest = func(records []*LogRecord) ([]byte, error) {
		calls.Add(1)
		if len(records) != 1 {
			multi.Add(1)
		}
		return original(records)
	}
	defer func() { serializeRequest = original }()
	var records []SessionLogRecord
	for seq := range 100 {
		records = append(records, sessionRecord(strings.Repeat("batch", 20), seq))
	}
	for _, record := range records {
		_ = sender.ReportSessionLog(record)
	}
	_ = sender.Shutdown()
	captures := c.all()
	got := contents(captures)
	if len(got) != 100 {
		t.Fatalf("%d", len(got))
	}
	for i := range records {
		if got[i] != eventJSON(t, records[i]) {
			t.Fatalf("record %d", i)
		}
	}
	// Single-record measurements plus one request serialization per capture;
	// a multi-record request is only ever the transport's own serialization.
	if int(calls.Load()) != len(records)+len(captures) || int(multi.Load()) > len(captures) {
		t.Fatalf("calls %d multi %d captures %d", calls.Load(), multi.Load(), len(captures))
	}
}

// fakeExporter is the createLogExporter seam's mock.
type fakeExporter struct {
	export func(records []*LogRecord, done func(ExportResult))
}

func (f *fakeExporter) Export(records []*LogRecord, done func(ExportResult)) { f.export(records, done) }
func (*fakeExporter) ForceFlush() error                                      { return nil }
func (*fakeExporter) Shutdown() error                                        { return nil }

func withExporter(t *testing.T, exporter LogRecordExporter) {
	original := createLogExporter
	createLogExporter = func(LogExporterOptions) LogRecordExporter { return exporter }
	t.Cleanup(func() { createLogExporter = original })
}

func seqOf(record *LogRecord) int {
	for _, a := range record.Attributes {
		if a.Key == "content" {
			var e struct{ Seq int }
			_ = json.Unmarshal([]byte(a.Value.(string)), &e)
			return e.Seq
		}
	}
	return -1
}

func TestSessionKeepsOneTransportSlot(t *testing.T) {
	var mu sync.Mutex
	var sent []int
	var active, peak int
	withExporter(t, &fakeExporter{export: func(records []*LogRecord, done func(ExportResult)) {
		mu.Lock()
		active++
		peak = max(peak, active)
		for _, r := range records {
			sent = append(sent, seqOf(r))
		}
		mu.Unlock()
		time.AfterFunc(40*time.Millisecond, func() {
			mu.Lock()
			active--
			mu.Unlock()
			done(ExportResult{Code: ExportSuccess})
		})
	}})
	sender, f := sessionReporter(t, "http://collector.test/logs", func(o *SessionLogOptions) {
		o.MaxRequestBytes = ptr(1300)
		o.Processor = &SessionLogProcessorOptions{MaxExportBatchSize: ptr(3), MaxQueueSize: ptr(6), ScheduledDelayMillis: ptr(60000), ExportTimeoutMillis: ptr(1500)}
	})
	for seq := range 6 {
		_ = sender.ReportSessionLog(sessionRecord(strings.Repeat("content", 20), seq))
	}
	_ = sender.Shutdown()
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 6 || peak != 1 {
		t.Fatalf("sent %v peak %d", sent, peak)
	}
	for i, seq := range sent {
		if seq != i {
			t.Fatalf("%v", sent)
		}
	}
	if len(f.list()) != 0 {
		t.Fatal(f.list())
	}
}

func TestSessionWatchdogKeepsSlotAndStopPendingDrops(t *testing.T) {
	callback := make(chan func(ExportResult), 1)
	var sends atomic.Int32
	withExporter(t, &fakeExporter{export: func(_ []*LogRecord, done func(ExportResult)) {
		sends.Add(1)
		callback <- done
	}})
	sender, f := sessionReporter(t, "http://collector.test/logs", func(o *SessionLogOptions) {
		o.Processor = &SessionLogProcessorOptions{MaxExportBatchSize: ptr(1), MaxQueueSize: ptr(2), ExportTimeoutMillis: ptr(20), ScheduledDelayMillis: ptr(1000)}
	})
	_ = sender.ReportSessionLog(sessionRecord("first", 0))
	finish := <-callback
	_ = sender.ReportSessionLog(sessionRecord("queued", 1))
	time.Sleep(100 * time.Millisecond)
	if sends.Load() != 1 || !f.has("Session log request exceeded exportTimeoutMillis; waiting for transport settlement") {
		t.Fatalf("sends %d %v", sends.Load(), f.list())
	}
	sender.StopPending()
	_ = sender.ReportSessionLog(sessionRecord("after deadline", 2))
	done := make(chan struct{})
	go func() { _ = sender.Shutdown(); close(done) }()
	finish(ExportResult{Code: ExportSuccess})
	<-done
	_ = sender.ReportSessionLog(sessionRecord("late", 2))
	if sends.Load() != 1 {
		t.Fatalf("sends %d", sends.Load())
	}
}

func TestSessionContainsTransportFailures(t *testing.T) {
	for _, mode := range []string{"panic-error", "panic-string", "failed"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			withExporter(t, &fakeExporter{export: func(_ []*LogRecord, done func(ExportResult)) {
				if calls.Add(1) == 1 {
					switch mode {
					case "panic-error":
						panic(errors.New("transport"))
					case "panic-string":
						panic("transport")
					}
					done(ExportResult{Code: ExportFailed})
					return
				}
				done(ExportResult{Code: ExportSuccess})
			}})
			sender, f := sessionReporter(t, "http://collector.test/logs", func(o *SessionLogOptions) {
				o.Processor = &SessionLogProcessorOptions{MaxExportBatchSize: ptr(1)}
			})
			_ = sender.ReportSessionLog(sessionRecord("failed", 0))
			_ = sender.ReportSessionLog(sessionRecord("next", 1))
			_ = sender.Shutdown()
			if calls.Load() != 2 || len(f.list()) != 1 {
				t.Fatalf("calls %d failures %v", calls.Load(), f.list())
			}
		})
	}
}

func TestSessionBoundsQueuedCountWhileUnsettled(t *testing.T) {
	release := make(chan func(ExportResult), 4)
	withExporter(t, &fakeExporter{export: func(_ []*LogRecord, done func(ExportResult)) { release <- done }})
	sender, f := sessionReporter(t, "http://collector.test/logs", func(o *SessionLogOptions) {
		o.Processor = &SessionLogProcessorOptions{MaxExportBatchSize: ptr(1), MaxQueueSize: ptr(2)}
	})
	_ = sender.ReportSessionLog(sessionRecord("queued", 0))
	finish := <-release
	for seq := 1; seq < 4; seq++ {
		_ = sender.ReportSessionLog(sessionRecord("queued", seq))
	}
	if !f.has("Session log queue is full; record rejected") {
		t.Fatalf("%v", f.list())
	}
	sender.StopPending()
	done := make(chan struct{})
	go func() { _ = sender.Shutdown(); close(done) }()
	finish(ExportResult{Code: ExportSuccess})
	<-done
}

func TestIndependentChannelsThroughCordisService(t *testing.T) {
	c := newCollector(t)
	root := cordis.Root()
	fiber, err := root.Plugin(Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	service, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("otel missing")
	}
	unexpected := func(string, error) { t.Error("unexpected export failure") }
	ordinary, err := service.CreateEventReporter(EventLogOptions{
		Exporter:           LogExporterOptions{URL: c.endpoint},
		ResourceAttributes: Attributes{{"service.name", "ordinary-test"}},
		Scope:              Scope{Name: "ordinary-consumer", Version: "1"},
		Processor:          BatchLogRecordProcessorOptions{ScheduledDelayMillis: 60000},
		OnFailure:          unexpected,
	})
	if err != nil {
		t.Fatal(err)
	}
	sender, err := service.CreateSessionLogReporter(SessionLogOptions{
		Scope: Scope{Name: "session"}, Exporter: LogExporterOptions{URL: c.endpoint},
		Processor: &SessionLogProcessorOptions{ScheduledDelayMillis: ptr(60000)}, OnFailure: unexpected,
	})
	if err != nil {
		t.Fatal(err)
	}
	ordinary.Emit(OTelEventRecord{EventName: "ui.click", Body: "click", Timestamp: float64(time.Now().UnixMilli())})
	_ = sender.ReportSessionLog(sessionRecord("authorized", 0))
	if len(c.all()) != 0 {
		t.Fatal("sent before shutdown")
	}
	_ = sender.Shutdown()
	_ = ordinary.Shutdown(context.Background())
	var names [][]string
	for _, cp := range c.all() {
		var n []string
		for _, r := range logs(cp) {
			n = append(n, r["eventName"].(string))
		}
		names = append(names, n)
	}
	if len(names) != 2 || names[0][0] != "session-log" || names[1][0] != "ui.click" {
		t.Fatalf("%v", names)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := cordis.Get(root, Key); ok {
		t.Fatal("otel still provided")
	}
}

func TestMountingSendsNothing(t *testing.T) {
	c := newCollector(t)
	root := cordis.Root()
	fiber, err := root.Plugin(Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = fiber.Dispose()
	if len(c.all()) != 0 {
		t.Fatal("mount sent data")
	}
}

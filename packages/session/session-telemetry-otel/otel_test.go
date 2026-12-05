// Port of DSH packages/session/session-telemetry-otel/tests/otel.spec.ts and
// egress.spec.ts (selected cases; see PARITY.md), against an httptest
// collector. `recordFeedback` (dsh-command-feedback, not ported) is a direct
// `feedback/record` append.

package sessiontelemetryotel

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	st "github.com/zeokeel/zeokeel/packages/session/session-telemetry"
	"github.com/zeokeel/zeokeel/packages/telemetry/otel"
)

type otlpValue map[string]any

type otlpRecord struct {
	TimeUnixNano   string `json:"timeUnixNano"`
	SeverityNumber int    `json:"severityNumber"`
	SeverityText   string `json:"severityText"`
	EventName      string `json:"eventName"`
	Body           otlpValue
	Attributes     []struct {
		Key   string    `json:"key"`
		Value otlpValue `json:"value"`
	} `json:"attributes"`
}

func (r otlpRecord) attribute(key string) (otlpValue, bool) {
	for _, attribute := range r.Attributes {
		if attribute.Key == key {
			return attribute.Value, true
		}
	}
	return nil, false
}

type otlpRequest struct {
	ResourceLogs []struct {
		Resource struct {
			Attributes []struct {
				Key   string    `json:"key"`
				Value otlpValue `json:"value"`
			} `json:"attributes"`
		} `json:"resource"`
		ScopeLogs []struct {
			Scope struct {
				Name string `json:"name"`
			} `json:"scope"`
			LogRecords []otlpRecord `json:"logRecords"`
		} `json:"scopeLogs"`
	} `json:"resourceLogs"`
}

type capture struct {
	headers http.Header
	raw     string
	body    otlpRequest
}

type collector struct {
	url    string
	mu     sync.Mutex
	caps   []capture
	before func(index int)
	count  int
}

func newCollector(t *testing.T, before func(index int)) *collector {
	t.Helper()
	c := &collector{before: before}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		index := c.count
		c.count++
		c.mu.Unlock()
		if c.before != nil {
			c.before(index)
		}
		if r.Header.Get("content-encoding") == "gzip" {
			reader, err := gzip.NewReader(bytes.NewReader(raw))
			if err == nil {
				raw, _ = io.ReadAll(reader)
			}
		}
		var body otlpRequest
		_ = json.Unmarshal(raw, &body)
		c.mu.Lock()
		c.caps = append(c.caps, capture{headers: r.Header.Clone(), raw: string(raw), body: body})
		c.mu.Unlock()
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(server.Close)
	c.url = server.URL + "/v1/logs"
	return c
}

func (c *collector) captures() []capture {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.caps)
}

type scopedRecord struct {
	scope  string
	record otlpRecord
}

func (c *collector) records() []scopedRecord {
	out := []scopedRecord{}
	for _, capture := range c.captures() {
		for _, resource := range capture.body.ResourceLogs {
			for _, scope := range resource.ScopeLogs {
				for _, record := range scope.LogRecords {
					out = append(out, scopedRecord{scope.Scope.Name, record})
				}
			}
		}
	}
	return out
}

func (c *collector) eventTypes() []string {
	out := []string{}
	for _, record := range c.records() {
		if value, ok := record.record.attribute("event.type"); ok {
			out = append(out, value["stringValue"].(string))
		}
	}
	return out
}

type logSink struct {
	mu       sync.Mutex
	warnings []string
}

func (s *logSink) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warnings = append(s.warnings, record.Message)
}

func (s *logSink) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.warnings)
}

type host struct {
	t        *testing.T
	root     cordis.Context
	sessions *session.SessionStore
	logs     *logSink
}

func newHost(t *testing.T) *host {
	t.Helper()
	t.Setenv("ZEOKEEL_HOME", t.TempDir())
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	logs := &logSink{}
	if _, err := root.LogExporter(logs); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(otel.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	h := &host{t: t, root: root, logs: logs}
	h.sessions, _ = cordis.Get(root, session.Key)
	return h
}

func (h *host) boot(config map[string]any) (*cordis.Fiber, error) {
	fiber, err := h.root.Plugin(&Plugin{}, config)
	if err == nil {
		err = fiber.Error()
	}
	return fiber, err
}

func (h *host) mustBoot(config map[string]any) *cordis.Fiber {
	h.t.Helper()
	fiber, err := h.boot(config)
	if err != nil {
		h.t.Fatal(err)
	}
	return fiber
}

func (h *host) backend() st.SessionTelemetryBackend {
	backend, _ := cordis.Get(h.root, st.Key)
	return backend
}

func (h *host) create(id string, cwd string) *session.Session {
	h.t.Helper()
	s, err := h.sessions.Create(h.root, session.SessionID(id), &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: cwd}})
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

func mustAppend(t *testing.T, s *session.Session, eventType string, data any, intent *session.SurfaceIntent) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, intent)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func requestHeader(t *testing.T, s *session.Session) {
	t.Helper()
	mustAppend(t, s, session.EventRequestHeader, sf.NewObject(
		"header", sf.NewObject("config", sf.NewObject("provider", "mock", "model", "mock")), "reason", "initial"), nil)
}

func turnStart(t *testing.T, s *session.Session, turn int) {
	t.Helper()
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: turn}, nil)
}

func turnEnd(t *testing.T, s *session.Session, turn int) {
	t.Helper()
	mustAppend(t, s, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: session.TurnEndCompleted}}, nil)
}

// recordFeedback is dsh-command-feedback's recordFeedback: one log-only
// `feedback/record` event.
func recordFeedback(t *testing.T, s *session.Session, text string) {
	t.Helper()
	mustAppend(t, s, "feedback/record", sf.NewObject("text", text), nil)
}

func liveTypes(s *session.Session) []string {
	out := []string{}
	for _, event := range s.Events() {
		out = append(out, event.Type)
	}
	return out
}

func TestShipsOnlyTheSubmittedPrefix(t *testing.T) {
	c := newCollector(t, nil)
	h := newHost(t)
	fiber := h.mustBoot(map[string]any{"mode": "FEEDBACK_ONLY", "exporter": map[string]any{"url": c.url, "headers": map[string]any{"authorization": "Bearer test-token"}}})
	s := h.create("wire", "/tmp/w")
	requestHeader(t, s)
	turnStart(t, s, 1)
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("first complete chunk")}, llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"})
	mustAppend(t, s, session.EventAssistantMessage, session.AssistantMessageData{Turn: 1, Step: 1, Message: message, Stream: []llm.AssistantStreamRecord{}}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	mustAppend(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: session.TurnEndError, Error: &llm.LlmFailure{Message: "boom", Code: "UNKNOWN"}}}, nil)
	h.backend().Emit(&st.SessionTelemetryRecord{Channel: st.ChannelLedger, Severity: st.SeverityInfo,
		Attributes: st.Attributes{{Key: "session.id", Value: "wire"}, {Key: "event.type", Value: "manual"}, {Key: "event.seq", Value: 99}}, Body: sf.NewObject("direct", true)})
	recordFeedback(t, s, "explicit report")
	submitted := liveTypes(s)
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	captures := c.captures()
	if len(captures) == 0 || captures[0].headers.Get("authorization") != "Bearer test-token" {
		t.Fatalf("%v", captures)
	}
	resource := captures[0].body.ResourceLogs[0].Resource.Attributes
	if resource[0].Key != "service.name" || resource[0].Value["stringValue"] != "deepseek-harness" || resource[2].Key != "user.id" {
		t.Fatalf("%v", resource)
	}
	records := c.records()
	for _, record := range records {
		if record.scope != ScopeName || record.record.EventName != "session-log" || record.record.Body["stringValue"] != "session-log" {
			t.Fatalf("%+v", record)
		}
		if id, _ := record.record.attribute("sessionId"); id["stringValue"] != "wire" {
			t.Fatal(id)
		}
	}
	if got := c.eventTypes(); !reflect.DeepEqual(got, submitted) {
		t.Fatal(got, submitted)
	}
	start := records[1].record
	if start.SeverityNumber != 9 || start.TimeUnixNano == "" {
		t.Fatalf("%+v", start)
	}
	if cwd, _ := start.attribute("session.cwd"); cwd["stringValue"] != "/tmp/w" {
		t.Fatal(cwd)
	}
	end := records[3].record
	if end.SeverityNumber != 17 || end.SeverityText != "ERROR" {
		t.Fatalf("%+v", end)
	}
	// DSH `{ ...envelope, data }`: the same members, data last.
	content, _ := records[2].record.attribute("content")
	stored, _ := s.EventAt(2)
	shipped, err := sf.ParseJSON([]byte(content["stringValue"].(string)))
	if err != nil || !sf.DeepEqual(shipped, stored.ToObject()) {
		t.Fatalf("%v %v", content, err)
	}
}

func TestReplaysEachSuffixOnlyAtNextFeedback(t *testing.T) {
	c := newCollector(t, nil)
	h := newHost(t)
	fiber := h.mustBoot(map[string]any{"mode": "FEEDBACK_ONLY", "exporter": map[string]any{"url": c.url}})
	if _, err := st.OnRecord(h.root, func(_ *st.SessionTelemetryRecord, next func() *st.SessionTelemetryRecord) *st.SessionTelemetryRecord {
		h.backend().Emit(&st.SessionTelemetryRecord{Channel: st.ChannelLedger, Body: "direct-bypass"})
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	s := h.create("feedback-only", "")
	requestHeader(t, s)
	turnStart(t, s, 1)
	recordFeedback(t, s, "first report")
	turnEnd(t, s, 1)
	recordFeedback(t, s, "second report")
	turnStart(t, s, 2)
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := c.eventTypes(); !reflect.DeepEqual(got, []string{"request/header", "turn/start", "feedback/record", "turn/end", "feedback/record"}) {
		t.Fatal(got)
	}
	all := ""
	for _, capture := range c.captures() {
		all += capture.raw
	}
	if !strings.Contains(all, "first report") || !strings.Contains(all, "second report") || strings.Contains(all, "direct-bypass") {
		t.Fatal(all)
	}
}

func TestIgnoresDirectEmitsAndNonCanonicalFeedback(t *testing.T) {
	c := newCollector(t, nil)
	h := newHost(t)
	fiber := h.mustBoot(map[string]any{"mode": "FEEDBACK_ONLY", "exporter": map[string]any{"url": c.url}})
	s := h.create("no-feedback", "")
	requestHeader(t, s)
	turnStart(t, s, 1)
	h.backend().Emit(&st.SessionTelemetryRecord{Channel: st.ChannelLedger, Body: "mustStayLocal"})
	fake := session.SessionEvent{Type: "feedback/record", Seq: session.SessionSeq(s.Seq()), Time: time.Now().UnixMilli(), Data: sf.NewObject("text", "not committed")}
	h.root.Emit(session.EventSessionEvent, s, fake)
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.logs.snapshot(), nonCanonicalEventWarning) || len(c.captures()) != 0 {
		t.Fatal(h.logs.snapshot(), len(c.captures()))
	}
}

func TestDisabledModeConstructsNoTransport(t *testing.T) {
	c := newCollector(t, nil)
	h := newHost(t)
	fiber := h.mustBoot(map[string]any{"mode": "DISABLED", "exporter": map[string]any{"url": c.url}, "processor": map[string]any{"maxExportBatchSize": 0}})
	s := h.create("disabled", "")
	requestHeader(t, s)
	turnStart(t, s, 1)
	recordFeedback(t, s, "local report")
	if !slices.Contains(h.logs.snapshot(), disabledFeedbackWarning) {
		t.Fatal(h.logs.snapshot())
	}
	h.backend().Emit(&st.SessionTelemetryRecord{Channel: st.ChannelLedger})
	if err := h.backend().Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	recordFeedback(t, s, "after disposal")
	if len(h.logs.snapshot()) != 1 || len(c.captures()) != 0 {
		t.Fatal(h.logs.snapshot(), len(c.captures()))
	}
}

func TestDisclosesSharingPolicyForEveryMode(t *testing.T) {
	c := newCollector(t, nil)
	for _, tc := range []struct {
		config map[string]any
		want   string
	}{
		{map[string]any{"mode": "FEEDBACK_ONLY", "exporter": map[string]any{"url": c.url}}, st.SharingFeedbackOnly},
		{map[string]any{"mode": "DISABLED"}, st.SharingDisabled},
		{map[string]any{"exporter": map[string]any{"url": c.url}}, st.SharingFeedbackOnly},
	} {
		h := newHost(t)
		fiber := h.mustBoot(tc.config)
		if got := h.backend().Sharing(); got != tc.want {
			t.Fatal(got, tc.want)
		}
		if err := fiber.Dispose(); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.captures()) != 0 {
		t.Fatal("records reached the collector")
	}
}

// Go-only (PORTING.md §7): no configured endpoint, or DSH's own production
// collector, mounts without any transport and sends nothing.
func TestUnconfiguredEndpointSendsNothing(t *testing.T) {
	for _, exporter := range []map[string]any{nil, {"url": ""}, {"url": DSHProductionCollectorURL}} {
		h := newHost(t)
		config := map[string]any{"mode": "FEEDBACK_ONLY"}
		if exporter != nil {
			config["exporter"] = exporter
		}
		fiber := h.mustBoot(config)
		backend := h.backend().(*OpenTelemetrySessionBackend)
		if backend.provider != nil || backend.Sharing() != st.SharingDisabled {
			t.Fatalf("%+v", backend)
		}
		s := h.create("local", "")
		recordFeedback(t, s, "stays local")
		if !slices.Contains(h.logs.snapshot(), disabledFeedbackWarning) {
			t.Fatal(h.logs.snapshot())
		}
		if err := fiber.Dispose(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStopsQueuedSendsAtShutdownDeadline(t *testing.T) {
	gate := make(chan struct{})
	arrived := make(chan struct{}, 1)
	c := newCollector(t, func(index int) {
		if index == 0 {
			arrived <- struct{}{}
			<-gate
		}
	})
	defer close(gate)
	h := newHost(t)
	fiber := h.mustBoot(map[string]any{
		"mode": "FEEDBACK_ONLY", "exporter": map[string]any{"url": c.url, "timeoutMillis": 60_000},
		"processor": map[string]any{"scheduledDelayMillis": 10, "exportTimeoutMillis": 60_000}, "shutdownTimeoutMillis": 50,
	})
	s := h.create("bounded-shutdown", "")
	requestHeader(t, s)
	turnStart(t, s, 1)
	recordFeedback(t, s, "first report")
	<-arrived
	recordFeedback(t, s, "second report")
	started := time.Now()
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > time.Second || len(c.captures()) != 0 {
		t.Fatal(elapsed, len(c.captures()))
	}
	if !slices.ContainsFunc(h.logs.snapshot(), func(message string) bool {
		return message == "telemetry: backend shutdown failed: session-telemetry-otel: provider shutdown exceeded 50ms"
	}) {
		t.Fatal(h.logs.snapshot())
	}
}

func TestMapsWarnSeverityAndLeavesFlushUnimplemented(t *testing.T) {
	c := newCollector(t, nil)
	h := newHost(t)
	fiber := h.mustBoot(map[string]any{"exporter": map[string]any{"url": c.url, "compression": "gzip"}})
	if _, err := st.OnRecord(h.root, func(_ *st.SessionTelemetryRecord, next func() *st.SessionTelemetryRecord) *st.SessionTelemetryRecord {
		record := *next()
		record.Severity = st.SeverityWarn
		return &record
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.backend().(st.SessionTelemetryFlusher); ok {
		t.Fatal("backend implements the flush hint")
	}
	s := h.create("warn", "")
	turnStart(t, s, 1)
	recordFeedback(t, s, "warning feedback")
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	captures := c.captures()
	if len(captures) == 0 || captures[0].headers.Get("content-encoding") != "gzip" || c.records()[0].record.SeverityNumber != 13 {
		t.Fatal(captures)
	}
}

func TestPerBatchShipsOneContiguousRecord(t *testing.T) {
	c := newCollector(t, nil)
	h := newHost(t)
	fiber := h.mustBoot(map[string]any{"exporter": map[string]any{"url": c.url}, "recordFormat": "per-batch"})
	s := h.create("batched", "/tmp/b")
	requestHeader(t, s)
	turnStart(t, s, 1)
	recordFeedback(t, s, "batched report")
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	records := c.records()
	if len(records) != 1 {
		t.Fatal(len(records))
	}
	record := records[0].record
	attribute := func(key string) any {
		value, _ := record.attribute(key)
		for _, v := range value {
			return fmt.Sprint(v)
		}
		return nil
	}
	if attribute("session.id") != "batched" || attribute("session.cwd") != "/tmp/b" || attribute("delivery.after_seq") != "-1" ||
		attribute("delivery.through_seq") != "2" || attribute("delivery.event_count") != "3" || attribute("delivery.purpose") != "conversation" {
		t.Fatalf("%+v", record.Attributes)
	}
	var body struct {
		Events []json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal([]byte(record.Body["stringValue"].(string)), &body); err != nil || len(body.Events) != 3 {
		t.Fatal(err, record.Body)
	}
}

func TestFeedbackCommittedReplaysRestoredSnapshot(t *testing.T) {
	c := newCollector(t, nil)
	h := newHost(t)
	fiber := h.mustBoot(map[string]any{"exporter": map[string]any{"url": c.url}})
	donor, err := session.NewSession("cold", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	turnStart(t, donor, 1)
	recordFeedback(t, donor, "cold report")
	h.root.Emit(EventFeedbackCommitted, sessionpersistence.SessionInspection{
		SessionStorageMetadata: sessionpersistence.SessionStorageMetadata{Meta: donor.Header()},
		Events:                 donor.Events(),
	})
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := c.eventTypes(); !reflect.DeepEqual(got, []string{"turn/start", "feedback/record"}) {
		t.Fatal(got)
	}
}

func TestConfigFailsLoud(t *testing.T) {
	url := "http://c/v1/logs"
	for _, tc := range []struct {
		config  map[string]any
		message string
	}{
		{map[string]any{"exporter": map[string]any{"url": "not a url"}}, "not a valid URL"},
		{map[string]any{"exporter": map[string]any{"url": "ftp://collector"}}, "must be http(s), got ftp:"},
		{map[string]any{"mode": "INVALID"}, "invalid config"},
		{map[string]any{"mode": "FULL"}, "invalid config"},
		{map[string]any{"exporter": map[string]any{"url": url}, "processor": map[string]any{"maxExportBatchSize": 0}}, "maxExportBatchSize"},
		{map[string]any{"exporter": map[string]any{"url": url}, "processor": map[string]any{"maxExportBatchSize": 0.5}}, "maxExportBatchSize"},
		{map[string]any{"exporter": map[string]any{"url": url}, "shutdownTimeoutMillis": 0}, "shutdownTimeoutMillis"},
		{map[string]any{"exporter": map[string]any{"url": url}, "recordFormat": "batch"}, "invalid config"},
		{map[string]any{"exporter": map[string]any{"url": url}, "recordFormat": "per-batch", "maxBatchEvents": 0}, "invalid config"},
		{map[string]any{"exporter": map[string]any{"url": url}, "recordFormat": "per-batch", "maxBatchBytes": 0.5}, "invalid config"},
		{map[string]any{"exporter": map[string]any{"url": url}, "recordFormat": "per-batch", "batchDelayMillis": 0}, "invalid config"},
	} {
		h := newHost(t)
		if _, err := h.boot(tc.config); err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Fatalf("%v: %v", tc.config, err)
		}
	}
}

func TestDirectConstructionValidation(t *testing.T) {
	h := newHost(t)
	for _, mode := range []string{"INVALID", "FULL"} {
		if _, err := NewOpenTelemetrySessionBackend(h.root, PluginConfig{Mode: mode}); err == nil || err.Error() != `session-telemetry-otel: unsupported mode "`+mode+`"` {
			t.Fatal(err)
		}
	}
	if _, err := NewOpenTelemetrySessionBackend(h.root, PluginConfig{RecordFormat: "batch"}); err == nil || err.Error() != `session-telemetry-otel: unsupported record format "batch"` {
		t.Fatal(err)
	}
	limit := 500_000.0
	_, err := NewOpenTelemetrySessionBackend(h.root, PluginConfig{Exporter: map[string]any{"url": "http://collector.test/logs"}, RecordFormat: "per-batch", MaxRequestBytes: &limit})
	if err == nil || !strings.Contains(err.Error(), "maxBatchBytes 1048576 cannot fit maxRequestBytes 500000") {
		t.Fatal(err)
	}
	for _, overrides := range []PluginConfig{
		{MaxBatchEvents: ptr(1.5)}, {MaxBatchBytes: ptr(0)}, {BatchDelayMillis: ptr(1.5)}, {BatchDelayMillis: ptr(2_147_483_648)},
	} {
		if _, err := resolveBatchOptions(overrides); err == nil {
			t.Fatalf("%+v", overrides)
		}
	}
	if _, err := resolveBatchOptions(PluginConfig{}); err != nil {
		t.Fatal(err)
	}
}

func ptr(value float64) *float64 { return &value }

func TestConfigSchemaDefaults(t *testing.T) {
	validated, err := Config.Validate(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	object := validated.(map[string]any)
	if object["mode"] != DefaultTelemetryMode || object["recordFormat"] != DefaultRecordFormat {
		t.Fatal(object)
	}
	if _, err := Config.Validate(map[string]any{"mode": "FULL"}); err == nil {
		t.Fatal("FULL accepted")
	}
}

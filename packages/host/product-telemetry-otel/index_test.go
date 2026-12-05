// Port of DSH packages/host/product-telemetry-otel/tests/telemetry.spec.ts.

package producttelemetryotel

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/telemetry/otel"
)

type capture struct {
	headers http.Header
	body    map[string]any
}

type collectorServer struct {
	mu       sync.Mutex
	captures []capture
	statuses []int
	endpoint string
}

func (c *collectorServer) all() []capture {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capture(nil), c.captures...)
}

func collector(t *testing.T, statuses ...int) *collectorServer {
	t.Helper()
	c := &collectorServer{statuses: statuses}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Header.Get("Content-Encoding") == "gzip" {
			reader, err := gzip.NewReader(bytes.NewReader(raw))
			if err == nil {
				raw, _ = io.ReadAll(reader)
			}
		}
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		c.mu.Lock()
		c.captures = append(c.captures, capture{headers: r.Header.Clone(), body: body})
		status := 200
		if len(c.statuses) > 0 {
			status, c.statuses = c.statuses[0], c.statuses[1:]
		}
		c.mu.Unlock()
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(server.Close)
	c.endpoint = server.URL + "/v1/logs"
	return c
}

func config(endpoint string, overrides map[string]any) map[string]any {
	value := map[string]any{"endpoint": endpoint, "serviceName": "synthetic-test", "serviceVersion": "1", "scheduledDelayMillis": 60_000}
	for key, v := range overrides {
		value[key] = v
	}
	return value
}

type logSink struct {
	mu      sync.Mutex
	records []cordis.LogRecord
}

func (s *logSink) Export(record cordis.LogRecord) {
	s.mu.Lock()
	s.records = append(s.records, record)
	s.mu.Unlock()
}

func (s *logSink) warned(message string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.records {
		if record.Level == cordis.LogWarn && record.Message == message {
			return true
		}
	}
	return false
}

func host(t *testing.T) (cordis.Context, *cordis.Fiber, *logSink) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	logs := &logSink{}
	if _, err := root.LogExporter(logs); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(otel.Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return root, fiber, logs
}

func mount(t *testing.T, root cordis.Context, value map[string]any) (*cordis.Fiber, *ProductTelemetry) {
	t.Helper()
	fiber, err := root.Plugin(Plugin{}, value)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.ErrorDetail() != nil {
		t.Fatal(fiber.ErrorDetail())
	}
	service, err := cordis.Require(root, Key)
	if err != nil {
		t.Fatal(err)
	}
	return fiber, service
}

var event = otel.OTelEventRecord{EventName: "telemetry.synthetic", Body: "Synthetic test", Timestamp: 1_800_000_000_000}

func logRecords(c capture) []map[string]any {
	var out []map[string]any
	for _, r := range c.body["resourceLogs"].([]any) {
		for _, s := range r.(map[string]any)["scopeLogs"].([]any) {
			for _, l := range s.(map[string]any)["logRecords"].([]any) {
				out = append(out, l.(map[string]any))
			}
		}
	}
	return out
}

func waitFor(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDrainsTypedEventsAndRemovesService(t *testing.T) {
	for _, compression := range []string{"gzip", "none", ""} {
		t.Run(compression, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", "")
			t.Setenv("OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "")
			target := collector(t)
			root, _, _ := host(t)
			overrides := map[string]any{}
			if compression != "" {
				overrides["compression"] = compression
			}
			fiber, service := mount(t, root, config(target.endpoint, overrides))
			if len(target.all()) != 0 {
				t.Fatal("exported on mount")
			}
			first := event
			first.Attributes = otel.Attributes{
				{Key: "text", Value: "test"}, {Key: "count", Value: 2}, {Key: "duration", Value: 1.5}, {Key: "synthetic", Value: true},
				{Key: "model", Value: otel.Attributes{{Key: "provider", Value: "test"}, {Key: "count", Value: 1}, {Key: "enabled", Value: false}}},
			}
			service.EmitRecord(first)
			second := event
			second.SeverityNumber = otel.SeverityError
			service.EmitRecord(second)
			if err := fiber.Dispose(); err != nil {
				t.Fatal(err)
			}
			if _, ok := root.Get(Key); ok {
				t.Fatal("service still provided")
			}
			service.EmitRecord(event)
			captures := target.all()
			if len(captures) != 1 {
				t.Fatalf("%d captures", len(captures))
			}
			c := captures[0]
			if c.headers.Get("x-channel") != "dsh_otel_report" {
				t.Fatal(c.headers)
			}
			wantEncoding := ""
			if compression == "gzip" {
				wantEncoding = "gzip"
			}
			if c.headers.Get("Content-Encoding") != wantEncoding {
				t.Fatal(c.headers)
			}
			logs := logRecords(c)
			if len(logs) != 2 {
				t.Fatalf("%d records", len(logs))
			}
			if logs[0]["eventName"] != event.EventName || !reflect.DeepEqual(logs[0]["body"], map[string]any{"stringValue": event.Body}) ||
				logs[0]["severityNumber"] != float64(9) || logs[0]["timeUnixNano"] != "1800000000000000000" {
				t.Fatalf("%+v", logs[0])
			}
			attributes, _ := json.Marshal(logs[0]["attributes"])
			for _, want := range []string{
				`{"key":"text","value":{"stringValue":"test"}}`, `{"key":"count","value":{"intValue":2}}`,
				`{"key":"duration","value":{"doubleValue":1.5}}`, `{"key":"synthetic","value":{"boolValue":true}}`,
				`{"key":"model","value":{"kvlistValue":{"values":[{"key":"provider","value":{"stringValue":"test"}},{"key":"count","value":{"intValue":1}},{"key":"enabled","value":{"boolValue":false}}]}}}`,
			} {
				if !strings.Contains(string(attributes), want) {
					t.Fatalf("%s missing %s", attributes, want)
				}
			}
			if logs[1]["severityNumber"] != float64(17) {
				t.Fatal(logs[1])
			}
			raw, _ := json.Marshal(c.body)
			if strings.Contains(string(raw), "user.id") {
				t.Fatal("user.id exported")
			}
		})
	}
}

func TestIsolatesCollectorHeadersFromAmbientCredentials(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer%20synthetic-secret,x-user-id=synthetic-user")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_HEADERS", "x-log-token=synthetic-token,x-channel=other-collector")
	target := collector(t)
	root, _, _ := host(t)
	fiber, service := mount(t, root, config(target.endpoint, nil))
	service.EmitRecord(event)
	_ = fiber.Dispose()
	captures := target.all()
	if len(captures) != 1 {
		t.Fatal(len(captures))
	}
	headers := captures[0].headers
	if headers.Get("x-channel") != "dsh_otel_report" || headers.Get("Authorization") != "" || headers.Get("x-user-id") != "" || headers.Get("x-log-token") != "" {
		t.Fatal(headers)
	}
}

func TestNoExportOnMountOrEmptyShutdown(t *testing.T) {
	target := collector(t)
	root, _, _ := host(t)
	fiber, _ := mount(t, root, config(target.endpoint, nil))
	_ = fiber.Dispose()
	if len(target.all()) != 0 {
		t.Fatal("exported")
	}
}

func TestExportsAtBatchThresholdAndRetriesTransientRejection(t *testing.T) {
	target := collector(t, 503, 200)
	root, _, _ := host(t)
	_, service := mount(t, root, config(target.endpoint, map[string]any{"maxExportBatchSize": 1}))
	service.EmitRecord(event)
	waitFor(t, func() bool { return len(target.all()) == 2 })
	captures := target.all()
	if !reflect.DeepEqual(captures[0].body, captures[1].body) {
		t.Fatal("retry body differs")
	}
}

func TestExportsPartialBatchOnInterval(t *testing.T) {
	target := collector(t)
	root, _, _ := host(t)
	_, service := mount(t, root, config(target.endpoint, map[string]any{"scheduledDelayMillis": 10}))
	service.EmitRecord(event)
	waitFor(t, func() bool { return len(target.all()) == 1 })
}

func TestPermanentRejectionWarnsWithoutFailingCaller(t *testing.T) {
	target := collector(t, 400)
	root, _, logs := host(t)
	fiber, service := mount(t, root, config(target.endpoint, nil))
	service.EmitRecord(event)
	_ = fiber.Dispose()
	if len(target.all()) != 1 {
		t.Fatal(len(target.all()))
	}
	if !logs.warned("Product telemetry export failed") {
		t.Fatal("no warning")
	}
}

func TestRejectsInvalidConfigurationBeforeExposingService(t *testing.T) {
	for _, invalid := range []map[string]any{
		{"endpoint": "broken"}, {"endpoint": "ftp://collector.test/logs"},
		{"channel": ""}, {"channel": "bad\nchannel"}, {"channel": "中文"}, {"timeoutMillis": 0},
		{"maxExportBatchSize": 0}, {"maxExportBatchSize": 2, "maxQueueSize": 1},
		{"maxQueueSize": -1}, {"scheduledDelayMillis": 0}, {"exportTimeoutMillis": math.Inf(1)},
		{"shutdownTimeoutMillis": 2_147_483_648},
	} {
		root, _, _ := host(t)
		fiber, err := root.Plugin(Plugin{}, config("http://collector.test/v1/logs", invalid))
		if err == nil && fiber.ErrorDetail() == nil {
			t.Fatalf("%v accepted", invalid)
		}
		if _, ok := root.Get(Key); ok {
			t.Fatalf("%v exposed the service", invalid)
		}
	}
}

func TestNamesInvalidTransportFields(t *testing.T) {
	for _, c := range []struct {
		invalid map[string]any
		message string
	}{
		{map[string]any{"endpoint": "broken"}, "endpoint must be a valid HTTP(S) URL"},
		{map[string]any{"channel": "bad\nchannel"}, "channel must be a valid HTTP header value"},
		{map[string]any{"endpoint": "ftp://collector.test/logs"}, "endpoint must use HTTP or HTTPS"},
		{map[string]any{"maxExportBatchSize": 2, "maxQueueSize": 1}, "maxExportBatchSize must not exceed maxQueueSize"},
	} {
		options, err := ParseOptions(config("http://collector.test/v1/logs", c.invalid))
		if err != nil {
			t.Fatal(err)
		}
		if err := validate(options); err == nil || err.Error() != "product-telemetry-otel: "+c.message {
			t.Fatalf("%v: %v", c.invalid, err)
		}
	}
}

func TestHonorsAmbientCompressionWhenOmitted(t *testing.T) {
	for _, name := range []string{"OTEL_EXPORTER_OTLP_COMPRESSION", "OTEL_EXPORTER_OTLP_LOGS_COMPRESSION"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", "")
			t.Setenv("OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "")
			t.Setenv(name, "gzip")
			target := collector(t)
			root, _, _ := host(t)
			fiber, service := mount(t, root, config(target.endpoint, nil))
			service.EmitRecord(event)
			_ = fiber.Dispose()
			if captures := target.all(); len(captures) != 1 || captures[0].headers.Get("Content-Encoding") != "gzip" {
				t.Fatal(captures)
			}
		})
	}
}

func TestCancelsStalledResponseBeforeDisposalCompletes(t *testing.T) {
	for _, stall := range []string{"headers", "body"} {
		t.Run(stall, func(t *testing.T) {
			received := make(chan struct{}, 1)
			disconnected := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				if stall == "body" {
					w.WriteHeader(200)
					_, _ = w.Write([]byte("{"))
					w.(http.Flusher).Flush()
				}
				received <- struct{}{}
				<-r.Context().Done()
				disconnected <- struct{}{}
			}))
			t.Cleanup(server.Close)
			root, _, logs := host(t)
			fiber, service := mount(t, root, config(server.URL+"/v1/logs", map[string]any{"maxExportBatchSize": 1, "shutdownTimeoutMillis": 50}))
			service.EmitRecord(event)
			<-received
			_ = fiber.Dispose()
			select {
			case <-disconnected:
			case <-time.After(5 * time.Second):
				t.Fatal("request not cancelled")
			}
			if !logs.warned("Product telemetry shutdown deadline exceeded; pending events may be lost") {
				t.Fatal("no warning")
			}
		})
	}
}

func TestDrainsWhenSharedOTelUnloads(t *testing.T) {
	target := collector(t)
	root, otelFiber, _ := host(t)
	_, service := mount(t, root, config(target.endpoint, nil))
	service.EmitRecord(event)
	if err := otelFiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Get(otel.Key); ok {
		t.Fatal("otel still provided")
	}
	if _, ok := root.Get(Key); ok {
		t.Fatal("productTelemetry still provided")
	}
	if len(target.all()) != 1 {
		t.Fatal(len(target.all()))
	}
}

// The structural seam packages/client/product-analytics writes through.
func TestEmitJSONShapedRecord(t *testing.T) {
	target := collector(t)
	root, _, _ := host(t)
	fiber, service := mount(t, root, config(target.endpoint, nil))
	named, ok := root.GetNamed(ServiceName)
	if !ok {
		t.Fatal("not provided by name")
	}
	emitter, ok := named.(interface{ Emit(map[string]any) error })
	if !ok {
		t.Fatalf("%T does not implement Emit", named)
	}
	if named != service {
		t.Fatal("different service")
	}
	if err := emitter.Emit(map[string]any{"eventName": "x", "body": "x", "timestamp": float64(1_800_000_000_000), "attributes": map[string]any{"b": 1, "a": "s"}}); err != nil {
		t.Fatal(err)
	}
	_ = fiber.Dispose()
	captures := target.all()
	if len(captures) != 1 {
		t.Fatal(len(captures))
	}
	attributes, _ := json.Marshal(logRecords(captures[0])[0]["attributes"])
	if string(attributes) != `[{"key":"a","value":{"stringValue":"s"}},{"key":"b","value":{"intValue":1}}]` {
		t.Fatal(string(attributes))
	}
}

func TestEmptyEndpointSendsNothing(t *testing.T) {
	root, _, _ := host(t)
	fiber, service := mount(t, root, config("", nil))
	service.EmitRecord(event)
	if err := service.Emit(map[string]any{"eventName": "x"}); err != nil {
		t.Fatal(err)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}

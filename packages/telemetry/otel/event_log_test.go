// Port of DSH packages/telemetry/otel/tests/event-log.spec.ts.

package otel

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

var syntheticEvent = OTelEventRecord{EventName: "synthetic", Body: "Synthetic test", Timestamp: 1_800_000_000_000}

func eventReporter(t *testing.T, url string, exporter LogExporterOptions) (*EventLogReporter, *failures) {
	t.Helper()
	f := &failures{}
	exporter.URL = url
	if exporter.TimeoutMillis == 0 {
		exporter.TimeoutMillis = 1000
	}
	sender, err := NewEventLogReporter(EventLogOptions{
		Exporter: exporter, Scope: Scope{Name: "event-test"},
		Processor: BatchLogRecordProcessorOptions{ScheduledDelayMillis: 60_000}, OnFailure: f.record,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sender.Shutdown(context.Background()) })
	return sender, f
}

// trackedTransport counts agent destruction (CloseIdleConnections).
type trackedTransport struct {
	*http.Transport
	destroyed atomic.Int32
}

func (t *trackedTransport) CloseIdleConnections() {
	t.destroyed.Add(1)
	t.Transport.CloseIdleConnections()
}

func newTracked() *trackedTransport {
	return &trackedTransport{Transport: http.DefaultTransport.(*http.Transport).Clone()}
}

func TestEventReleasesAgentAfterExplicitAsyncHeaders(t *testing.T) {
	var mu sync.Mutex
	var headers []http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		headers = append(headers, r.Header.Clone())
		mu.Unlock()
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()
	agent := newTracked()
	sender, f := eventReporter(t, server.URL+"/v1/logs", LogExporterOptions{
		HTTPAgent: func(string) (http.RoundTripper, error) { return agent, nil },
		UserAgent: "synthetic-client",
		HeadersFunc: func(context.Context) (map[string]string, error) {
			return map[string]string{"x-test": "explicit"}, nil
		},
	})
	sender.Emit(syntheticEvent)
	if err := sender.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.list()) != 0 {
		t.Fatalf("failures: %v", f.list())
	}
	if len(headers) != 1 || headers[0].Get("x-test") != "explicit" || headers[0].Get("User-Agent") != "synthetic-client" || headers[0].Get("Content-Type") != "application/json" {
		t.Fatalf("headers %v", headers)
	}
	if agent.destroyed.Load() == 0 {
		t.Fatal("agent not destroyed")
	}
}

func TestEventTLSFailureReleasesAgent(t *testing.T) {
	c := newCollector(t)
	agent := newTracked()
	sender, f := eventReporter(t, strings.Replace(c.endpoint, "http:", "https:", 1), LogExporterOptions{
		HTTPAgent: func(string) (http.RoundTripper, error) { return agent, nil },
	})
	sender.Emit(syntheticEvent)
	_ = sender.Shutdown(context.Background())
	if !f.has("Product telemetry export failed") {
		t.Fatalf("failures: %v", f.list())
	}
	if agent.destroyed.Load() == 0 {
		t.Fatal("agent not destroyed")
	}
}

func TestEventRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write(make([]byte, 4*1024*1024+1))
	}))
	defer server.Close()
	sender, f := eventReporter(t, server.URL, LogExporterOptions{})
	sender.Emit(syntheticEvent)
	_ = sender.Shutdown(context.Background())
	if !f.has("Product telemetry export failed") {
		t.Fatalf("failures: %v", f.list())
	}
}

func TestEventCancellationDiscardsOnlyThatChannel(t *testing.T) {
	c := newCollector(t)
	cancelled, cf := eventReporter(t, c.endpoint, LogExporterOptions{})
	active, af := eventReporter(t, c.endpoint, LogExporterOptions{})
	cancelled.Emit(syntheticEvent)
	active.Emit(syntheticEvent)
	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	_ = cancelled.Shutdown(aborted)
	_ = active.Shutdown(context.Background())
	if len(c.all()) != 1 {
		t.Fatalf("requests %d", len(c.all()))
	}
	if len(cf.list()) == 0 || len(af.list()) != 0 {
		t.Fatalf("cancelled %v active %v", cf.list(), af.list())
	}
}

func TestEventNoSendAfterCancellationWhileHeadersResolve(t *testing.T) {
	c := newCollector(t)
	started := make(chan struct{})
	release := make(chan struct{})
	sender, f := eventReporter(t, c.endpoint, LogExporterOptions{
		HeadersFunc: func(context.Context) (map[string]string, error) {
			close(started)
			<-release
			return map[string]string{}, nil
		},
	})
	sender.Emit(syntheticEvent)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = sender.Shutdown(ctx); close(done) }()
	<-started
	cancel()
	close(release)
	<-done
	if len(c.all()) != 0 || len(f.list()) == 0 {
		t.Fatalf("requests %d failures %v", len(c.all()), f.list())
	}
}

func TestEventRejectsRedirects(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Location", "/redirected")
		w.WriteHeader(302)
	}))
	defer server.Close()
	sender, f := eventReporter(t, server.URL, LogExporterOptions{})
	sender.Emit(syntheticEvent)
	_ = sender.Shutdown(context.Background())
	calls := f.list()
	if requests.Load() != 1 || len(calls) != 1 || calls[0].err.Error() != "OTLP collector returned HTTP 302" {
		t.Fatalf("requests %d calls %v", requests.Load(), calls)
	}
}

func TestEventCancellationRejectsInFlightBatch(t *testing.T) {
	received := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		once.Do(func() { close(received) })
		<-r.Context().Done()
	}))
	defer server.Close()
	agent := newTracked()
	sender, err := NewEventLogReporter(EventLogOptions{
		Exporter: LogExporterOptions{URL: server.URL, TimeoutMillis: 15000,
			HTTPAgent: func(string) (http.RoundTripper, error) { return agent, nil }},
		Scope: Scope{Name: "event-test"}, Processor: BatchLogRecordProcessorOptions{MaxExportBatchSize: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	sender.Emit(syntheticEvent)
	<-received
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = sender.Shutdown(ctx)
	if agent.destroyed.Load() != 1 {
		t.Fatalf("destroyed %d", agent.destroyed.Load())
	}
}

func TestEventRecordShape(t *testing.T) {
	c := newCollector(t)
	sender, f := eventReporter(t, c.endpoint, LogExporterOptions{})
	sender.Emit(OTelEventRecord{EventName: "ui.click", Body: "click", Timestamp: 1_800_000_000_000, SeverityNumber: 10,
		Attributes: Attributes{{"n", 1.5}, {"o", Attributes{{"k", true}}}}})
	_ = sender.Shutdown(context.Background())
	if len(f.list()) != 0 {
		t.Fatal(f.list())
	}
	record := logs(c.all()[0])[0]
	if record["severityText"] != "INFO2" || record["timeUnixNano"] != "1800000000000000000" || record["eventName"] != "ui.click" {
		t.Fatalf("%v", record)
	}
	if attribute(record, "n")["doubleValue"] != 1.5 || attribute(record, "o")["kvlistValue"] == nil {
		t.Fatalf("%v", record)
	}
}

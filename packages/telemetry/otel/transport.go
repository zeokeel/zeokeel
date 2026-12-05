// Port of DSH packages/telemetry/otel/src/transport.ts.
//
// Explicit OTLP JSON transport for feedback-authorized Session logs, plus the
// Go-only exporter core shared with event_transport.go (the
// @opentelemetry/otlp-exporter-base OTLPExporterBase + HTTP export delegate:
// bounded concurrent exports, retrying POST, response-size cap).

package otel

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// otlpExporterUserAgent is the SDK HTTP exporter's User-Agent product token.
const otlpExporterUserAgent = "OTel-OTLP-Exporter-JavaScript/0.222.0"

// maxResponseBytes is the SDK's OTLP response-body limit.
const maxResponseBytes = 4 * 1024 * 1024

// LogExporterOptions are the collector and HTTP settings accepted by this
// package's log exporters (OTLPExporterNodeConfigBase without
// selfObsMeterProvider). Unset timeout and compression fall back to the
// OTEL_EXPORTER_OTLP_[LOGS_]{TIMEOUT,COMPRESSION} environment variables like
// the SDK (shared_env.go); nothing else is read from the environment.
type LogExporterOptions struct {
	// URL is the full HTTP(S) logs destination.
	URL string
	// Headers are explicit request headers; HeadersFunc (DSH async headers)
	// is resolved per request and its result overrides Headers.
	Headers     map[string]string
	HeadersFunc func(ctx context.Context) (map[string]string, error)
	// Compression is "gzip" or "none"; "" = unset (environment, then none).
	Compression string
	// TimeoutMillis bounds one export, including retries; 0 = unset
	// (environment, then 10000).
	TimeoutMillis int
	// ConcurrencyLimit bounds concurrently pending exports (default 30).
	ConcurrencyLimit int
	// KeepAlive configures the default transport (default true).
	KeepAlive *bool
	// HTTPAgent is the agent factory (DSH httpAgentOptions as a function):
	// it owns the returned transport. nil builds a dedicated transport.
	HTTPAgent func(protocol string) (http.RoundTripper, error)
	// UserAgent is sent as the User-Agent (Session exporter: prepended to
	// the SDK token).
	UserAgent string
}

// ExportResultCode is the SDK ExportResultCode.
type ExportResultCode int

// Export result codes.
const (
	ExportSuccess ExportResultCode = 0
	ExportFailed  ExportResultCode = 1
)

// ExportResult is one export outcome.
type ExportResult struct {
	Code  ExportResultCode
	Error error
}

// LogRecordExporter is the SDK LogRecordExporter: Export reports through done
// (possibly on another goroutine).
type LogRecordExporter interface {
	Export(records []*LogRecord, done func(ExportResult))
	ForceFlush() error
	Shutdown() error
}

// transportMode selects the HTTP response semantics.
type transportMode int

const (
	// modeSDK is the OTLP SDK HTTP transport: 2xx succeeds, 429/502/503/504
	// retry, up to 5 attempts.
	modeSDK transportMode = iota
	// modeGot is event-transport.ts's Got request: followRedirect false,
	// 2xx/3xx accepted then 3xx rejected, 5 retries.
	modeGot
)

// errAborted is the cancellation failure of a channel.
var errAborted = errors.New("This operation was aborted")

// backoff is the retry wait before attempt (1-based retry count); test seam.
var backoff = func(mode transportMode, retry int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return retryAfter
	}
	if mode == modeGot {
		d := time.Duration(1<<(retry-1))*time.Second + time.Duration(rand.IntN(100))*time.Millisecond
		return min(d, 5*time.Second)
	}
	d := float64(time.Second)
	for range retry - 1 {
		d *= 1.5
	}
	d = min(d, float64(5*time.Second))
	d += d * 0.2 * (rand.Float64()*2 - 1)
	return time.Duration(d)
}

// httpSender is one exporter's resolved transport (logTransportOptions).
type httpSender struct {
	options LogExporterOptions
	mode    transportMode
	timeout time.Duration

	once      sync.Once
	transport http.RoundTripper
	agentErr  error
}

func newHTTPSender(options LogExporterOptions, mode transportMode) *httpSender {
	timeout := sharedTimeout(options.TimeoutMillis)
	options.Compression = sharedCompression(options.Compression)
	if options.ConcurrencyLimit <= 0 {
		options.ConcurrencyLimit = 30
	}
	return &httpSender{options: options, mode: mode, timeout: timeout}
}

func (s *httpSender) agent() (http.RoundTripper, error) {
	s.once.Do(func() {
		if s.options.HTTPAgent != nil {
			protocol := ""
			if parsed, err := url.Parse(s.options.URL); err == nil {
				protocol = parsed.Scheme + ":"
			}
			s.transport, s.agentErr = s.options.HTTPAgent(protocol)
			return
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		transport.DisableKeepAlives = s.options.KeepAlive != nil && !*s.options.KeepAlive
		s.transport = transport
	})
	return s.transport, s.agentErr
}

// release destroys the owned agent (closes its idle connections).
func (s *httpSender) release() {
	if s.transport == nil {
		return
	}
	if closer, ok := s.transport.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// send POSTs one serialized request within the export timeout.
func (s *httpSender) send(parent context.Context, data []byte) error {
	if err := parent.Err(); err != nil {
		return errAborted
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	transport, err := s.agent()
	if err != nil {
		return err
	}
	headers := map[string]string{"Content-Type": "application/json"}
	for key, value := range s.options.Headers {
		headers[key] = value
	}
	if s.options.HeadersFunc != nil {
		extra, err := s.options.HeadersFunc(ctx)
		if err != nil {
			return err
		}
		for key, value := range extra {
			headers[key] = value
		}
	}
	if parent.Err() != nil {
		return errAborted
	}
	body := data
	compressed := s.options.Compression == "gzip"
	if compressed {
		var buf bytes.Buffer
		writer := gzip.NewWriter(&buf)
		_, _ = writer.Write(data)
		_ = writer.Close()
		body = buf.Bytes()
	}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	maxRetries := 4
	if s.mode == modeGot {
		maxRetries = 5
	}
	for retry := 0; ; retry++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.options.URL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		if compressed {
			request.Header.Set("Content-Encoding", "gzip")
		}
		switch {
		case s.mode == modeSDK && s.options.UserAgent != "":
			request.Header.Set("User-Agent", s.options.UserAgent+" "+otlpExporterUserAgent)
		case s.mode == modeSDK:
			request.Header.Set("User-Agent", otlpExporterUserAgent)
		case s.options.UserAgent != "":
			request.Header.Set("User-Agent", s.options.UserAgent)
		}
		response, err := client.Do(request)
		if err != nil {
			if parent.Err() != nil {
				return errAborted
			}
			return err
		}
		read, readErr := io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes+1))
		limited := read > maxResponseBytes
		response.Body.Close()
		if readErr != nil {
			return readErr
		}
		status := response.StatusCode
		retryable := status == 429 || status == 502 || status == 503 || status == 504
		if retryable && retry < maxRetries {
			wait := backoff(s.mode, retry+1, retryAfter(response.Header.Get("Retry-After")))
			if deadline, ok := ctx.Deadline(); s.mode == modeSDK && ok && time.Until(deadline) < wait {
				return fmt.Errorf("%s", statusMessage(status))
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				if parent.Err() != nil {
					return errAborted
				}
				return ctx.Err()
			case <-timer.C:
			}
			continue
		}
		if limited {
			return errors.New("OTLP response body exceeds 4 MiB")
		}
		if s.mode == modeGot {
			if status >= 200 && status <= 399 {
				if status >= 300 {
					return fmt.Errorf("OTLP collector returned HTTP %d", status)
				}
				return nil
			}
			return fmt.Errorf("Response code %d (%s)", status, http.StatusText(status))
		}
		if status >= 200 && status < 300 {
			return nil
		}
		return fmt.Errorf("%s", statusMessage(status))
	}
}

func statusMessage(status int) string {
	if text := http.StatusText(status); text != "" {
		return text
	}
	return "HTTP " + strconv.Itoa(status)
}

func retryAfter(value string) time.Duration {
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(time.Until(at), 0)
	}
	return 0
}

// exporterBase is OTLPExporterBase over an HTTP delegate: bounded concurrent
// exports, each serialized then sent on its own goroutine.
type exporterBase struct {
	sender *httpSender
	ctx    context.Context

	mu       sync.Mutex
	pending  sync.WaitGroup
	inflight int
	closed   bool
	shutdown sync.Once
}

func newExporterBase(ctx context.Context, sender *httpSender) *exporterBase {
	return &exporterBase{sender: sender, ctx: ctx}
}

// Export implements LogRecordExporter.
func (e *exporterBase) Export(records []*LogRecord, done func(ExportResult)) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		done(ExportResult{Code: ExportFailed, Error: errors.New("Exporter has been shutdown")})
		return
	}
	if e.inflight >= e.sender.options.ConcurrencyLimit {
		e.mu.Unlock()
		done(ExportResult{Code: ExportFailed, Error: errors.New("Concurrent export limit reached")})
		return
	}
	e.inflight++
	e.pending.Add(1)
	e.mu.Unlock()
	go func() {
		defer e.pending.Done()
		result := ExportResult{Code: ExportSuccess}
		data, err := serializeRequest(records)
		if err == nil && data == nil {
			err = errors.New("serialization produced no request")
		}
		if err == nil {
			err = e.sender.send(e.ctx, data)
		}
		if err != nil {
			result = ExportResult{Code: ExportFailed, Error: err}
		}
		e.mu.Lock()
		e.inflight--
		e.mu.Unlock()
		done(result)
	}()
}

// ForceFlush implements LogRecordExporter: it waits for every pending export.
func (e *exporterBase) ForceFlush() error {
	e.pending.Wait()
	return nil
}

// Shutdown implements LogRecordExporter: pending exports settle, then the
// owned agent is released.
func (e *exporterBase) Shutdown() error {
	e.shutdown.Do(func() {
		e.mu.Lock()
		e.closed = true
		e.mu.Unlock()
		e.pending.Wait()
		e.sender.release()
	})
	return nil
}

// createLogExporter creates the SDK JSON exporter of one Session-log
// pipeline without inheriting another collector's headers or TLS identity
// (test seam, as DSH tests spy on it).
var createLogExporter = func(options LogExporterOptions) LogRecordExporter {
	return newExporterBase(context.Background(), newHTTPSender(options, modeSDK))
}

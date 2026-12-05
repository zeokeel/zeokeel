// Go-only test helpers: an httptest OTLP collector (DSH tests use node:http).

package otel

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type capture struct {
	bytes   int
	headers http.Header
	body    struct {
		ResourceLogs []struct {
			Resource  map[string]any `json:"resource"`
			ScopeLogs []struct {
				Scope      map[string]any   `json:"scope"`
				LogRecords []map[string]any `json:"logRecords"`
			} `json:"scopeLogs"`
		} `json:"resourceLogs"`
	}
}

type collectorServer struct {
	*httptest.Server
	mu       sync.Mutex
	captures []capture
	statuses []int
	endpoint string
}

func newCollector(t *testing.T, statuses ...int) *collectorServer {
	t.Helper()
	c := &collectorServer{statuses: statuses}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Header.Get("Content-Encoding") == "gzip" {
			reader, err := gzip.NewReader(bytes.NewReader(raw))
			if err == nil {
				raw, _ = io.ReadAll(reader)
			}
		}
		var cp capture
		cp.bytes = len(raw)
		cp.headers = r.Header.Clone()
		if err := json.Unmarshal(raw, &cp.body); err != nil {
			t.Errorf("collector body: %v", err)
		}
		c.mu.Lock()
		c.captures = append(c.captures, cp)
		status := 200
		if len(c.statuses) > 0 {
			status, c.statuses = c.statuses[0], c.statuses[1:]
		}
		c.mu.Unlock()
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(c.Close)
	c.endpoint = c.URL + "/v1/logs"
	return c
}

func (c *collectorServer) all() []capture {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capture(nil), c.captures...)
}

func logs(cp capture) []map[string]any {
	var out []map[string]any
	for _, resource := range cp.body.ResourceLogs {
		for _, scope := range resource.ScopeLogs {
			out = append(out, scope.LogRecords...)
		}
	}
	return out
}

func attribute(record map[string]any, key string) map[string]any {
	attributes, _ := record["attributes"].([]any)
	for _, entry := range attributes {
		item := entry.(map[string]any)
		if item["key"] == key {
			return item["value"].(map[string]any)
		}
	}
	return nil
}

type failures struct {
	mu    sync.Mutex
	calls []failureCall
}

type failureCall struct {
	message string
	err     error
}

func (f *failures) record(message string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, failureCall{message, err})
}

func (f *failures) list() []failureCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]failureCall(nil), f.calls...)
}

func (f *failures) has(message string) bool {
	for _, call := range f.list() {
		if call.message == message {
			return true
		}
	}
	return false
}

func ptr[T any](v T) *T { return &v }

func jsonEqual(t *testing.T, got, want string) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal([]byte(got), &a); err != nil {
		t.Fatalf("got %s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("want %s: %v", want, err)
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if !bytes.Equal(x, y) {
		t.Fatalf("got %s\nwant %s", x, y)
	}
}

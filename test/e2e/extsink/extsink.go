// Package extsink 是端到端测试用的 "外部 HTTP 服务" 假服务（规格第 17.3 节 e2e 14、第 6.20.4 节）：
// 记录收到的每个请求（Webhook、call: http、call: mcp 等的目标），用于验证测试环境拦截外部副作用时
// 外部服务收到**零请求**，以及正式版中确实发出了请求。只用标准库。
//
// 控制接口（不计入记录）：GET /_sink/requests、POST /_sink/reset、GET /_sink/healthz。
package extsink

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// maxBody 是每个请求记录的正文上限（字节）。
const maxBody = 64 << 10

// Request 是一个已记录的请求。
type Request struct {
	At     time.Time   `json:"at"`
	Method string      `json:"method"`
	Host   string      `json:"host"`
	Path   string      `json:"path"`
	Query  string      `json:"query,omitempty"`
	Header http.Header `json:"header"`
	Body   string      `json:"body,omitempty"`
}

// Options 是假服务对被记录请求的应答。
type Options struct {
	Status int    // 默认 200
	Body   string // 默认 {"ok":true}
}

// Sink 是外部服务假服务；实现 http.Handler。URL 只在 Start 启动时设置。
type Sink struct {
	URL string

	status int
	body   string

	mu   sync.Mutex
	reqs []Request
}

// New 创建假服务。
func New(o Options) *Sink {
	if o.Status == 0 {
		o.Status = http.StatusOK
	}
	if o.Body == "" {
		o.Body = `{"ok":true}`
	}
	return &Sink{status: o.Status, body: o.Body}
}

// Start 以 httptest 启动假服务，测试结束时关闭。
func Start(t testing.TB, o Options) *Sink {
	t.Helper()
	s := New(o)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	s.URL = ts.URL
	return s
}

// Requests 返回已记录的请求（副本）。
func (s *Sink) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.reqs...)
}

// Count 返回已记录的请求数。
func (s *Sink) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reqs)
}

// Reset 清空记录。
func (s *Sink) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = nil
}

// ServeHTTP 实现 http.Handler。
func (s *Sink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/_sink/healthz":
		w.WriteHeader(http.StatusOK)
		return
	case r.URL.Path == "/_sink/requests" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		reqs := s.Requests()
		if reqs == nil {
			reqs = []Request{}
		}
		_ = json.NewEncoder(w).Encode(reqs)
		return
	case r.URL.Path == "/_sink/reset" && r.Method == http.MethodPost:
		s.Reset()
		w.WriteHeader(http.StatusNoContent)
		return
	case strings.HasPrefix(r.URL.Path, "/_sink/"):
		http.NotFound(w, r)
		return
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, maxBody))
	_, _ = io.Copy(io.Discard, r.Body)
	s.mu.Lock()
	s.reqs = append(s.reqs, Request{At: time.Now(), Method: r.Method, Host: r.Host, Path: r.URL.Path,
		Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: string(b)})
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(s.status)
	_, _ = io.WriteString(w, s.body)
}

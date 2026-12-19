package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// http.Server 的连接超时（ADR-474）：ReadHeaderTimeout 10s、IdleTimeout 120s；不设整体读写超时（流式与下载）。
func TestNewHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer(http.NotFoundHandler(), slog.Default())
	if srv.ReadHeaderTimeout != 10*time.Second {
		t.Fatalf("ReadHeaderTimeout = %v", srv.ReadHeaderTimeout)
	}
	if srv.IdleTimeout != 120*time.Second {
		t.Fatalf("IdleTimeout = %v", srv.IdleTimeout)
	}
	if srv.ReadTimeout != 0 || srv.WriteTimeout != 0 {
		t.Fatalf("不得设整体 ReadTimeout/WriteTimeout：%v/%v", srv.ReadTimeout, srv.WriteTimeout)
	}
	if srv.ErrorLog == nil {
		t.Fatal("ErrorLog 未设置")
	}
}

// 请求体读超时按路由：普通请求空闲 30s、总时长 2 分钟；上传（/files/、/agent/files/）只限空闲 60s。
func TestBodyReadPolicyByRoute(t *testing.T) {
	cases := []struct {
		method, path string
		idle, total  time.Duration
	}{
		{"POST", "/api/call/platform.app.list", 30 * time.Second, 2 * time.Minute},
		{"POST", "/mcp/platform", 30 * time.Second, 2 * time.Minute},
		{"POST", "/auth/login", 30 * time.Second, 2 * time.Minute},
		{"PUT", "/files/crm/0190a3b0-0000-7000-8000-000000000001", 60 * time.Second, 0},
		{"PUT", "/agent/files/upload/abc", 60 * time.Second, 0},
	}
	for _, c := range cases {
		idle, total := bodyReadPolicy(httptest.NewRequest(c.method, c.path, nil))
		if idle != c.idle || total != c.total {
			t.Errorf("%s %s: idle=%v total=%v，期望 %v/%v", c.method, c.path, idle, total, c.idle, c.total)
		}
	}
}

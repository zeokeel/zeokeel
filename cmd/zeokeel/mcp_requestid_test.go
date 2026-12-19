package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zeokeel/zeokeel/internal/obs"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// MCP 通道的调用记录与错误编号用访问日志的同一请求 ID（ADR-467）。
func TestMCPRequestIDShared(t *testing.T) {
	var got string
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = registry.RequestInfoFrom(r.Context()).RequestID
	})
	h := obs.HTTPMiddleware(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, withRegistryRequestInfo(inner))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp/apps/crm", nil)
	req.Header.Set("X-Request-Id", "req-mcp-1")
	h.ServeHTTP(rec, req)
	if got != "req-mcp-1" || rec.Header().Get("X-Request-Id") != "req-mcp-1" {
		t.Fatalf("registry 请求 ID = %q，响应头 = %q", got, rec.Header().Get("X-Request-Id"))
	}
}

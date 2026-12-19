package main

import (
	"net/http"

	"github.com/zeokeel/zeokeel/internal/obs"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// withRegistryRequestInfo 把访问日志中间件生成的请求 ID 交给 registry（MCP 通道没有经过 httpapi.guard），
// 使 call_log.trace_id 与错误编号和访问日志一致（ADR-467）。
func withRegistryRequestInfo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id := obs.RequestIDFrom(r.Context()); id != "" && registry.RequestInfoFrom(r.Context()).RequestID == "" {
			r = r.WithContext(registry.WithRequestInfo(r.Context(), registry.RequestInfo{RequestID: id}))
		}
		next.ServeHTTP(w, r)
	})
}

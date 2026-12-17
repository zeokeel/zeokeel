package contract

import (
	"context"
	"net/http"
)

// TokenVerifier 校验 Bearer token（oauth 实现，httpapi、mcpserver 使用；规格第 3.3 节规则 4）。
// resource 为本次请求的规范资源 URI（RFC 8707 aud）。
type TokenVerifier interface {
	VerifyBearer(ctx context.Context, token, resource string) (*Principal, error)
}

// SessionVerifier 校验浏览器会话（auth 实现）。
type SessionVerifier interface {
	VerifySession(r *http.Request) (*Principal, error)
}

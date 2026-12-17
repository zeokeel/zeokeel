package oauth

import (
	"net/http"
	"strconv"
	"time"

	"golang.org/x/time/rate"

	"github.com/zeokeel/zeokeel/internal/httpx"
)

// 动态客户端注册的按 IP 限流（与 auth 的登录限流相同的进程内令牌桶，第 9.3.1 节）。
const (
	DefaultRegisterRate  = rate.Limit(1.0 / 3) // 20 次/分钟
	DefaultRegisterBurst = 30
)

// limitRegister 超出频率时返回 429（RFC 6585），带 Retry-After；返回 false 表示已拒绝。
func (s *Server) limitRegister(w http.ResponseWriter, r *http.Request) bool {
	ok, wait := s.regLimiter.Allow(httpx.ClientIP(r, s.o.TrustedProxies), s.now())
	if ok {
		return true
	}
	secs := int((wait + time.Second - 1) / time.Second)
	w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write([]byte(`{"error":"rate_limited","error_description":"请求过于频繁，请稍后再试"}`))
	return false
}

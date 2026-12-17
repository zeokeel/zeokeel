package auth

import (
	"net/http"
	"strconv"
	"time"

	"golang.org/x/time/rate"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/httpx"
)

// 登录限流（第 16.1 节 "暴力破解：登录失败锁定；限流；MFA"）：按客户端 IP 的令牌桶，进程内计数。
// 与第 9.2.1 节按用户名的失败锁定互补：锁定防止针对单个账号的猜测，限流防止单个来源对大量账号的猜测。
const (
	DefaultLoginRate  = rate.Limit(1.0 / 3) // 每 3 秒补充 1 次（20 次/分钟）
	DefaultLoginBurst = 30
)

// limited 对认证端点按 IP 限流，超出时返回 429 rate_limited（带 retryAfterMs 与 Retry-After）。
func (s *Service) limited(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok, wait := s.limiter.Allow(httpx.ClientIP(r, s.o.TrustedProxies), s.now())
		if !ok {
			e := contract.Errorf(contract.CodeRateLimited, "请求过于频繁，请稍后再试")
			e.Retryable = true
			e.RetryAfterMs = wait.Milliseconds()
			secs := int((wait + time.Second - 1) / time.Second)
			w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
			writeErr(w, e)
			return
		}
		h(w, r)
	}
}

package auth

import (
	"net/http"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestLoginRateLimitIntegration(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.LoginRate = rate.Every(time.Minute); o.LoginBurst = 3 })
	u := e.newUser()
	for i := 0; i < 3; i++ {
		if r := e.login(u, "wrong-password"); r.status != 401 {
			t.Fatalf("第 %d 次: %+v", i, r)
		}
	}
	r := e.login(u, u.password)
	if r.status != 429 || r.body["code"] != "rate_limited" || r.body["retryAfterMs"] == nil {
		t.Fatalf("超出频率应 429: %+v", r)
	}
	// 其他 /auth 端点共用同一个按 IP 的限额
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": "1"}); r.status != 429 {
		t.Fatalf("/auth/mfa 同样限流: %+v", r)
	}
	// 读取会话、登出不限流
	if r := e.do(http.MethodGet, "/auth/session", nil); r.status != 401 {
		t.Fatalf("/auth/session 不限流: %+v", r)
	}
	e.advance(time.Minute)
	if r := e.login(u, u.password); r.status != 200 {
		t.Fatalf("恢复后可以登录: %+v", r)
	}
}

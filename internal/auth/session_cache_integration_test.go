package auth

import (
	"net/http"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 浏览器会话校验进程内短缓存（ADR-251，性能建议 1）：命中时不访问数据库；auth_revoked、登出、到期都会失效。
func TestSessionCache(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.SessionCacheTTL = 5 * time.Second })
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	if _, err := e.verify(c, http.MethodGet); err != nil {
		t.Fatal(err)
	}
	// 直接删库里的会话：缓存期内仍命中（不访问数据库）
	e.exec(`DELETE FROM platform.web_session WHERE id_hash = $1`, hashID(c.Value))
	if _, err := e.verify(c, http.MethodGet); err != nil {
		t.Fatalf("缓存期内应命中: %v", err)
	}
	// 超过 TTL：重新读库 → 已删除 → 401
	e.advance(6 * time.Second)
	if _, err := e.verify(c, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("缓存到期后应重新校验: %v", err)
	}

	// auth_revoked 立即失效该用户的缓存
	c2 := e.login(u, u.password).cookie(CookieName)
	if _, err := e.verify(c2, http.MethodGet); err != nil {
		t.Fatal(err)
	}
	e.exec(`DELETE FROM platform.web_session WHERE id_hash = $1`, hashID(c2.Value))
	e.svc.HandleEvent(store.Event{Type: store.EventAuthRevoked, User: u.id.String()})
	if _, err := e.verify(c2, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("auth_revoked 后应立即失效: %v", err)
	}

	// 登出清除本实例缓存
	c3 := e.login(u, u.password).cookie(CookieName)
	if _, err := e.verify(c3, http.MethodGet); err != nil {
		t.Fatal(err)
	}
	if res := e.do(http.MethodPost, "/auth/logout", nil, c3); res.status >= 300 {
		t.Fatalf("登出失败: %+v", res)
	}
	if _, err := e.verify(c3, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("登出后应立即失效: %v", err)
	}
}

// 默认（未配置 TTL）不缓存：既有语义不变。
func TestSessionCacheDisabledByDefault(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	if _, err := e.verify(c, http.MethodGet); err != nil {
		t.Fatal(err)
	}
	e.exec(`DELETE FROM platform.web_session WHERE id_hash = $1`, hashID(c.Value))
	if _, err := e.verify(c, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("未开启缓存时应立即失效: %v", err)
	}
}

// 会话校验在 Principal 中带上当前会话的 id_hash（ADR-292 "当前设备"），缓存命中时同样带上。
func TestVerifySessionCarriesSessionHash(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.SessionCacheTTL = 5 * time.Second })
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	for i := 0; i < 2; i++ {
		p, err := e.verify(c, http.MethodGet)
		if err != nil {
			t.Fatal(err)
		}
		if p.SessionHash != hashID(c.Value) {
			t.Fatalf("第 %d 次 SessionHash = %q", i+1, p.SessionHash)
		}
	}
}

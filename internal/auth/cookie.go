package auth

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/httpx"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// CookieName 是会话 Cookie（第 9.2 节）。
var CookieName = "__Host-" + brand.ID + "_sid"

var mfaCookieName = "__Host-" + brand.ID + "_mfa"

// 纯 HTTP 访问用的 Cookie 名（ADR-521）：浏览器只在安全上下文（https 或 localhost）接受 __Host- 与 Secure，
// public_url 为 http 的站点经内网 IP / 主机名访问时改用不带前缀的同名 Cookie。
var (
	plainCookieName    = brand.ID + "_sid"
	plainMFACookieName = brand.ID + "_mfa"
)

// plainHTTP 报告本请求是否用不带 __Host- 与 Secure 的 Cookie：只在 public_url 为 http、且请求不是安全上下文时。
// public_url 为 https 的站点不降级（纯 HTTP 访问无法登录，应改用 https 地址）。
func (s *Service) plainHTTP(r *http.Request) bool {
	if !s.httpSite {
		return false
	}
	_, secure := httpx.RequestOrigin(r, s.o.TrustedProxies)
	return !secure
}

// sessionCookieValue 读取本请求对应的会话 Cookie。安全上下文只认 __Host- Cookie：
// 不带前缀的 Cookie 可以被纯 HTTP 响应种入，不能在 https 下当作会话。
func (s *Service) sessionCookieValue(r *http.Request) string {
	name := CookieName
	if s.plainHTTP(r) {
		name = plainCookieName
	}
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

func (s *Service) mfaCookie(r *http.Request) string {
	if s.plainHTTP(r) {
		return plainMFACookieName
	}
	return mfaCookieName
}

func (s *Service) cookie(r *http.Request, secureName, plainName, value string, sameSite http.SameSite, maxAge int) *http.Cookie {
	if s.plainHTTP(r) {
		return &http.Cookie{Name: plainName, Value: value, Path: "/", HttpOnly: true, SameSite: sameSite, MaxAge: maxAge}
	}
	return &http.Cookie{Name: secureName, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: sameSite, MaxAge: maxAge}
}

func (s *Service) setSessionCookie(w http.ResponseWriter, r *http.Request, value string) {
	http.SetCookie(w, s.cookie(r, CookieName, plainCookieName, value, http.SameSiteLaxMode, 0))
}

func (s *Service) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, s.cookie(r, CookieName, plainCookieName, "", http.SameSiteLaxMode, -1))
}

func (s *Service) setMFACookie(w http.ResponseWriter, r *http.Request, value string, maxAge time.Duration) {
	http.SetCookie(w, s.cookie(r, mfaCookieName, plainMFACookieName, value, http.SameSiteStrictMode, int(maxAge/time.Second)))
}

func (s *Service) clearMFACookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, s.cookie(r, mfaCookieName, plainMFACookieName, "", http.SameSiteStrictMode, -1))
}

// mfaPurpose 是 TOTP 第二步临时 Cookie 的签名用途标签。
const mfaPurpose crypto.Purpose = "auth_mfa"

// mfaState 是密码已验证、等待 TOTP 的登录状态（签名 Cookie，5 分钟）。
type mfaState struct {
	UserID   string `json:"u"`
	Username string `json:"n"`
	Expires  int64  `json:"e"`
}

func signMFA(signer *crypto.Signer, st mfaState) string {
	b, _ := json.Marshal(st)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(signer.Sign(mfaPurpose, b))
}

func verifyMFA(signer *crypto.Signer, tok string, now time.Time) (mfaState, bool) {
	p, m, ok := strings.Cut(tok, ".")
	if !ok {
		return mfaState{}, false
	}
	b, err1 := base64.RawURLEncoding.DecodeString(p)
	mac, err2 := base64.RawURLEncoding.DecodeString(m)
	if err1 != nil || err2 != nil || !signer.Verify(mfaPurpose, b, mac) {
		return mfaState{}, false
	}
	var st mfaState
	if json.Unmarshal(b, &st) != nil || st.Expires <= now.Unix() {
		return mfaState{}, false
	}
	return st, true
}

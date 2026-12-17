package auth

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/crypto"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// CookieName 是会话 Cookie（第 9.2 节）。
var CookieName = "__Host-" + brand.ID + "_sid"

var mfaCookieName = "__Host-" + brand.ID + "_mfa"

func setSessionCookie(w http.ResponseWriter, value string) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

func setMFACookie(w http.ResponseWriter, value string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: mfaCookieName, Value: value, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(maxAge / time.Second)})
}

func clearMFACookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: mfaCookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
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

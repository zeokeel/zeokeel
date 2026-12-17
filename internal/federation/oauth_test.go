package federation

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

func TestPKCE(t *testing.T) {
	v, c := newPKCE()
	if len(v) < 43 {
		t.Fatalf("verifier 太短: %d", len(v))
	}
	sum := sha256.Sum256([]byte(v))
	if c != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Fatal("challenge 必须是 S256")
	}
	v2, _ := newPKCE()
	if v == v2 {
		t.Fatal("verifier 必须随机")
	}
}

func TestAuthorizeURL(t *testing.T) {
	a := AuthConfig{Type: AuthOAuth2, AuthorizationEndpoint: "https://idp.example.com/authorize?tenant=1", ClientID: "cid", Scopes: []string{"read", "write"}}
	s, err := authorizeURL(a, "https://paas.example.com/federation/callback", "st", "ch", "https://mcp.example.com/mcp")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(s)
	q := u.Query()
	want := map[string]string{"response_type": "code", "client_id": "cid", "redirect_uri": "https://paas.example.com/federation/callback",
		"state": "st", "code_challenge": "ch", "code_challenge_method": "S256", "scope": "read write",
		"resource": "https://mcp.example.com/mcp", "tenant": "1"}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("%s = %q，期望 %q", k, q.Get(k), v)
		}
	}
}

// fakeIdP 是外部授权服务器的令牌端点。
type fakeIdP struct {
	srv   *httptest.Server
	mu    sync.Mutex
	forms []url.Values
	// invalid 为 true 时一律返回 invalid_grant。
	invalid bool
	n       int
}

func newFakeIdP(t *testing.T) *fakeIdP {
	f := &fakeIdP{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.forms = append(f.forms, r.PostForm)
		f.n++
		n := f.n
		invalid := f.invalid
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if invalid {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at" + string(rune('0'+n)), "refresh_token": "rt" + string(rune('0'+n)),
			"token_type": "Bearer", "expires_in": 3600})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIdP) lastForm() url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.forms[len(f.forms)-1]
}

func TestExchangeAndRefresh(t *testing.T) {
	idp := newFakeIdP(t)
	a := AuthConfig{Type: AuthOAuth2, TokenEndpoint: idp.srv.URL + "/token", ClientID: "cid"}
	tok, err := exchangeCode(context.Background(), testDoer(t), a, "sec", "code1", "ver", "https://p/cb", "https://mcp/")
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "at1" || tok.RefreshToken != "rt1" || tok.ExpiresIn != 3600 {
		t.Fatalf("%+v", tok)
	}
	f := idp.lastForm()
	if f.Get("grant_type") != "authorization_code" || f.Get("code") != "code1" || f.Get("code_verifier") != "ver" ||
		f.Get("client_id") != "cid" || f.Get("client_secret") != "sec" || f.Get("redirect_uri") != "https://p/cb" || f.Get("resource") != "https://mcp/" {
		t.Fatalf("表单 %v", f)
	}
	tok, err = refreshToken(context.Background(), testDoer(t), a, "", "rt1", "https://mcp/")
	if err != nil || tok.AccessToken != "at2" {
		t.Fatalf("%+v %v", tok, err)
	}
	f = idp.lastForm()
	if f.Get("grant_type") != "refresh_token" || f.Get("refresh_token") != "rt1" || f.Has("client_secret") {
		t.Fatalf("表单 %v", f)
	}
	idp.invalid = true
	if _, err := refreshToken(context.Background(), testDoer(t), a, "", "rt1", "https://mcp/"); !errors.Is(err, errInvalidGrant) {
		t.Fatalf("应为 invalid_grant: %v", err)
	}
}

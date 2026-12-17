package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakeBackend struct {
	env     contract.Env
	app     string
	name    string
	req     *InboundRequest
	resp    *InboundResponse
	err     error
	ip      string
	body    string
	token   string
	called  string
	pubResp any
}

func (f *fakeBackend) Inbound(_ context.Context, env contract.Env, app, name string, req *InboundRequest) (*InboundResponse, error) {
	f.called, f.env, f.app, f.name, f.req = "inbound", env, app, name, req
	if f.err != nil {
		return nil, f.err
	}
	return f.resp, nil
}

func (f *fakeBackend) public(kind, app, form string, in json.RawMessage, ip string) (any, error) {
	f.called, f.app, f.name, f.body, f.ip = kind, app, form, string(in), ip
	if f.err != nil {
		return nil, f.err
	}
	return f.pubResp, nil
}

func (f *fakeBackend) PublicForm(_ context.Context, app, form, ip string) (any, error) {
	return f.public("form", app, form, nil, ip)
}
func (f *fakeBackend) PublicCode(_ context.Context, app, form string, in json.RawMessage, ip string) (any, error) {
	return f.public("code", app, form, in, ip)
}
func (f *fakeBackend) PublicUpload(_ context.Context, app, form string, in json.RawMessage, ip string) (any, error) {
	return f.public("upload", app, form, in, ip)
}
func (f *fakeBackend) PublicSubmit(_ context.Context, app, form string, in json.RawMessage, ip string) (any, error) {
	return f.public("submit", app, form, in, ip)
}
func (f *fakeBackend) PublicStatus(_ context.Context, token, ip string) (any, error) {
	f.called, f.token, f.ip = "status", token, ip
	if f.err != nil {
		return nil, f.err
	}
	return f.pubResp, nil
}

func newExt(t *testing.T, b *fakeBackend, mod func(*ExternalOptions)) *External {
	t.Helper()
	o := ExternalOptions{Backend: b}
	if mod != nil {
		mod(&o)
	}
	h, err := NewExternal(o)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestExternalInboundRouting(t *testing.T) {
	b := &fakeBackend{resp: &InboundResponse{Status: 202, Body: map[string]any{"ignored": true}}}
	h := newExt(t, b, nil)
	r := httptest.NewRequest("POST", "/hooks/itsm/gitlab_issue?x=1&x=2&y=3", strings.NewReader(`{"a":1}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Gitlab-Token", "t")
	r.Header.Add("X-Multi", "a")
	r.Header.Add("X-Multi", "b")
	r.RemoteAddr = "10.0.0.9:5555"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 202 || !strings.Contains(w.Body.String(), `"ignored":true`) {
		t.Fatalf("响应 %d %s", w.Code, w.Body)
	}
	if b.app != "itsm" || b.name != "gitlab_issue" || b.env != contract.EnvProd {
		t.Fatalf("路由 %s %s %s", b.app, b.name, b.env)
	}
	q := b.req
	if q.Method != "POST" || q.ContentType != "application/json" || q.RemoteIP != "10.0.0.9" || string(q.Body) != `{"a":1}` {
		t.Fatalf("请求 %+v", q)
	}
	if q.Headers["x-gitlab-token"] != "t" || q.Headers["x-multi"] != "a, b" || q.Query["x"] != "1" || q.Query["y"] != "3" {
		t.Fatalf("头或查询 %+v %+v", q.Headers, q.Query)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("应 no-store")
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/hooks/itsm/gitlab_issue/test", strings.NewReader(`{}`)))
	if b.env != contract.EnvTest || b.name != "gitlab_issue" {
		t.Fatalf("测试版端点 %s %s", b.env, b.name)
	}

	for _, p := range []string{"/hooks/Bad/x", "/hooks/itsm/", "/hooks/itsm/x/y", "/hooks/itsm/x/test/1"} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", p, strings.NewReader(`{}`)))
		if w.Code != 404 {
			t.Errorf("%s 应 404，得到 %d", p, w.Code)
		}
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/hooks/itsm/x", nil))
	if w.Code != 405 {
		t.Errorf("GET 应 405，得到 %d", w.Code)
	}
}

func TestExternalInboundBodyLimitAndErrors(t *testing.T) {
	b := &fakeBackend{resp: &InboundResponse{Status: 200, Body: map[string]any{"ok": true}}}
	h := newExt(t, b, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/hooks/itsm/x", strings.NewReader(strings.Repeat("a", MaxExternalBodyBytes+1))))
	if w.Code != 413 || b.called != "" {
		t.Fatalf("超过 1 MiB 应 413 且不调用后端：%d %s", w.Code, b.called)
	}
	b.err = contract.Errorf(contract.CodeUnauthenticated, "签名不匹配")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/hooks/itsm/x", strings.NewReader(`{}`)))
	var ce contract.Error
	_ = json.Unmarshal(w.Body.Bytes(), &ce)
	if w.Code != 401 || ce.Code != contract.CodeUnauthenticated || w.Header().Get("X-Request-Id") == "" {
		t.Fatalf("错误结构 %d %s", w.Code, w.Body)
	}
	e := contract.Errorf(contract.CodeRateLimited, "过快")
	e.RetryAfterMs = 1500
	b.err = e
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/hooks/itsm/x", strings.NewReader(`{}`)))
	if w.Code != 429 || w.Header().Get("Retry-After") != "2" {
		t.Fatalf("限流 %d %q", w.Code, w.Header().Get("Retry-After"))
	}
}

func TestExternalPublicRoutes(t *testing.T) {
	b := &fakeBackend{pubResp: map[string]any{"title": "报修"}}
	h := newExt(t, b, func(o *ExternalOptions) {
		o.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		r.RemoteAddr = "10.0.0.1:1"
		r.Header.Set("X-Forwarded-For", "203.0.113.7, 10.0.0.2")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	cases := []struct{ method, path, body, kind string }{
		{"GET", "/api/public/forms/itsm/repair", "", "form"},
		{"POST", "/api/public/forms/itsm/repair", `{"values":{}}`, "submit"},
		{"POST", "/api/public/forms/itsm/repair/code", `{"email":"a@b.c"}`, "code"},
		{"POST", "/api/public/forms/itsm/repair/upload", `{"name":"a.png"}`, "upload"},
	}
	for _, c := range cases {
		b.called = ""
		w := do(c.method, c.path, c.body)
		if w.Code != 200 || b.called != c.kind || b.app != "itsm" || b.name != "repair" || b.ip != "203.0.113.7" || b.body != c.body {
			t.Fatalf("%s %s：%d %s %+v", c.method, c.path, w.Code, w.Body, b)
		}
	}
	w := do("GET", "/api/public/status/tok.abc-_", "")
	if w.Code != 200 || b.called != "status" || b.token != "tok.abc-_" {
		t.Fatalf("status %d %+v", w.Code, b)
	}
	if w := do("POST", "/api/public/forms/itsm/repair", `not json`); w.Code != 400 {
		t.Fatalf("非 JSON 应 400：%d", w.Code)
	}
	if w := do("GET", "/api/public/forms/itsm", ""); w.Code != 404 {
		t.Fatalf("不完整路径应 404：%d", w.Code)
	}
}

func TestExternalPublicRateLimit(t *testing.T) {
	b := &fakeBackend{pubResp: map[string]any{}}
	now := time.Unix(1000, 0)
	h := newExt(t, b, func(o *ExternalOptions) {
		o.PublicRate, o.PublicBurst = 1.0/60, 2
		o.Now = func() time.Time { return now }
	})
	get := func(ip string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/public/forms/itsm/repair", nil)
		r.RemoteAddr = ip + ":1"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for i := 0; i < 2; i++ {
		if w := get("198.51.100.1"); w.Code != 200 {
			t.Fatalf("第 %d 次应通过：%d", i, w.Code)
		}
	}
	w := get("198.51.100.1")
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("突发用尽应 429：%d", w.Code)
	}
	if w := get("198.51.100.2"); w.Code != 200 {
		t.Fatal("其他 IP 不受影响")
	}
	now = now.Add(61 * time.Second)
	if w := get("198.51.100.1"); w.Code != 200 {
		t.Fatal("补充后应通过")
	}
}

package mcpserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestScopeSatisfied(t *testing.T) {
	cases := []struct {
		granted  []string
		required []string
		want     bool
	}{
		{[]string{"app:crm:read"}, []string{"app:crm:read"}, true},
		{[]string{"app:crm:write"}, []string{"app:crm:read"}, true}, // write 包含 read
		{[]string{"app:crm:admin"}, []string{"app:crm:write"}, true},
		{[]string{"app:crm:admin"}, []string{"app:crm:read"}, true},
		{[]string{"app:crm:read"}, []string{"app:crm:write"}, false},
		{[]string{"app:erp:admin"}, []string{"app:crm:read"}, false},
		{[]string{"platform:write"}, []string{"platform:admin"}, false},
		{[]string{"platform:read"}, []string{"platform:write", "platform:admin"}, false},
		{[]string{"platform:write"}, []string{"platform:write", "platform:admin"}, true}, // 满足其一即可
		{nil, []string{"platform:read"}, false},
		{[]string{"offline_access"}, []string{"offline_access"}, true},
	}
	for _, c := range cases {
		if got := scopeSatisfied(c.granted, c.required); got != c.want {
			t.Errorf("scopeSatisfied(%v, %v) = %v, want %v", c.granted, c.required, got, c.want)
		}
	}
}

func TestWeakestScope(t *testing.T) {
	if got := weakestScope([]string{"app:crm:admin", "app:crm:write"}); got != "app:crm:write" {
		t.Fatalf("got %q", got)
	}
	if got := weakestScope([]string{"platform:read"}); got != "platform:read" {
		t.Fatalf("got %q", got)
	}
}

func TestNormalizeURL(t *testing.T) {
	cases := map[string]string{
		"HTTPS://Example.COM:443/":          "https://example.com",
		"http://example.com:80/mcp/":        "http://example.com/mcp",
		"https://example.com:8443/mcp/Apps": "https://example.com:8443/mcp/Apps", // 路径大小写敏感
		"https://example.com":               "https://example.com",
	}
	for in, want := range cases {
		got, err := normalizeURL(in)
		if err != nil || got != want {
			t.Errorf("normalizeURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := normalizeURL("not a url"); err == nil {
		t.Error("expected error for relative URL")
	}
}

func TestOriginMiddleware(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	o, err := newOriginChecker("https://paas.example.com", []string{"https://Tools.Example.org:443"})
	if err != nil {
		t.Fatal(err)
	}
	h := o.wrap(ok)
	cases := map[string]int{
		"":                          204, // 非浏览器客户端
		"https://paas.example.com":  204, // public_url
		"https://tools.example.org": 204, // allowed_origins（归一化后比较）
		"https://evil.example.com":  403,
		"null":                      403,
		"http://paas.example.com":   403, // scheme 不同
	}
	for origin, want := range cases {
		r := httptest.NewRequest("POST", "/mcp/platform", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Origin %q: got %d want %d", origin, w.Code, want)
		}
	}
	// 任意访问地址（ADR-521）：Origin 等于请求自身的 origin 时放行
	r := httptest.NewRequest("POST", "/mcp/platform", nil)
	r.Host = "nas.lan:8080"
	r.Header.Set("Origin", "http://nas.lan:8080")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Errorf("请求自身的 origin 应放行: %d", w.Code)
	}
}

func TestStateCodec(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	c := stateCodec{signer: NewHMACSigner([]byte("k1"))}
	id := uuid.New()
	s, err := c.encode(id, now.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.decode(s, now)
	if err != nil || got != id {
		t.Fatalf("decode = %v, %v", got, err)
	}
	// 过期
	if _, err := c.decode(s, now.Add(11*time.Minute)); err == nil {
		t.Fatal("expired state accepted")
	}
	// 篡改
	parts := strings.SplitN(s, ".", 2)
	if _, err := c.decode(parts[0]+"x."+parts[1], now); err == nil {
		t.Fatal("tampered payload accepted")
	}
	if _, err := c.decode("garbage", now); err == nil {
		t.Fatal("garbage accepted")
	}
	// 其他密钥签名的不被接受；轮换时旧密钥仍可校验
	other := stateCodec{signer: NewHMACSigner([]byte("k2"))}
	if _, err := other.decode(s, now); err == nil {
		t.Fatal("state signed with another key accepted")
	}
	rotated := stateCodec{signer: NewHMACSigner([]byte("k2"), []byte("k1"))}
	if got, err := rotated.decode(s, now); err != nil || got != id {
		t.Fatalf("retiring key not accepted: %v", err)
	}
}

func TestTokenize(t *testing.T) {
	toks := defaultTokenize("Win 商机 opportunity_win")
	want := map[string]bool{"win": true, "商": true, "机": true, "商机": true, "opportunity": true}
	got := map[string]bool{}
	for _, tk := range toks {
		got[tk] = true
	}
	for w := range want {
		if !got[w] {
			t.Errorf("missing token %q in %v", w, toks)
		}
	}
}

func TestBM25Search(t *testing.T) {
	docs := []searchDoc{
		{key: "customer_query", text: "查询客户 列出客户记录"},
		{key: "opportunity_win", text: "赢单 将商机标记为赢单"},
		{key: "opportunity_query", text: "查询商机 列出商机记录"},
	}
	idx := newSearchIndex(docs, tokenizerAnalyzer{defaultTokenize})
	res := idx.search("商机赢单", 10)
	if len(res) == 0 || res[0] != "opportunity_win" {
		t.Fatalf("got %v", res)
	}
	for _, k := range res {
		if k == "customer_query" {
			t.Fatalf("irrelevant doc returned: %v", res)
		}
	}
	if res := idx.search("商机", 1); len(res) != 1 {
		t.Fatalf("limit not applied: %v", res)
	}
	// 空查询按名称顺序返回
	if res := idx.search("", 2); len(res) != 2 || res[0] != "customer_query" {
		t.Fatalf("empty query: %v", res)
	}
}

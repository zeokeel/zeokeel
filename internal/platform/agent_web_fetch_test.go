package platform

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// 网页读取（第 21.8.6 节，ADR-272）：不限制目标地址、重定向上限、大小上限、HTML 转文本、编码。

func fetchT(t *testing.T, raw string, maxBytes int64) (*webFetchPage, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return webFetch(ctx, newWebHTTPClient(5*time.Second), raw, maxBytes)
}

func TestWebFetchLoopbackAllowed(t *testing.T) {
	// httptest 监听 127.0.0.1：环回 / 内网地址按用户决定可以读取（ADR-272），与沙箱出网拦截无关。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("内网接口 OK"))
	}))
	defer srv.Close()
	p, err := fetchT(t, srv.URL+"/status", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != 200 || p.Text != "内网接口 OK" || p.Binary {
		t.Fatalf("page = %+v", p)
	}
}

func TestWebFetchSchemeOnlyHTTP(t *testing.T) {
	for _, u := range []string{"ftp://x/a", "file:///etc/passwd", "javascript:alert(1)", "not a url"} {
		if _, err := fetchT(t, u, 1<<20); err == nil {
			t.Fatalf("%s 应被拒绝", u)
		}
	}
}

func TestWebFetchRedirectLimit(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/r/", func(w http.ResponseWriter, r *http.Request) {
		var n int
		_, _ = fmt.Sscanf(r.URL.Path, "/r/%d", &n)
		if n == 0 {
			_, _ = w.Write([]byte("到了"))
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/r/%d", n-1), http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	p, err := fetchT(t, srv.URL+"/r/5", 1<<20)
	if err != nil || p.Text != "到了" || !strings.HasSuffix(p.URL, "/r/0") {
		t.Fatalf("5 次重定向应成功并给出最终地址：%+v %v", p, err)
	}
	if _, err := fetchT(t, srv.URL+"/r/6", 1<<20); err == nil || !strings.Contains(err.Error(), "重定向") {
		t.Fatalf("6 次重定向应失败：%v", err)
	}
}

func TestWebFetchSizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("a", 300_000)))
	}))
	defer srv.Close()
	p, err := fetchT(t, srv.URL, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Truncated || len(p.Text) != 100_000 {
		t.Fatalf("应截断到上限：truncated=%v len=%d", p.Truncated, len(p.Text))
	}
}

func TestWebFetchHTMLToMarkdown(t *testing.T) {
	page := `<!doctype html><html><head><title> 报销 制度 </title><style>.x{color:red}</style><script>alert("x")</script></head>
<body><nav><a href="/home">首页导航</a></nav>
<h1>差旅报销</h1><p>出差 <b>先审批</b>，再报销。详见 <a href="/rules?id=1">报销细则</a>。</p>
<ul><li>机票</li><li>酒店</li></ul>
<table><tr><th>城市</th><th>标准</th></tr><tr><td>北京</td><td>500</td></tr></table>
<pre>code  line</pre>
<footer>版权所有</footer></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()
	p, err := fetchT(t, srv.URL+"/doc", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "报销 制度" {
		t.Fatalf("标题 = %q", p.Title)
	}
	for _, want := range []string{"# 差旅报销", "出差 先审批，再报销。", "[报销细则](" + srv.URL + "/rules?id=1)", "- 机票", "- 酒店", "| 城市 | 标准 |", "| --- | --- |", "| 北京 | 500 |", "code  line"} {
		if !strings.Contains(p.Text, want) {
			t.Fatalf("正文缺少 %q：\n%s", want, p.Text)
		}
	}
	for _, bad := range []string{"alert", "color:red", "首页导航", "版权所有"} {
		if strings.Contains(p.Text, bad) {
			t.Fatalf("正文不应包含 %q：\n%s", bad, p.Text)
		}
	}
}

func TestWebFetchGBK(t *testing.T) {
	gbk, _ := simplifiedchinese.GBK.NewEncoder().String(`<html><head><meta charset="gbk"><title>中文标题</title></head><body><p>正文内容</p></body></html>`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hdr" {
			w.Header().Set("Content-Type", "text/html; charset=GBK")
		} else {
			w.Header().Set("Content-Type", "text/html")
		}
		_, _ = w.Write([]byte(gbk))
	}))
	defer srv.Close()
	for _, path := range []string{"/hdr", "/meta"} {
		p, err := fetchT(t, srv.URL+path, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if p.Title != "中文标题" || !strings.Contains(p.Text, "正文内容") {
			t.Fatalf("%s：GBK 应正确解码：%+v", path, p)
		}
	}
}

func TestWebFetchJSONAndBinary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/j":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"a":1}`))
		case "/pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7 binary"))
		case "/404":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(404)
			_, _ = w.Write([]byte("没有这个页面"))
		}
	}))
	defer srv.Close()
	p, err := fetchT(t, srv.URL+"/j", 1<<20)
	if err != nil || p.Text != `{"a":1}` || p.Binary {
		t.Fatalf("JSON 原样：%+v %v", p, err)
	}
	p, err = fetchT(t, srv.URL+"/pdf", 1<<20)
	if err != nil || !p.Binary || p.Size != int64(len("%PDF-1.7 binary")) || p.Text != "" || p.ContentType != "application/pdf" {
		t.Fatalf("PDF 应返回类型与大小：%+v %v", p, err)
	}
	p, err = fetchT(t, srv.URL+"/404", 1<<20)
	if err != nil || p.Status != 404 || p.Text != "没有这个页面" {
		t.Fatalf("4xx 照常返回状态码与正文：%+v %v", p, err)
	}
}

func TestWebFetchClientUsesProxyEnv(t *testing.T) {
	c := newWebHTTPClient(time.Second)
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.Proxy == nil {
		t.Fatal("应遵从部署的 HTTP 代理环境变量（Proxy = ProxyFromEnvironment）")
	}
}

func TestWebPageSlice(t *testing.T) {
	text := strings.Repeat("中", 25)
	chunk, next, total := webPageSlice(text, 0, 10)
	if [...]int{len([]rune(chunk)), next, total} != [...]int{10, 10, 25} {
		t.Fatalf("第一页：%d %d %d", len([]rune(chunk)), next, total)
	}
	chunk, next, _ = webPageSlice(text, 20, 10)
	if len([]rune(chunk)) != 5 || next != 0 {
		t.Fatalf("最后一页应无 next：%d %d", len([]rune(chunk)), next)
	}
	chunk, next, _ = webPageSlice(text, 100, 10)
	if chunk != "" || next != 0 {
		t.Fatalf("越界偏移：%q %d", chunk, next)
	}
}

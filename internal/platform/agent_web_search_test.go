package platform

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 联网搜索适配器（第 21.8.6 节，ADR-271）：各服务的请求格式与结果解析用 httptest 桩验证。

type capturedReq struct {
	Method string
	Path   string
	Query  map[string]string
	Header http.Header
	Body   map[string]any
}

func searchStub(t *testing.T, status int, resp string, got *capturedReq) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Method, got.Path, got.Header = r.Method, r.URL.Path, r.Header.Clone()
		got.Query = map[string]string{}
		for k := range r.URL.Query() {
			got.Query[k] = r.URL.Query().Get(k)
		}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			_ = json.Unmarshal(b, &got.Body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, resp)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func runSearch(t *testing.T, cfg WebSearchConfig, key, q string, n int) ([]WebSearchResult, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return webSearch(ctx, &http.Client{}, cfg, key, q, n)
}

func TestWebSearchSearXNG(t *testing.T) {
	var got capturedReq
	srv := searchStub(t, 200, `{"results":[{"title":"报销 <b>政策</b>","url":"https://a.example/1","content":"第一条 &amp; 摘要","publishedDate":"2026-12-01T00:00:00"},{"title":"二","url":"https://a.example/2","content":"x"},{"title":"三","url":"https://a.example/3","content":"y"}]}`, &got)
	res, err := runSearch(t, WebSearchConfig{Enabled: true, Provider: "searxng", Endpoint: srv.URL, Language: "zh-CN"}, "", "报销政策", 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodGet || got.Path != "/search" || got.Query["q"] != "报销政策" || got.Query["format"] != "json" || got.Query["language"] != "zh-CN" {
		t.Fatalf("请求 = %+v", got)
	}
	if len(res) != 2 {
		t.Fatalf("应按条数截断为 2，得到 %d", len(res))
	}
	if res[0].Title != "报销 政策" || res[0].URL != "https://a.example/1" || res[0].Snippet != "第一条 & 摘要" || res[0].PublishedAt != "2026-12-01T00:00:00" {
		t.Fatalf("结果 = %+v", res[0])
	}
}

func TestWebSearchSearXNGEndpointWithSearchPath(t *testing.T) {
	var got capturedReq
	srv := searchStub(t, 200, `{"results":[]}`, &got)
	if _, err := runSearch(t, WebSearchConfig{Provider: "searxng", Endpoint: srv.URL + "/search"}, "", "q", 5); err != nil {
		t.Fatal(err)
	}
	if got.Path != "/search" {
		t.Fatalf("不应重复拼接 /search：%s", got.Path)
	}
}

func TestWebSearchBing(t *testing.T) {
	var got capturedReq
	srv := searchStub(t, 200, `{"webPages":{"value":[{"name":"Bing 一","url":"https://b.example/1","snippet":"摘要一","datePublished":"2026-11-30T08:00:00.0000000Z"}]}}`, &got)
	res, err := runSearch(t, WebSearchConfig{Provider: "bing", Endpoint: srv.URL + "/v7.0/search", Language: "zh-CN", Region: "CN"}, "bing-key", "天气", 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("Ocp-Apim-Subscription-Key") != "bing-key" || got.Query["q"] != "天气" || got.Query["count"] != "3" || got.Query["mkt"] != "zh-CN" {
		t.Fatalf("请求 = %+v", got)
	}
	if len(res) != 1 || res[0].Title != "Bing 一" || res[0].Snippet != "摘要一" || res[0].PublishedAt == "" {
		t.Fatalf("结果 = %+v", res)
	}
}

func TestWebSearchBrave(t *testing.T) {
	var got capturedReq
	srv := searchStub(t, 200, `{"web":{"results":[{"title":"Brave 一","url":"https://c.example/1","description":"<strong>描述</strong>","page_age":"2026-12-02T00:00:00"}]}}`, &got)
	res, err := runSearch(t, WebSearchConfig{Provider: "brave", Endpoint: srv.URL, Language: "zh-hans", Region: "CN"}, "brave-key", "q1", 4)
	if err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("X-Subscription-Token") != "brave-key" || got.Query["q"] != "q1" || got.Query["count"] != "4" || got.Query["country"] != "CN" || got.Query["search_lang"] != "zh-hans" {
		t.Fatalf("请求 = %+v", got)
	}
	if len(res) != 1 || res[0].Snippet != "描述" || res[0].PublishedAt != "2026-12-02T00:00:00" {
		t.Fatalf("结果 = %+v", res)
	}
}

func TestWebSearchTavily(t *testing.T) {
	var got capturedReq
	srv := searchStub(t, 200, `{"results":[{"title":"T1","url":"https://d.example/1","content":"内容","published_date":"2026-12-03"}]}`, &got)
	res, err := runSearch(t, WebSearchConfig{Provider: "tavily", Endpoint: srv.URL}, "tvly-key", "q2", 5)
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodPost || got.Header.Get("Authorization") != "Bearer tvly-key" || got.Body["query"] != "q2" || got.Body["max_results"] != float64(5) {
		t.Fatalf("请求 = %+v", got)
	}
	if len(res) != 1 || res[0].Title != "T1" || res[0].PublishedAt != "2026-12-03" {
		t.Fatalf("结果 = %+v", res)
	}
}

func TestWebSearchBocha(t *testing.T) {
	var got capturedReq
	srv := searchStub(t, 200, `{"code":200,"data":{"webPages":{"value":[{"name":"博查一","url":"https://e.example/1","snippet":"片段","summary":"更长的摘要","datePublished":"2026-12-04T10:00:00+08:00"}]}}}`, &got)
	res, err := runSearch(t, WebSearchConfig{Provider: "bocha", Endpoint: srv.URL}, "bocha-key", "q3", 6)
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodPost || got.Header.Get("Authorization") != "Bearer bocha-key" || got.Body["query"] != "q3" || got.Body["count"] != float64(6) {
		t.Fatalf("请求 = %+v", got)
	}
	if len(res) != 1 || res[0].Title != "博查一" || res[0].Snippet != "更长的摘要" {
		t.Fatalf("结果 = %+v", res)
	}
}

func TestWebSearchCustomGET(t *testing.T) {
	var got capturedReq
	srv := searchStub(t, 200, `{"data":{"items":[{"t":"自定义一","link":"https://f.example/1","desc":"说明","meta":{"date":"2026-12-05"}},{"t":"无链接"}]}}`, &got)
	cfg := WebSearchConfig{Provider: "custom", Custom: &WebSearchCustom{
		Method: "GET", URLTemplate: srv.URL + "/api?kw={query}&n={count}&lang={language}",
		Headers: "X-Token: {apiKey}\nX-Fixed: 1", ResultsPath: "data.items",
		TitleField: "t", URLField: "link", SnippetField: "desc", DateField: "meta.date",
	}, Language: "zh"}
	res, err := runSearch(t, cfg, "ck", "a&b 中文", 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.Query["kw"] != "a&b 中文" || got.Query["n"] != "3" || got.Query["lang"] != "zh" || got.Header.Get("X-Token") != "ck" || got.Header.Get("X-Fixed") != "1" {
		t.Fatalf("请求 = %+v", got)
	}
	if len(res) != 1 || res[0].Title != "自定义一" || res[0].PublishedAt != "2026-12-05" {
		t.Fatalf("结果（无链接的条目应丢弃）= %+v", res)
	}
}

func TestWebSearchCustomPOSTBodyEscaped(t *testing.T) {
	var got capturedReq
	srv := searchStub(t, 200, `{"results":[{"title":"x","url":"https://g.example/1"}]}`, &got)
	cfg := WebSearchConfig{Provider: "custom", Custom: &WebSearchCustom{
		Method: "POST", URLTemplate: srv.URL + "/s", BodyTemplate: `{"q":"{query}","size":{count}}`,
		ResultsPath: "results", TitleField: "title", URLField: "url",
	}}
	if _, err := runSearch(t, cfg, "", `含"引号`, 2); err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodPost || got.Body["q"] != `含"引号` || got.Body["size"] != float64(2) {
		t.Fatalf("请求 = %+v", got)
	}
}

func TestWebSearchErrors(t *testing.T) {
	var got capturedReq
	srv := searchStub(t, 401, `{"error":"bad key"}`, &got)
	_, err := runSearch(t, WebSearchConfig{Provider: "brave", Endpoint: srv.URL}, "k", "q", 3)
	var we *webSearchError
	if !errors.As(err, &we) || we.Kind != "auth" || !strings.Contains(we.Error(), "API Key") {
		t.Fatalf("401 应为 auth 错误：%v", err)
	}
	srv2 := searchStub(t, 200, `not json`, &got)
	_, err = runSearch(t, WebSearchConfig{Provider: "searxng", Endpoint: srv2.URL}, "", "q", 3)
	if !errors.As(err, &we) || we.Kind != "format" {
		t.Fatalf("非 JSON 应为 format 错误：%v", err)
	}
	_, err = runSearch(t, WebSearchConfig{Provider: "searxng", Endpoint: "http://127.0.0.1:1"}, "", "q", 3)
	if !errors.As(err, &we) || we.Kind != "network" {
		t.Fatalf("连不上应为 network 错误：%v", err)
	}
}

func TestWebSearchConfigCheck(t *testing.T) {
	cases := []struct {
		name   string
		cfg    WebSearchConfig
		keySet bool
		ready  bool
		bad    bool
	}{
		{"关闭", WebSearchConfig{Enabled: false, Provider: "searxng", Endpoint: "http://s"}, false, false, false},
		{"SearXNG 无 Key 可用", WebSearchConfig{Enabled: true, Provider: "searxng", Endpoint: "http://s"}, false, true, false},
		{"SearXNG 缺地址", WebSearchConfig{Enabled: true, Provider: "searxng"}, false, false, true},
		{"Bing 缺 Key 不可用", WebSearchConfig{Enabled: true, Provider: "bing"}, false, false, false},
		{"Bing 有 Key", WebSearchConfig{Enabled: true, Provider: "bing"}, true, true, false},
		{"未知服务", WebSearchConfig{Enabled: true, Provider: "google"}, true, false, true},
		{"自定义缺映射", WebSearchConfig{Enabled: true, Provider: "custom", Custom: &WebSearchCustom{URLTemplate: "http://x/?q={query}"}}, false, false, true},
		{"自定义完整", WebSearchConfig{Enabled: true, Provider: "custom", Custom: &WebSearchCustom{URLTemplate: "http://x/?q={query}", ResultsPath: "r", TitleField: "t", URLField: "u"}}, false, true, false},
		{"条数越界", WebSearchConfig{Enabled: true, Provider: "searxng", Endpoint: "http://s", Count: 50}, false, false, true},
		{"地址协议不对", WebSearchConfig{Enabled: true, Provider: "searxng", Endpoint: "ftp://s"}, false, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.cfg.validate(); (err != nil) != c.bad {
				t.Fatalf("validate = %v，期望 bad=%v", err, c.bad)
			}
			if got := webSearchReady(c.cfg, c.keySet); got != c.ready {
				t.Fatalf("ready = %v，期望 %v", got, c.ready)
			}
		})
	}
}

// 用量筛选接受 web_search（ADR-274）。
func TestUsagePurposeWebSearch(t *testing.T) {
	if err := validUsagePurpose("web_search"); err != nil {
		t.Fatalf("web_search 应是合法用途: %v", err)
	}
	if err := validUsagePurpose("other"); err == nil {
		t.Fatal("未知用途应拒绝")
	}
	if !strings.Contains(usagePurposeEnum, `"web_search"`) {
		t.Fatalf("用途枚举应含 web_search: %s", usagePurposeEnum)
	}
}

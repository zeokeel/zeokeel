package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 联网搜索适配器（第 21.8.6 节，ADR-271）：SearXNG、Bing、Brave、Tavily、博查与自定义 HTTP 接口。
// 只用 net/http；请求在平台进程内发出（不经沙箱出网代理），遵从部署的代理环境变量。

const (
	webSearchDefaultCount   = 5
	webSearchMaxCount       = 10
	webSearchDefaultTimeout = 10
	webSearchMaxTimeout     = 60
	webSearchMaxRespBytes   = 4 << 20
	webSearchSnippetRunes   = 600
)

// webSearchProviders 是支持的服务（顺序即界面顺序）。
var webSearchProviders = []string{"searxng", "bing", "brave", "tavily", "bocha", "custom", webSearchProviderModel}

// webSearchProviderModel 是 "模型自带搜索"（ADR-477）：由模型服务商在模型调用内执行（Anthropic 服务端工具 web_search），
// 不需要地址与 API Key，不下发客户端 web_search 工具；当前模型不支持（OpenAI 兼容协议）时本回合没有联网搜索。
const (
	webSearchProviderModel  = "model"
	webSearchDefaultMaxUses = 5
	webSearchMaxMaxUses     = 20
)

// webSearchDefaultEndpoints 是各服务的官方地址（SearXNG 与自定义接口必须填写）。
// bounded: 只读常量表，初始化后不再写入。
var webSearchDefaultEndpoints = map[string]string{
	"bing":   "https://api.bing.microsoft.com/v7.0/search",
	"brave":  "https://api.search.brave.com/res/v1/web/search",
	"tavily": "https://api.tavily.com/search",
	"bocha":  "https://api.bochaai.com/v1/web-search",
}

// webSearchNeedsKey：这些服务必须有 API Key 才可用。
// bounded: 只读常量表，初始化后不再写入。
var webSearchNeedsKey = map[string]bool{"bing": true, "brave": true, "tavily": true, "bocha": true}

// WebSearchConfig 是设置 agent.web_search 的值（不含密钥）。
type WebSearchConfig struct {
	Enabled    bool             `json:"enabled"`
	Provider   string           `json:"provider"`
	Endpoint   string           `json:"endpoint,omitempty"`
	Count      int              `json:"count,omitempty"`
	Language   string           `json:"language,omitempty"`
	Region     string           `json:"region,omitempty"`
	TimeoutSec int              `json:"timeoutSec,omitempty"`
	Custom     *WebSearchCustom `json:"custom,omitempty"`
	// MaxUses 是模型自带搜索单次模型调用内最多搜索次数（仅 provider = model，默认 5，1–20，ADR-477）。
	MaxUses int `json:"maxUses,omitempty"`
}

func (c WebSearchConfig) maxUses() int {
	if c.MaxUses <= 0 {
		return webSearchDefaultMaxUses
	}
	return min(c.MaxUses, webSearchMaxMaxUses)
}

// WebSearchCustom 是自定义 HTTP 接口：URL / 请求头 / 请求体模板 + 结果字段的点分路径映射。
type WebSearchCustom struct {
	Method       string `json:"method,omitempty"`
	URLTemplate  string `json:"urlTemplate"`
	Headers      string `json:"headers,omitempty"`
	BodyTemplate string `json:"bodyTemplate,omitempty"`
	ResultsPath  string `json:"resultsPath"`
	TitleField   string `json:"titleField"`
	URLField     string `json:"urlField"`
	SnippetField string `json:"snippetField,omitempty"`
	DateField    string `json:"dateField,omitempty"`
}

// WebSearchResult 是给模型与界面的一条结果。
type WebSearchResult struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Snippet     string `json:"snippet,omitempty"`
	PublishedAt string `json:"publishedAt,omitempty"`
}

// webSearchError 是业务化的搜索错误：Kind ∈ auth | rate_limited | http | format | network | config。
type webSearchError struct {
	Kind   string
	Status int
	Msg    string
}

func (e *webSearchError) Error() string { return e.Msg }

func webSearchErrf(kind string, status int, format string, a ...any) *webSearchError {
	return &webSearchError{Kind: kind, Status: status, Msg: fmt.Sprintf(format, a...)}
}

func (c WebSearchConfig) count() int {
	if c.Count <= 0 {
		return webSearchDefaultCount
	}
	return min(c.Count, webSearchMaxCount)
}

func (c WebSearchConfig) timeoutSec() int {
	if c.TimeoutSec <= 0 {
		return webSearchDefaultTimeout
	}
	return min(c.TimeoutSec, webSearchMaxTimeout)
}

func (c WebSearchConfig) endpoint() string {
	if e := strings.TrimSpace(c.Endpoint); e != "" {
		return e
	}
	return webSearchDefaultEndpoints[c.Provider]
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// validate 校验配置的结构（不看开关与密钥）；Provider 为空且未开启时视为未配置，合法。
func (c WebSearchConfig) validate() error {
	if c.Provider == "" && !c.Enabled {
		return nil
	}
	known := false
	for _, p := range webSearchProviders {
		known = known || p == c.Provider
	}
	if !known {
		return validation("search.provider", reasonInvalid, "不支持的搜索服务："+c.Provider)
	}
	if c.Count < 0 || c.Count > webSearchMaxCount {
		return validation("search.count", reasonInvalid, "默认返回条数应在 1–10 之间")
	}
	if c.TimeoutSec < 0 || c.TimeoutSec > webSearchMaxTimeout {
		return validation("search.timeoutSec", reasonInvalid, "超时应在 1–60 秒之间")
	}
	if c.MaxUses < 0 || c.MaxUses > webSearchMaxMaxUses {
		return validation("search.maxUses", reasonInvalid, "每次回复最多搜索次数应在 1–20 之间")
	}
	if len(c.Language) > 20 || len(c.Region) > 20 {
		return validation("search.language", reasonInvalid, "语言 / 地区代码过长")
	}
	if e := strings.TrimSpace(c.Endpoint); e != "" && !validHTTPURL(e) {
		return validation("search.endpoint", reasonInvalid, "服务地址必须是 http:// 或 https:// 开头的完整地址")
	}
	switch c.Provider {
	case "searxng":
		if strings.TrimSpace(c.Endpoint) == "" {
			return validation("search.endpoint", reasonRequired, "请填写 SearXNG 的服务地址，例如 http://searxng.intra:8080")
		}
	case "custom":
		cu := c.Custom
		if cu == nil || strings.TrimSpace(cu.URLTemplate) == "" {
			return validation("search.custom.urlTemplate", reasonRequired, "请填写自定义接口的 URL 模板")
		}
		if !strings.Contains(cu.URLTemplate, "{query}") && !strings.Contains(cu.BodyTemplate, "{query}") {
			return validation("search.custom.urlTemplate", reasonInvalid, "URL 模板或请求体模板中需要包含 {query}")
		}
		if !validHTTPURL(strings.NewReplacer("{query}", "q", "{count}", "1", "{language}", "", "{region}", "").Replace(cu.URLTemplate)) {
			return validation("search.custom.urlTemplate", reasonInvalid, "URL 模板必须是 http:// 或 https:// 开头的完整地址")
		}
		if m := strings.ToUpper(strings.TrimSpace(cu.Method)); m != "" && m != "GET" && m != "POST" {
			return validation("search.custom.method", reasonInvalid, "请求方法只能是 GET 或 POST")
		}
		if strings.TrimSpace(cu.ResultsPath) == "" || strings.TrimSpace(cu.TitleField) == "" || strings.TrimSpace(cu.URLField) == "" {
			return validation("search.custom.resultsPath", reasonRequired, "请填写结果数组路径、标题字段与链接字段")
		}
		if len(cu.URLTemplate)+len(cu.Headers)+len(cu.BodyTemplate) > 8000 {
			return validation("search.custom.urlTemplate", reasonInvalid, "自定义接口模板过长")
		}
	}
	return nil
}

// webSearchReady：开启、配置合法、需要密钥的服务已设置密钥时，web_search 才进入工具集。
func webSearchReady(c WebSearchConfig, keySet bool) bool {
	if !c.Enabled || c.validate() != nil || c.Provider == "" {
		return false
	}
	return !webSearchNeedsKey[c.Provider] || keySet
}

// webSearch 按配置调用搜索服务，返回至多 n 条（n ≤ 0 时取配置的默认条数）。
func webSearch(ctx context.Context, client *http.Client, cfg WebSearchConfig, apiKey, query string, n int) ([]WebSearchResult, error) {
	if n <= 0 {
		n = cfg.count()
	}
	n = min(n, webSearchMaxCount)
	req, err := webSearchRequest(ctx, cfg, apiKey, query, n)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return nil, webSearchErrf("network", 0, "搜索服务在 %d 秒内没有响应，请稍后重试或请管理员检查服务地址", cfg.timeoutSec())
		}
		return nil, webSearchErrf("network", 0, "连不上搜索服务（%s），请管理员检查服务地址与网络", req.URL.Host)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, webSearchMaxRespBytes))
	if err != nil {
		return nil, webSearchErrf("network", 0, "读取搜索结果失败：%v", err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, webSearchErrf("auth", resp.StatusCode, "搜索服务拒绝了请求（HTTP %d），API Key 可能无效或已过期，请管理员检查", resp.StatusCode)
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, webSearchErrf("rate_limited", resp.StatusCode, "搜索服务限流（HTTP 429），请稍后再试")
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, webSearchErrf("http", resp.StatusCode, "搜索服务返回错误（HTTP %d）", resp.StatusCode)
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, webSearchErrf("format", resp.StatusCode, "搜索服务返回的不是 JSON，请检查服务地址（SearXNG 需开启 json 输出格式）")
	}
	items, err := webSearchParse(cfg, doc)
	if err != nil {
		return nil, err
	}
	out := make([]WebSearchResult, 0, n)
	for _, it := range items {
		it.Title = cleanSnippet(it.Title, 200)
		it.Snippet = cleanSnippet(it.Snippet, webSearchSnippetRunes)
		it.URL = strings.TrimSpace(it.URL)
		it.PublishedAt = strings.TrimSpace(it.PublishedAt)
		if it.URL == "" {
			continue
		}
		if it.Title == "" {
			it.Title = it.URL
		}
		out = append(out, it)
		if len(out) >= n {
			break
		}
	}
	return out, nil
}

func webSearchRequest(ctx context.Context, cfg WebSearchConfig, apiKey, query string, n int) (*http.Request, error) {
	ep := cfg.endpoint()
	jsonReq := func(u string, body map[string]any) (*http.Request, error) {
		b, _ := json.Marshal(body)
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
		if err != nil {
			return nil, webSearchErrf("config", 0, "服务地址无效：%v", err)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+apiKey)
		return r, nil
	}
	getReq := func(base string, q url.Values) (*http.Request, error) {
		u, err := url.Parse(base)
		if err != nil {
			return nil, webSearchErrf("config", 0, "服务地址无效：%v", err)
		}
		all := u.Query()
		for k, vs := range q {
			for _, v := range vs {
				if v != "" {
					all.Set(k, v)
				}
			}
		}
		u.RawQuery = all.Encode()
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, webSearchErrf("config", 0, "服务地址无效：%v", err)
		}
		return r, nil
	}
	var r *http.Request
	var err error
	switch cfg.Provider {
	case "searxng":
		base := strings.TrimRight(ep, "/")
		if !strings.HasSuffix(base, "/search") {
			base += "/search"
		}
		r, err = getReq(base, url.Values{"q": {query}, "format": {"json"}, "language": {cfg.Language}, "pageno": {"1"}})
	case "bing":
		r, err = getReq(ep, url.Values{"q": {query}, "count": {strconv.Itoa(n)}, "mkt": {cfg.Language}, "cc": {cfg.Region}})
		if r != nil {
			r.Header.Set("Ocp-Apim-Subscription-Key", apiKey)
		}
	case "brave":
		r, err = getReq(ep, url.Values{"q": {query}, "count": {strconv.Itoa(n)}, "search_lang": {cfg.Language}, "country": {cfg.Region}})
		if r != nil {
			r.Header.Set("X-Subscription-Token", apiKey)
		}
	case "tavily":
		r, err = jsonReq(ep, map[string]any{"query": query, "max_results": n, "search_depth": "basic"})
	case "bocha":
		r, err = jsonReq(ep, map[string]any{"query": query, "count": n, "summary": true, "freshness": "noLimit"})
	case "custom":
		r, err = webSearchCustomRequest(ctx, cfg, apiKey, query, n)
	default:
		return nil, webSearchErrf("config", 0, "不支持的搜索服务：%s", cfg.Provider)
	}
	if err != nil {
		return nil, err
	}
	r.Header.Set("Accept", "application/json")
	if r.Header.Get("User-Agent") == "" {
		r.Header.Set("User-Agent", brand.UserAgent)
	}
	return r, nil
}

func webSearchCustomRequest(ctx context.Context, cfg WebSearchConfig, apiKey, query string, n int) (*http.Request, error) {
	cu := cfg.Custom
	if cu == nil {
		return nil, webSearchErrf("config", 0, "自定义接口未配置")
	}
	vals := map[string]string{"query": query, "count": strconv.Itoa(n), "language": cfg.Language, "region": cfg.Region, "apiKey": apiKey}
	fill := func(tpl string, esc func(string) string) string {
		pairs := make([]string, 0, len(vals)*2)
		for k, v := range vals {
			pairs = append(pairs, "{"+k+"}", esc(v))
		}
		return strings.NewReplacer(pairs...).Replace(tpl)
	}
	jsonEsc := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b[1 : len(b)-1])
	}
	u := fill(cu.URLTemplate, url.QueryEscape)
	method := strings.ToUpper(strings.TrimSpace(cu.Method))
	if method == "" {
		method = http.MethodGet
	}
	var body io.Reader
	if method == http.MethodPost && strings.TrimSpace(cu.BodyTemplate) != "" {
		body = strings.NewReader(fill(cu.BodyTemplate, jsonEsc))
	}
	r, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, webSearchErrf("config", 0, "自定义接口地址无效：%v", err)
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for line := range strings.SplitSeq(cu.Headers, "\n") {
		name, val, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		r.Header.Set(strings.TrimSpace(name), strings.TrimSpace(fill(val, func(s string) string { return s })))
	}
	return r, nil
}

// webSearchParse 把各服务的响应映射为统一结构（未截断、未清洗）。
func webSearchParse(cfg WebSearchConfig, doc any) ([]WebSearchResult, error) {
	type fields struct{ list, title, url, snippet, snippet2, date, date2 string }
	var f fields
	switch cfg.Provider {
	case "searxng":
		f = fields{"results", "title", "url", "content", "", "publishedDate", ""}
	case "bing":
		f = fields{"webPages.value", "name", "url", "snippet", "", "datePublished", "dateLastCrawled"}
	case "brave":
		f = fields{"web.results", "title", "url", "description", "", "page_age", "age"}
	case "tavily":
		f = fields{"results", "title", "url", "content", "", "published_date", ""}
	case "bocha":
		f = fields{"data.webPages.value", "name", "url", "summary", "snippet", "datePublished", "dateLastCrawled"}
	case "custom":
		cu := cfg.Custom
		f = fields{cu.ResultsPath, cu.TitleField, cu.URLField, cu.SnippetField, "", cu.DateField, ""}
	}
	raw := jsonPathGet(doc, f.list)
	if raw == nil {
		// 没有结果时部分服务省略数组（如 Bing 无 webPages）：按空结果处理。
		if m, ok := doc.(map[string]any); ok && len(m) > 0 {
			return nil, nil
		}
		return nil, webSearchErrf("format", 0, "搜索服务返回的格式无法识别（找不到结果列表 %s）", f.list)
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, webSearchErrf("format", 0, "搜索服务返回的格式无法识别（%s 不是数组）", f.list)
	}
	out := make([]WebSearchResult, 0, len(arr))
	for _, it := range arr {
		pick := func(a, b string) string {
			if s := jsonPathString(it, a); s != "" {
				return s
			}
			return jsonPathString(it, b)
		}
		out = append(out, WebSearchResult{
			Title: pick(f.title, ""), URL: pick(f.url, ""), Snippet: pick(f.snippet, f.snippet2), PublishedAt: pick(f.date, f.date2),
		})
	}
	return out, nil
}

// jsonPathGet 按点分路径取值（数字段取数组下标）；路径为空返回 nil。
func jsonPathGet(v any, path string) any {
	path = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(path), "$."))
	if path == "" {
		return nil
	}
	cur := v
	for seg := range strings.SplitSeq(path, ".") {
		switch c := cur.(type) {
		case map[string]any:
			cur = c[seg]
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(c) {
				return nil
			}
			cur = c[i]
		default:
			return nil
		}
		if cur == nil {
			return nil
		}
	}
	return cur
}

func jsonPathString(v any, path string) string {
	switch x := jsonPathGet(v, path).(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

var htmlTagRe = regexp.MustCompile(`<[^>]{0,500}>`)

// cleanSnippet 去掉 HTML 标签与实体、合并空白并限制长度。
func cleanSnippet(s string, maxRunes int) string {
	s = html.UnescapeString(htmlTagRe.ReplaceAllString(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	return truncateAgentRunes(s, maxRunes)
}

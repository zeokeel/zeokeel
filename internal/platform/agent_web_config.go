package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 联网搜索与网页读取的管理员配置（第 21.8.6 节，ADR-271、272、274）。
// 设置只能经 platform.assistant.web.set 修改（settings.update 只读）；API Key 信封加密保存，读取只给 apiKeySet。
// 三个能力仅界面、仅平台管理员（authz.go 未登记 = platform_admin），助理与外部客户端不可调用。

const (
	SettingAgentWebSearch    = "agent.web_search"
	SettingAgentWebSearchKey = "agent.web_search.api_key"
	SettingAgentWebFetch     = "agent.web_fetch"

	agentWebSecretPurpose = "agent_web"
	webSearchTestCount    = 5
)

// WebFetchConfig 是设置 agent.web_fetch 的值；未设置时默认开启、20 秒、5 MB。
type WebFetchConfig struct {
	Enabled    bool  `json:"enabled"`
	TimeoutSec int   `json:"timeoutSec"`
	MaxBytes   int64 `json:"maxBytes"`
}

func defaultWebFetchConfig() WebFetchConfig {
	return WebFetchConfig{Enabled: true, TimeoutSec: webFetchDefaultTimeout, MaxBytes: webFetchDefaultMaxBytes}
}

func (c WebFetchConfig) normalized() WebFetchConfig {
	if c.TimeoutSec <= 0 {
		c.TimeoutSec = webFetchDefaultTimeout
	}
	if c.MaxBytes <= 0 {
		c.MaxBytes = webFetchDefaultMaxBytes
	}
	return c
}

func (c WebFetchConfig) validate() error {
	if c.TimeoutSec < 0 || c.TimeoutSec > webFetchMaxTimeout {
		return validation("fetch.timeoutSec", reasonInvalid, "网页读取超时应在 1–120 秒之间")
	}
	if c.MaxBytes != 0 && (c.MaxBytes < webFetchMinMaxBytes || c.MaxBytes > webFetchMaxMaxBytes) {
		return validation("fetch.maxBytes", reasonInvalid, "网页大小上限应在 64 KB–50 MB 之间")
	}
	return nil
}

// agentWebSettings 是一次读取的完整配置（KeyCipher 为密文，不出平台）。
type agentWebSettings struct {
	Search    WebSearchConfig
	KeyCipher string
	Fetch     WebFetchConfig
}

func loadAgentWebSettingsTx(ctx context.Context, tx pgx.Tx) (agentWebSettings, error) {
	out := agentWebSettings{Fetch: defaultWebFetchConfig()}
	raw, err := store.GetSetting(ctx, tx, SettingAgentWebSearch)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return out, fmt.Errorf("读取设置 %s: %w", SettingAgentWebSearch, err)
	default:
		if err := json.Unmarshal(raw, &out.Search); err != nil {
			return out, fmt.Errorf("解析设置 %s: %w", SettingAgentWebSearch, err)
		}
	}
	key, err := store.GetSettingString(ctx, tx, SettingAgentWebSearchKey)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return out, fmt.Errorf("读取设置 %s: %w", SettingAgentWebSearchKey, err)
	default:
		out.KeyCipher = key
	}
	raw, err = store.GetSetting(ctx, tx, SettingAgentWebFetch)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return out, fmt.Errorf("读取设置 %s: %w", SettingAgentWebFetch, err)
	default:
		var f WebFetchConfig
		if err := json.Unmarshal(raw, &f); err != nil {
			return out, fmt.Errorf("解析设置 %s: %w", SettingAgentWebFetch, err)
		}
		out.Fetch = f.normalized()
	}
	return out, nil
}

func (s *Service) agentWebSettings(ctx context.Context) (agentWebSettings, error) {
	var out agentWebSettings
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = loadAgentWebSettingsTx(ctx, tx)
		return err
	})
	return out, err
}

// agentWebAPIKey 解密搜索服务的 API Key；未设置时返回空串。
func (s *Service) agentWebAPIKey(cipher string) (string, error) {
	if cipher == "" {
		return "", nil
	}
	if s.d.DecryptSecret == nil {
		return "", contract.Errorf(contract.CodeUnavailable, "密钥解密服务未启用，无法使用搜索服务的 API Key")
	}
	plain, err := s.d.DecryptSecret(cipher)
	if err != nil {
		return "", fmt.Errorf("解密搜索服务 API Key: %w", err)
	}
	return plain, nil
}

// ---------- 能力 ----------

const webSearchCfgSchema = `{"type":"object","properties":{` +
	`"enabled":{"type":"boolean"},"provider":{"type":"string","enum":["","searxng","bing","brave","tavily","bocha","custom","model"]},` +
	`"endpoint":{"type":"string","maxLength":1000},"count":{"type":"integer","minimum":0,"maximum":10},` +
	`"language":{"type":"string","maxLength":20},"region":{"type":"string","maxLength":20},"timeoutSec":{"type":"integer","minimum":0,"maximum":60},` +
	`"maxUses":{"type":"integer","minimum":0,"maximum":20},` +
	`"custom":{"type":["object","null"],"properties":{"method":{"type":"string","enum":["","GET","POST","get","post"]},` +
	`"urlTemplate":{"type":"string","maxLength":4000},"headers":{"type":"string","maxLength":4000},"bodyTemplate":{"type":"string","maxLength":4000},` +
	`"resultsPath":{"type":"string","maxLength":200},"titleField":{"type":"string","maxLength":200},"urlField":{"type":"string","maxLength":200},` +
	`"snippetField":{"type":"string","maxLength":200},"dateField":{"type":"string","maxLength":200}},"additionalProperties":false}},` +
	`"additionalProperties":false}`

const webFetchCfgSchema = `{"type":"object","properties":{"enabled":{"type":"boolean"},` +
	`"timeoutSec":{"type":"integer","minimum":0,"maximum":120},"maxBytes":{"type":"integer","minimum":0,"maximum":52428800}},"additionalProperties":false}`

func (s *Service) assistantWebSpecs() []contract.CapabilitySpec {
	viewOut := `"search":{"type":"object"},"fetch":{"type":"object"},"providers":{"type":"array","items":{"type":"string"}},"defaultEndpoints":{"type":"object"}`
	get := querySpec("platform.assistant.web.get", "助理联网设置",
		"读取助理的联网搜索服务配置（不含 API Key，只给是否已设置）与网页读取设置。", "",
		outSchema(viewOut, "search", "fetch"), s.assistantWebGet, ex("读取联网设置", `{}`, ""))
	uiOnly(&get)

	set := mutationSpec("platform.assistant.web.set", "修改助理联网设置",
		"修改联网搜索服务（search，整体替换）与网页读取（fetch）设置；apiKey 给出时加密保存，clearApiKey 为 true 时清除。网页读取不限制目标地址（含内网），关闭后助理不能读取网页。",
		contract.RiskMedium, false,
		prop("search", webSearchCfgSchema)+","+prop("fetch", webFetchCfgSchema)+","+
			prop("apiKey", `{"type":"string","minLength":1,"maxLength":4096}`)+","+prop("clearApiKey", `{"type":"boolean"}`),
		outSchema(viewOut, "search", "fetch"), nil, s.assistantWebSet,
		ex("调整网页读取超时与大小上限", `{"fetch":{"enabled":true,"timeoutSec":30,"maxBytes":10485760}}`, ""))
	set.SecretInput = []string{"apiKey"}
	uiOnly(&set)

	test := querySpec("platform.assistant.web.test", "测试搜索",
		"用给出的搜索服务配置（省略时用已保存的；apiKey 省略时用已保存的）搜索一次，返回前 5 条结果；搜索服务失败时 ok=false 并给出原因。不计入用量。",
		prop("query", `{"type":"string","minLength":1,"maxLength":200}`)+","+prop("search", webSearchCfgSchema)+","+
			prop("apiKey", `{"type":"string","minLength":1,"maxLength":4096}`),
		outSchema(`"ok":{"type":"boolean"},"results":{"type":"array","items":{"type":"object","properties":{"title":{"type":"string"},"url":{"type":"string"},"snippet":{"type":"string"},"publishedAt":{"type":"string"}}}},`+
			`"error":{"type":"object","properties":{"kind":{"type":"string"},"status":{"type":"integer"},"message":{"type":"string"}}},"tookMs":{"type":"integer"}`, "ok", "results"),
		s.assistantWebTest, ex("测试搜索（未配置搜索服务时返回 ok=false）", `{"query":"差旅报销标准"}`, ""))
	test.Input = json.RawMessage(objSchema(prop("query", `{"type":"string","minLength":1,"maxLength":200}`)+","+prop("search", webSearchCfgSchema)+","+
		prop("apiKey", `{"type":"string","minLength":1,"maxLength":4096}`), "query"))
	uiOnly(&test)
	return []contract.CapabilitySpec{get, set, test}
}

func agentWebView(w agentWebSettings) map[string]any {
	sc := w.Search
	search := map[string]any{
		"enabled": sc.Enabled, "provider": sc.Provider, "endpoint": sc.Endpoint, "count": sc.count(),
		"language": sc.Language, "region": sc.Region, "timeoutSec": sc.timeoutSec(), "maxUses": sc.maxUses(),
		"apiKeySet": w.KeyCipher != "", "ready": webSearchReady(sc, w.KeyCipher != ""),
	}
	if sc.Custom != nil {
		search["custom"] = sc.Custom
	}
	f := w.Fetch.normalized()
	return map[string]any{
		"search":           search,
		"fetch":            map[string]any{"enabled": f.Enabled, "timeoutSec": f.TimeoutSec, "maxBytes": f.MaxBytes},
		"providers":        webSearchProviders,
		"defaultEndpoints": webSearchDefaultEndpoints,
	}
}

func (s *Service) assistantWebGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	w, err := s.agentWebSettings(ctx)
	if err != nil {
		return nil, err
	}
	return result(agentWebView(w)), nil
}

func normalizeWebSearchConfig(in WebSearchConfig) WebSearchConfig {
	in.Endpoint = strings.TrimSpace(in.Endpoint)
	in.Language = strings.TrimSpace(in.Language)
	in.Region = strings.TrimSpace(in.Region)
	if in.Provider != "custom" {
		in.Custom = nil
	} else if in.Custom != nil {
		in.Custom.Method = strings.ToUpper(strings.TrimSpace(in.Custom.Method))
	}
	return in
}

func (s *Service) assistantWebSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Search      *WebSearchConfig `json:"search"`
		Fetch       *WebFetchConfig  `json:"fetch"`
		APIKey      *string          `json:"apiKey"`
		ClearAPIKey bool             `json:"clearApiKey"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Search == nil && in.Fetch == nil && in.APIKey == nil && !in.ClearAPIKey {
		return nil, validation("search", reasonRequired, "至少给出 search、fetch 或 apiKey")
	}
	if in.Search != nil {
		*in.Search = normalizeWebSearchConfig(*in.Search)
		if err := in.Search.validate(); err != nil {
			return nil, err
		}
	}
	if in.Fetch != nil {
		if err := in.Fetch.validate(); err != nil {
			return nil, err
		}
		f := in.Fetch.normalized()
		in.Fetch = &f
	}
	var cipher string
	if in.APIKey != nil && strings.TrimSpace(*in.APIKey) != "" {
		if s.d.EncryptSecret == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "密钥加密服务未启用")
		}
		enc, err := s.d.EncryptSecret(agentWebSecretPurpose, strings.TrimSpace(*in.APIKey))
		if err != nil {
			return nil, fmt.Errorf("加密搜索服务 API Key: %w", err)
		}
		cipher = enc
	}
	auditArgs := map[string]any{}
	if in.Search != nil {
		auditArgs["search"] = in.Search
	}
	if in.Fetch != nil {
		auditArgs["fetch"] = in.Fetch
	}
	if cipher != "" {
		auditArgs["apiKey"] = maskedValue
	}
	if in.ClearAPIKey {
		auditArgs["clearApiKey"] = true
	}
	logArgs, _ := json.Marshal(auditArgs)
	var view map[string]any
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		by, now := c.Principal.UserID.String(), s.d.Now()
		if in.Search != nil {
			if err := store.PutSetting(ctx, tx, SettingAgentWebSearch, in.Search, by, now); err != nil {
				return nil, fmt.Errorf("写入设置 %s: %w", SettingAgentWebSearch, err)
			}
		}
		if in.Fetch != nil {
			if err := store.PutSetting(ctx, tx, SettingAgentWebFetch, in.Fetch, by, now); err != nil {
				return nil, fmt.Errorf("写入设置 %s: %w", SettingAgentWebFetch, err)
			}
		}
		switch {
		case cipher != "":
			if err := store.PutSetting(ctx, tx, SettingAgentWebSearchKey, cipher, by, now); err != nil {
				return nil, fmt.Errorf("写入设置 %s: %w", SettingAgentWebSearchKey, err)
			}
		case in.ClearAPIKey:
			if err := store.PutSetting(ctx, tx, SettingAgentWebSearchKey, "", by, now); err != nil {
				return nil, fmt.Errorf("清除设置 %s: %w", SettingAgentWebSearchKey, err)
			}
		}
		w, err := loadAgentWebSettingsTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		view = agentWebView(w)
		sum := map[string]any{"provider": w.Search.Provider, "searchEnabled": w.Search.Enabled, "fetchEnabled": w.Fetch.Enabled}
		return &outcome{Value: view, Ident: sum, Summary: sum, AuditArgs: logArgs}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(view), nil
}

func (s *Service) assistantWebTest(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Query  string           `json:"query"`
		Search *WebSearchConfig `json:"search"`
		APIKey string           `json:"apiKey"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	w, err := s.agentWebSettings(ctx)
	if err != nil {
		return nil, err
	}
	cfg := w.Search
	if in.Search != nil {
		cfg = normalizeWebSearchConfig(*in.Search)
	}
	if cfg.Provider == "" {
		// 未配置：直接给出测试结果（不发出任何网络请求；契约示例即走此路径）
		return result(map[string]any{"ok": false, "results": []WebSearchResult{}, "error": map[string]any{"kind": "config", "message": "尚未选择搜索服务"}, "tookMs": 0}), nil
	}
	if cfg.Provider == webSearchProviderModel {
		// 模型自带搜索（ADR-477）在模型调用内执行，这里无法单独测试。
		return result(map[string]any{"ok": false, "results": []WebSearchResult{}, "error": map[string]any{"kind": "config", "message": "模型自带搜索由模型服务商执行，无法在这里测试；请在助理对话里试用（仅 Anthropic 协议的模型支持）"}, "tookMs": 0}), nil
	}
	cfg.Enabled = true
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	key := strings.TrimSpace(in.APIKey)
	if key == "" {
		if key, err = s.agentWebAPIKey(w.KeyCipher); err != nil {
			return nil, err
		}
	}
	if webSearchNeedsKey[cfg.Provider] && key == "" {
		return nil, validation("apiKey", reasonRequired, "这个搜索服务需要 API Key")
	}
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.timeoutSec())*time.Second)
	defer cancel()
	results, err := webSearch(tctx, newWebHTTPClient(time.Duration(cfg.timeoutSec())*time.Second), cfg, key, strings.TrimSpace(in.Query), webSearchTestCount)
	if err != nil {
		// 搜索服务的失败是测试结果（同 platform.assistant.test）：ok=false + 业务化原因，不作为平台错误。
		var we *webSearchError
		if !errors.As(err, &we) {
			we = &webSearchError{Kind: "network", Msg: "搜索失败：" + err.Error()}
		}
		return result(map[string]any{"ok": false, "results": []WebSearchResult{}, "error": map[string]any{"kind": we.Kind, "status": we.Status, "message": we.Msg},
			"tookMs": time.Since(start).Milliseconds()}), nil
	}
	if results == nil {
		results = []WebSearchResult{}
	}
	return result(map[string]any{"ok": true, "results": results, "tookMs": time.Since(start).Milliseconds()}), nil
}

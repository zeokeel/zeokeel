package platform

import (
	"context"
	"errors"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// AssistantState 是 platform.system.status 中 AI 构建助手的状态（第 14.2 节、第 12.11.2 节）。
type AssistantState struct {
	Enabled         bool  // 配置文件 assistant.enabled
	Configured      bool  // 已启用且模型参数完整（与 platform.assistant.status 相同）
	TokensToday     int64 // 今日已用 token（platform.quota_usage，kind = assistant_tokens）
	MaxTokensPerDay int64 // assistant.max_tokens_per_day；0 表示不限
}

// AssistantProbe 是 platform.assistant.test 的参数：为空的字段由 cmd 取已保存的设置（api_key 永不回显，界面不提交时沿用已保存的）。
type AssistantProbe struct {
	// ModelKey 非空时以该已保存模型的设置为底（多模型，ADR-279）；空 = 默认模型。
	ModelKey string
	Provider string
	BaseURL  string
	APIKey   string
	Model    string
}

// AssistantProbeResult 是一次连通性测试的结果。
type AssistantProbeResult struct {
	Model     string
	Reply     string
	LatencyMs int64
	// StreamTimeoutMs 是当前生效的出站流式总超时上限（security.outbound_max_stream_timeout，ADR-030）；0 表示未知。
	StreamTimeoutMs int64
}

// 助手设置键（第 14.2 节）。
const (
	settingAssistantProvider = "assistant.provider"
	settingAssistantBaseURL  = "assistant.base_url"
	settingAssistantModel    = "assistant.model"
	settingAssistantTokens   = "assistant.max_tokens_per_day"
	settingAssistantFix      = "assistant.max_fix_rounds"
	settingAssistantOutput   = "assistant.max_output_tokens"
)

// validateAssistantSetting 校验 assistant.* 的取值；handled 为 false 表示不是助手设置键。
func validateAssistantSetting(key string, v any) (handled bool, msg string) {
	switch key {
	case settingAssistantProvider:
		if v != "openai_compatible" && v != "anthropic" {
			return true, "必须是 openai_compatible 或 anthropic"
		}
	case settingAssistantBaseURL:
		s, _ := v.(string)
		if u, err := url.Parse(s); s == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return true, "必须是 http(s) 地址，例如 https://llm.example.com/v1"
		}
	case settingAssistantModel:
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" || len(s) > 200 {
			return true, "必须是 1–200 个字符的模型名"
		}
	case settingAssistantTokens:
		f, ok := v.(float64)
		if !ok || f < 0 || f != math.Trunc(f) {
			return true, "必须是不小于 0 的整数（0 表示不限）"
		}
	case settingAssistantFix:
		f, ok := v.(float64)
		if !ok || f < 0 || f > 5 || f != math.Trunc(f) {
			return true, "必须是 0–5 的整数"
		}
	case settingAssistantOutput:
		f, ok := v.(float64)
		if !ok || f < 1024 || f > 131072 || f != math.Trunc(f) {
			return true, "必须是 1024–131072 的整数"
		}
	case SettingAssistantVision:
		if _, ok := v.(bool); !ok {
			return true, "必须是是 / 否（布尔）"
		}
	default:
		return false, ""
	}
	return true, ""
}

func (s *Service) assistantAdminSpecs() []contract.CapabilitySpec {
	str := func(max int) string { return `{"type":"string","maxLength":` + strconv.Itoa(max) + `}` }
	sp := querySpec("platform.assistant.test", "测试 AI 模型连接",
		"以给定的模型接入参数（省略的字段取已保存的设置；apiKey 省略时沿用已保存的密钥）向模型服务发送一个极小的请求，返回是否连通、耗时、模型的简短回复与当前生效的流式总超时上限（streamTimeoutMs，助手每次模型调用的上限）。请求经统一出站客户端，总超时 30 秒；不保存任何设置。",
		prop("provider", `{"type":"string","enum":["openai_compatible","anthropic"]}`)+","+prop("baseUrl", str(500))+","+
			prop("apiKey", str(4096))+","+prop("model", str(200))+","+
			prop("modelKey", `{"type":"string","pattern":"^[a-z][a-z0-9_-]{0,31}$","description":"测试已保存的某个模型（platform.ai_model.list 的 key）；省略为默认模型"}`),
		outSchema(`"ok":{"type":"boolean"},"model":{"type":"string"},"latencyMs":{"type":"integer"},"reply":{"type":"string"},"streamTimeoutMs":{"type":"integer"},`+
			`"error":{"type":"object","properties":{"code":{"type":"string"},"message":{"type":"string"}},"required":["code","message"]}`, "ok"),
		s.assistantTest, ex("测试已保存的设置", `{}`, ""))
	sp.Expose = contract.Exposure{UI: true}
	sp.Tier = contract.TierHidden
	sp.SecretInput = []string{"apiKey"}
	return []contract.CapabilitySpec{sp}
}

func (s *Service) assistantTest(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Provider string `json:"provider"`
		BaseURL  string `json:"baseUrl"`
		APIKey   string `json:"apiKey"`
		Model    string `json:"model"`
		ModelKey string `json:"modelKey"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if s.d.AssistantTest == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "未提供模型连接测试")
	}
	r, err := s.d.AssistantTest(ctx, AssistantProbe{ModelKey: in.ModelKey, Provider: in.Provider, BaseURL: strings.TrimSpace(in.BaseURL), APIKey: in.APIKey, Model: strings.TrimSpace(in.Model)})
	if err != nil {
		var ce *contract.Error
		if !errors.As(err, &ce) {
			return nil, err
		}
		// 模型服务的错误（未配置、连不上、鉴权失败、超时）是测试结果，不是能力错误
		out := map[string]any{"ok": false, "latencyMs": r.LatencyMs,
			"error": map[string]any{"code": string(ce.Code), "message": ce.Message}}
		if r.StreamTimeoutMs > 0 {
			out["streamTimeoutMs"] = r.StreamTimeoutMs
		}
		return &contract.Result{Value: out, Text: "连接失败：" + ce.Message}, nil
	}
	out := map[string]any{"ok": true, "model": r.Model, "latencyMs": r.LatencyMs, "reply": r.Reply}
	if r.StreamTimeoutMs > 0 {
		out["streamTimeoutMs"] = r.StreamTimeoutMs
	}
	return &contract.Result{Value: out, Text: "连接成功"}, nil
}

// assistantStatusOut 是 platform.system.status 的 assistant 段。
func (s *Service) assistantStatusOut(ctx context.Context) (map[string]any, error) {
	var st AssistantState
	if s.d.AssistantState != nil {
		var err error
		if st, err = s.d.AssistantState(ctx); err != nil {
			return nil, err
		}
	}
	return map[string]any{"enabled": st.Enabled, "configured": st.Configured, "tokensToday": st.TokensToday, "maxTokensPerDay": st.MaxTokensPerDay}, nil
}

// assistantStatusSchema 是 platform.system.status 输出中 assistant 段的 Schema。
const assistantStatusSchema = `"assistant":{"type":"object","properties":{"enabled":{"type":"boolean"},"configured":{"type":"boolean"},` +
	`"tokensToday":{"type":"integer"},"maxTokensPerDay":{"type":"integer"}},"required":["enabled","configured"]}`

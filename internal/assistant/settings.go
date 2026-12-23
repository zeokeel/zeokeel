package assistant

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 模型提供方（platform.setting 键 assistant.provider，第 14.2 节）。
const (
	ProviderOpenAICompatible = "openai_compatible"
	// ProviderOpenAIResponses 是 OpenAI Responses 协议（POST {base_url}/responses，ADR-520）。
	ProviderOpenAIResponses = "openai_responses"
	ProviderAnthropic       = "anthropic"
)

// providerChoices 是 assistant.provider 的合法取值说明（错误提示用）。
const providerChoices = "openai_compatible、openai_responses 或 anthropic"

// DefaultAnthropicModel 是 provider = anthropic 且未设置 assistant.model 时使用的模型。
const DefaultAnthropicModel = "claude-opus-5-5"

// Settings 是模型接入参数（platform.setting 中 assistant.* 键，第 14.2 节）。APIKey 为解密后的明文。
type Settings struct {
	Provider        string
	BaseURL         string
	APIKey          string
	Model           string
	MaxTokensPerDay int64 // 全平台每日 token 上限；0 表示不限
	// MaxFixRounds 是自动修复循环的最大轮数（assistant.max_fix_rounds，v2）：nil 时取默认 3，超出 0–5 时截断到范围内。
	MaxFixRounds *int
	// MaxOutputTokens 是单次模型调用的输出上限（assistant.max_output_tokens，第 14.2 节）：nil 时取服务默认（16000），
	// 超出 1024–131072 时截断到范围内。
	MaxOutputTokens *int
	// ContextWindow 是当前模型的上下文长度（token，ADR-465）：默认模型为 assistant.context_window，其他模型为 ai_model.context_window；
	// nil 时取 DefaultContextWindow。
	ContextWindow *int
	// Vision 表示当前模型支持读图（模型配置的 "支持读图" 开关或按协议与型号推断，由 cmd 解析，ADR-430）。
	Vision bool
	// Params 是模型参数（ADR-520）：并入请求体顶层的额外字段，例如 temperature、top_p；保留字段见 ReservedModelParams。
	Params map[string]any
}

// 单次输出上限的默认值与范围（第 14.2 节、ADR-032）。
const (
	DefaultMaxOutputTokens = 16000
	MinMaxOutputTokens     = 1024
	MaxMaxOutputTokens     = 131072
)

// OutputTokens 返回生效的单次输出上限；未设置时取 def（Limits.MaxOutputTokens）。
func (s Settings) OutputTokens(def int) int {
	n := def
	if s.MaxOutputTokens != nil {
		n = *s.MaxOutputTokens
	}
	if n <= 0 {
		n = DefaultMaxOutputTokens
	}
	return min(max(n, MinMaxOutputTokens), MaxMaxOutputTokens)
}

// 自动修复轮数的默认值与上限（第 14.2 节、第 14.3.2 节）。
const (
	DefaultMaxFixRounds = 3
	MaxMaxFixRounds     = 5
)

// FixRounds 返回生效的自动修复轮数。
func (s Settings) FixRounds() int {
	if s.MaxFixRounds == nil {
		return DefaultMaxFixRounds
	}
	return min(max(*s.MaxFixRounds, 0), MaxMaxFixRounds)
}

// SettingsSource 读取当前的模型接入参数（运行时生效；由 cmd/zeokeel 以平台设置与 DEK 解密适配注入）。
type SettingsSource interface {
	AssistantSettings(ctx context.Context) (Settings, error)
}

// String 不输出 APIKey（永不回显，第 16.3 节）。
func (s Settings) String() string {
	return fmt.Sprintf("assistant{provider=%s base_url=%s model=%s max_tokens_per_day=%d api_key=***}",
		s.Provider, s.BaseURL, s.Model, s.MaxTokensPerDay)
}

func notConfigured(what string) error {
	e := contract.Errorf(contract.CodeUnavailable, "助手未配置：%s", what)
	e.Hint = "请平台管理员在设置中填写 assistant.provider、base_url、api_key、model"
	return e
}

// Resolve 校验参数完整性并补默认值；不完整时返回 unavailable（"助手未配置"，第 14.2 节）。
func (s Settings) Resolve() (Settings, error) {
	switch s.Provider {
	case ProviderAnthropic:
		if s.Model == "" {
			s.Model = DefaultAnthropicModel
		}
	case ProviderOpenAICompatible, ProviderOpenAIResponses:
	case "":
		return s, notConfigured("缺少 assistant.provider")
	default:
		return s, notConfigured("assistant.provider 应为 " + providerChoices)
	}
	s.BaseURL = strings.TrimRight(s.BaseURL, "/")
	if s.BaseURL == "" {
		return s, notConfigured("缺少 assistant.base_url")
	}
	if u, err := url.Parse(s.BaseURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return s, notConfigured("assistant.base_url 不是有效的 http(s) 地址")
	}
	if s.APIKey == "" {
		return s, notConfigured("缺少 assistant.api_key")
	}
	if s.Model == "" {
		return s, notConfigured("缺少 assistant.model")
	}
	if s.MaxTokensPerDay < 0 {
		return s, notConfigured("assistant.max_tokens_per_day 不能为负数")
	}
	return s, nil
}

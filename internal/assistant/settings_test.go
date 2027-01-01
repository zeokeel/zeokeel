package assistant

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestSettingsResolveDefaultsAnthropicModel(t *testing.T) {
	s, err := Settings{Provider: ProviderAnthropic, BaseURL: "https://api.example.com/", APIKey: "k"}.Resolve()
	require.NoError(t, err)
	assert.Equal(t, DefaultAnthropicModel, s.Model)
	assert.Equal(t, "claude-opus-5-5", s.Model)
	assert.Equal(t, "https://api.example.com", s.BaseURL, "去掉结尾的 /")
}

func TestSettingsResolveIncompleteIsUnavailable(t *testing.T) {
	cases := []Settings{
		{},
		{Provider: ProviderAnthropic, APIKey: "k"},                                           // 缺 base_url
		{Provider: ProviderAnthropic, BaseURL: "https://x"},                                  // 缺 api_key
		{Provider: ProviderOpenAICompatible, BaseURL: "https://x", APIKey: "k"},              // 缺模型
		{Provider: "gemini", BaseURL: "https://x", APIKey: "k", Model: "m"},                  // 未知提供方
		{Provider: ProviderOpenAICompatible, BaseURL: "ftp://x", APIKey: "k", Model: "qwen"}, // 地址无效
	}
	for i, c := range cases {
		_, err := c.Resolve()
		require.Error(t, err, i)
		ce := contract.AsError(err)
		assert.Equal(t, contract.CodeUnavailable, ce.Code, i)
		assert.Contains(t, ce.Message, "助手未配置", i)
	}
}

func TestSettingsResolveOpenAI(t *testing.T) {
	s, err := Settings{Provider: ProviderOpenAICompatible, BaseURL: "https://gw/v1", APIKey: "k", Model: "qwen-max", MaxTokensPerDay: 10}.Resolve()
	require.NoError(t, err)
	assert.Equal(t, "qwen-max", s.Model)
	assert.EqualValues(t, 10, s.MaxTokensPerDay)
}

func TestSettingsStringRedactsKey(t *testing.T) {
	s := Settings{Provider: ProviderAnthropic, BaseURL: "https://x", APIKey: "sk-secret"}
	assert.NotContains(t, s.String(), "sk-secret")
}

func TestSettingsFixRounds(t *testing.T) {
	n := func(v int) *int { return &v }
	assert.Equal(t, 5, Settings{}.FixRounds(), "默认 5（修复循环给模型足够机会，避免差一个错误就失败）")
	assert.Equal(t, 0, Settings{MaxFixRounds: n(0)}.FixRounds())
	assert.Equal(t, 5, Settings{MaxFixRounds: n(9)}.FixRounds(), "上限 5")
	assert.Equal(t, 0, Settings{MaxFixRounds: n(-1)}.FixRounds())
}

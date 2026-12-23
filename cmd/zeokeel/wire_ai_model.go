package main

// 多模型（第 21.15 节，ADR-279、ADR-280）：assistant.SettingsSource 按上下文中的用途 / 模型 key 选用模型。
// 默认模型仍是 assistant.*；非默认模型由 platform.ResolveAIModelTx 解析（密文在此解密，不出进程）。

import (
	"fmt"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// applyAIModel 把非默认模型的接入配置覆盖到默认设置上；m 为 nil 表示使用默认模型。
// 全平台每日 token 上限与自动修复轮数是全局设置，保持默认设置中的值。
func applyAIModel(s assistant.Settings, m *platform.AIModelConfig, decrypt func(string) ([]byte, error)) (assistant.Settings, error) {
	if m == nil {
		return s, nil
	}
	s.Provider, s.BaseURL, s.Model, s.MaxOutputTokens, s.APIKey = m.Provider, m.BaseURL, m.Model, m.MaxOutputTokens, ""
	s.Vision = m.SupportsVision()     // "支持读图"（ADR-430）
	s.ContextWindow = m.ContextWindow // 上下文长度按模型（ADR-465）：未设置时按默认值，不继承默认模型
	s.Params = m.Params               // 模型参数按模型（ADR-520）：未设置时没有，不继承默认模型
	if m.KeyCipher != "" {
		pt, err := decrypt(m.KeyCipher)
		if err != nil {
			return assistant.Settings{}, fmt.Errorf("解密模型 %s 的 API Key: %w", m.Key, err)
		}
		s.APIKey = string(pt)
	}
	return s, nil
}

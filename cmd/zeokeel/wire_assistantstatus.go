package main

import (
	"context"

	"github.com/zeokeel/zeokeel/internal/assistant"
)

// assistantConfigured 实现 platform.assistant.status 的判定：助手已启用（assistant.enabled）且模型接入参数完整（第 14.2 节）。
func assistantConfigured(ctx context.Context, enabled bool, src assistant.SettingsSource) (bool, error) {
	if !enabled {
		return false, nil
	}
	raw, err := src.AssistantSettings(ctx)
	if err != nil {
		return false, err
	}
	if _, err := raw.Resolve(); err != nil {
		return false, nil
	}
	return true, nil
}

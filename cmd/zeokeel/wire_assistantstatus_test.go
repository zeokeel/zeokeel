package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/assistant"
)

type staticSettings struct {
	s   assistant.Settings
	err error
}

func (f staticSettings) AssistantSettings(context.Context) (assistant.Settings, error) {
	return f.s, f.err
}

// platform.assistant.status：assistant.enabled 且模型参数完整时 configured = true（第 14.2 节）。
func TestAssistantConfigured(t *testing.T) {
	full := assistant.Settings{Provider: "anthropic", BaseURL: "https://api.example.com", APIKey: "k", Model: "m"}
	ok, err := assistantConfigured(context.Background(), true, staticSettings{s: full})
	require.NoError(t, err)
	assert.True(t, ok)
	ok, _ = assistantConfigured(context.Background(), false, staticSettings{s: full})
	assert.False(t, ok, "未启用")
	ok, err = assistantConfigured(context.Background(), true, staticSettings{s: assistant.Settings{Provider: "anthropic"}})
	require.NoError(t, err)
	assert.False(t, ok, "参数不完整")
	_, err = assistantConfigured(context.Background(), true, staticSettings{err: errors.New("db")})
	assert.Error(t, err)
}

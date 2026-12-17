package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

type fakeUsage struct {
	day time.Time
	n   int64
}

func (f *fakeUsage) TokensUsed(_ context.Context, day time.Time) (int64, error) {
	f.day = day
	return f.n, nil
}

// platform.system.status 的 assistant 段（第 14.2 节）：开关来自配置文件；今日用量按 server.timezone 的自然日。
func TestAssistantState(t *testing.T) {
	full := assistant.Settings{Provider: "openai_compatible", BaseURL: "https://x/v1", APIKey: "k", Model: "m", MaxTokensPerDay: 5000}
	loc := time.FixedZone("CST", 8*3600)
	u := &fakeUsage{n: 321}
	now := time.Date(2026, 12, 10, 20, 0, 0, 0, time.UTC) // 北京时间 12 月 11 日 04:00
	st, err := assistantState(context.Background(), true, staticSettings{s: full}, u, loc, now)
	require.NoError(t, err)
	assert.Equal(t, platform.AssistantState{Enabled: true, Configured: true, TokensToday: 321, MaxTokensPerDay: 5000}, st)
	assert.Equal(t, 11, u.day.Day())

	// 未启用：不读用量，参数仍按已保存的报告上限
	st, err = assistantState(context.Background(), false, staticSettings{s: full}, nil, loc, now)
	require.NoError(t, err)
	assert.Equal(t, platform.AssistantState{MaxTokensPerDay: 5000}, st)

	_, err = assistantState(context.Background(), true, staticSettings{err: errors.New("db")}, u, loc, now)
	assert.Error(t, err)
}

// platform.assistant.test：未给出的参数取已保存的设置（api_key 沿用已保存的），经出站客户端访问 fakellm。
func TestAssistantProbeWithFakeLLM(t *testing.T) {
	llm := fakellm.Start(t, fakellm.Options{APIKey: "sk-probe", Script: fakellm.Script{Cases: []fakellm.Case{
		{Name: "probe", Model: "probe-model", Turns: []fakellm.Turn{{Text: "pong"}}},
	}}})
	doer, err := outbound.New(outbound.Options{})
	require.NoError(t, err)
	saved := staticSettings{s: assistant.Settings{Provider: "openai_compatible", BaseURL: "https://unused.example.com/v1", APIKey: "sk-probe", Model: "old"}}

	res, err := assistantProbe(context.Background(), saved, doer, 10*time.Minute, platform.AssistantProbe{BaseURL: llm.URL + "/v1", Model: "probe-model"})
	require.NoError(t, err)
	assert.Equal(t, "pong", res.Reply)
	assert.Equal(t, "probe-model", res.Model)
	assert.Equal(t, int64(600000), res.StreamTimeoutMs, "输出生效的流式总超时上限（ADR-030）")
	assert.Len(t, llm.Requests(), 1)

	// 新密钥优先于已保存的；错误的密钥得到模型服务的鉴权错误
	_, err = assistantProbe(context.Background(), saved, doer, 10*time.Minute, platform.AssistantProbe{BaseURL: llm.URL + "/v1", Model: "probe-model", APIKey: "sk-wrong"})
	require.Error(t, err)
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code)

	// 地址连不上：unavailable
	res, err = assistantProbe(context.Background(), saved, doer, 10*time.Minute, platform.AssistantProbe{BaseURL: "http://127.0.0.1:1/v1", Model: "probe-model"})
	require.Error(t, err)
	assert.Equal(t, int64(600000), res.StreamTimeoutMs, "失败时同样给出上限")
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code)
}

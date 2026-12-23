package main

import (
	"context"
	"time"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// 平台服务按能力 ID 提供确认前校验（registry.Deps.Prechecks）。
var _ registry.Prechecks = (*platform.Service)(nil)

// tokenUsage 读取某自然日的全平台 token 用量（assistant.PGStore 实现）。
type tokenUsage interface {
	TokensUsed(ctx context.Context, day time.Time) (int64, error)
}

// assistantState 实现 platform.system.status 的 assistant 段：开关来自配置文件，是否已配置与 platform.assistant.status 相同，
// 今日用量按 server.timezone 的自然日读取（未启用时不读）。
func assistantState(ctx context.Context, enabled bool, src assistant.SettingsSource, usage tokenUsage, loc *time.Location, now time.Time) (platform.AssistantState, error) {
	raw, err := src.AssistantSettings(ctx)
	if err != nil {
		return platform.AssistantState{}, err
	}
	st := platform.AssistantState{Enabled: enabled, MaxTokensPerDay: raw.MaxTokensPerDay}
	if !enabled {
		return st, nil
	}
	_, err = raw.Resolve()
	st.Configured = err == nil
	if usage != nil {
		if loc == nil {
			loc = time.UTC
		}
		t := now.In(loc)
		if st.TokensToday, err = usage.TokensUsed(ctx, time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)); err != nil {
			return platform.AssistantState{}, err
		}
	}
	return st, nil
}

// assistantProbe 实现 platform.assistant.test：给出的参数覆盖已保存的设置（api_key 未给出时沿用已保存的，界面永不回显密钥），
// 经出站客户端向模型发一个极小的请求。
// streamTimeout 是生效的出站流式总超时上限（security.outbound_max_stream_timeout，ADR-030），随结果返回供界面提示。
func assistantProbe(ctx context.Context, src assistant.SettingsSource, d assistant.Doer, streamTimeout time.Duration, p platform.AssistantProbe) (platform.AssistantProbeResult, error) {
	if p.ModelKey != "" {
		ctx = assistant.WithModelKey(ctx, p.ModelKey) // 测试已保存的非默认模型（ADR-279）
	}
	s, err := src.AssistantSettings(ctx)
	if err != nil {
		return platform.AssistantProbeResult{StreamTimeoutMs: streamTimeout.Milliseconds()}, err
	}
	for _, o := range []struct {
		dst *string
		v   string
	}{{&s.Provider, p.Provider}, {&s.BaseURL, p.BaseURL}, {&s.APIKey, p.APIKey}, {&s.Model, p.Model}} {
		if o.v != "" {
			*o.dst = o.v
		}
	}
	if p.ParamsGiven {
		s.Params = p.Params // 保存前测试界面上的模型参数（ADR-520）
	}
	r, err := assistant.Probe(ctx, s, d)
	return platform.AssistantProbeResult{Model: r.Model, Reply: r.Reply, LatencyMs: r.Latency.Milliseconds(),
		StreamTimeoutMs: streamTimeout.Milliseconds()}, err
}

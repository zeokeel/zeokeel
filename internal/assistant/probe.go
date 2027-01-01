package assistant

import (
	"context"
	"strings"
	"time"
)

// ProbeMaxTokens 是连通性测试请求的 max_tokens：推理模型会先用 token 输出思考内容再输出正文，
// 预算太小（如 16）会让回复为空、连接测试看起来“成功”却没有任何回复。
const ProbeMaxTokens = 512

// ProbeTimeout 是连通性测试的总超时（与出站客户端的非流式默认上限一致；变量便于测试）。
var ProbeTimeout = 30 * time.Second

// ProbeResult 是一次连通性测试的结果。
type ProbeResult struct {
	Model   string
	Reply   string
	Latency time.Duration
	Usage   Usage
}

// Probe 以给定参数向模型发一个极小的请求（platform.assistant.test）：不带工具、不带系统提示词，经 Doer（统一出站客户端，第 16.6 节）与自己的总超时。
// 参数不完整时返回 "助手未配置"；模型服务的错误为 unavailable，消息中带 HTTP 状态与服务的说明。
func Probe(ctx context.Context, s Settings, d Doer) (ProbeResult, error) {
	s, err := s.Resolve()
	if err != nil {
		return ProbeResult{}, err
	}
	p, err := NewProvider(s, d)
	if err != nil {
		return ProbeResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	start := time.Now()
	resp, err := p.Stream(ctx, &Request{Model: s.Model, MaxTokens: ProbeMaxTokens,
		Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock("ping：这是连接测试，请只回复 pong")}}}}, nil)
	out := ProbeResult{Model: s.Model, Latency: time.Since(start)}
	if err != nil {
		return out, err
	}
	var text []string
	for _, b := range resp.Content {
		if b.Type == BlockText {
			text = append(text, b.Text)
		}
	}
	out.Reply = strings.TrimSpace(strings.Join(text, ""))
	if len([]rune(out.Reply)) > 200 {
		out.Reply = string([]rune(out.Reply)[:200])
	}
	out.Usage = resp.Usage
	return out, nil
}

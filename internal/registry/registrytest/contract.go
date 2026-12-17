// Package registrytest 提供能力的契约测试工具（规格第 17.1 节）：
// 对任一能力，用其 Examples 检查 "输入通过 inputSchema → 执行 handler 成功 → 输出符合 outputSchema"。
// 领域包在自己的测试中调用 CheckExamples / CheckAll。
//
// 通用检查、Schema 编译与示例执行逻辑在 internal/contract/contracttest；本包是 registry 层的薄封装：
// 先用 registry.Build 组装并校验能力，再把 registry.Capability.NormalizeArgs 注入 contracttest，
// 保留原有导出 API 与行为（只测 handler 契约，不重复检查 Authorize）。
package registrytest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// Option 配置契约测试（与 contracttest.Option 相同）。
type Option = contracttest.Option

// WithPrincipal 指定执行示例的调用者（默认为界面通道的测试用户）。
func WithPrincipal(p *contract.Principal) Option { return contracttest.WithPrincipal(p) }

// WithExactOutput 要求示例给出 Output 时，结果与之 JSON 相等。
func WithExactOutput() Option { return contracttest.WithExactOutput() }

// RunExamples 组装能力并逐个执行示例，返回发现的全部问题（为空表示通过）。
func RunExamples(ctx context.Context, spec contract.CapabilitySpec, opts ...Option) []error {
	c, err := registry.Build(spec)
	if err != nil {
		return []error{err}
	}
	base := []Option{
		contracttest.WithSkipStaticCheck(), // registry.Build 已完成静态不变式与示例 Schema 校验
		contracttest.WithSkipAuthorize(),   // 保持原行为：本工具只检查 handler 契约
		contracttest.WithCompiler(jsonfmt.NewCompiler),
		contracttest.WithNormalize(func(_ contract.CapabilitySpec, raw json.RawMessage) (json.RawMessage, string, string, error) {
			a, err := c.NormalizeArgs(raw)
			if err != nil {
				return nil, "", "", err
			}
			return a.Args, a.Key, a.Hash, nil
		}),
	}
	return contracttest.RunExamples(ctx, spec, append(base, opts...)...)
}

// CheckExamples 对一个能力执行契约测试，问题以 t.Error 报告。
func CheckExamples(t *testing.T, spec contract.CapabilitySpec, opts ...Option) {
	t.Helper()
	for _, err := range RunExamples(t.Context(), spec, opts...) {
		t.Error(err)
	}
}

// CheckAll 对一组能力执行契约测试，每个能力一个子测试。
func CheckAll(t *testing.T, specs []contract.CapabilitySpec, opts ...Option) {
	t.Helper()
	for _, s := range specs {
		t.Run(s.ID, func(t *testing.T) { CheckExamples(t, s, opts...) })
	}
}

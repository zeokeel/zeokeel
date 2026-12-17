package registry

import (
	"context"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// PrecheckFunc 是确认前校验：返回的错误（通常为 validation_failed + fieldErrors）直接作为调用结果（第 10.5 节）。
type PrecheckFunc = func(ctx context.Context, call *contract.Call) error

// Prechecks 按能力 ID 提供确认前校验；没有时返回 nil（行为不变）。由领域包实现、cmd 注入。
type Prechecks interface {
	Precheck(capabilityID string) PrecheckFunc
}

// attachPrechecks 在快照发布前为能力集设置 Capability.Precheck。
func (r *Registry) attachPrechecks(set *CapabilitySet) {
	if r.deps.Prechecks == nil {
		return
	}
	for _, c := range set.caps {
		c.Precheck = r.deps.Prechecks.Precheck(c.ID)
	}
}

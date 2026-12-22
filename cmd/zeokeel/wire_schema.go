package main

import (
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// dslCatalog 实现 dsl.CapabilityCatalog（schema.Deps.Capabilities，按当前注册表快照）：草稿校验检查流程
// call: zeokeel 调用的其他应用与平台能力（第 5.16 节第 5 步）。注册表尚未就绪时视为不存在。
type dslCatalog struct{ reg func() *registry.Registry }

func (c dslCatalog) CapabilityInfo(id string) (dsl.CapabilityInfo, bool) {
	r := c.reg()
	if r == nil {
		return dsl.CapabilityInfo{}, false
	}
	cp, ok := r.Snapshot().Capability(id)
	if !ok {
		return dsl.CapabilityInfo{}, false
	}
	s := cp.Spec()
	return dsl.CapabilityInfo{Kind: string(s.Kind), Idempotent: s.Idempotent, MCP: s.Expose.MCP, Input: s.Input}, true // Input：保存时检查流程参数（ADR-505）
}

// dslApps 实现 dsl.AppLookup（schema.Deps.Apps，按当前注册表快照）：跨应用引用 x-zeokeel-ref.app 的目标应用已加载
// 且有 <app>.<object>.get 能力（expand 正是通过它取数，第 5.5.3 节）时视为目标对象存在。注册表尚未就绪时视为不存在。
type dslApps struct{ reg func() *registry.Registry }

func (a dslApps) ObjectExists(app, object string) bool {
	r := a.reg()
	if r == nil {
		return false
	}
	_, ok := r.Snapshot().Capability(app + "." + object + ".get")
	return ok
}

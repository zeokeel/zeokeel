package main

import (
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// withConfirmationGet 为应用端点视图补上平台能力 confirmation_get（规格第 10.6.3 节第 5 步、第 10.10.2 节）：
// registry.ListFor 只列出应用自身的能力，而快照已在每个应用端点上登记了该工具名。
// 所需 scope 由 mcpserver 按端点改为 app:<key>:read；结果只含该应用能力的确认由 platform 判定。
func withConfirmationGet(v *mcpserver.EndpointView, snap *registry.Snapshot, app string) {
	if app == "" {
		return
	}
	c, ok := snap.Capability(registry.ConfirmationGetID)
	if !ok || !c.Expose.MCP {
		return
	}
	name, ok := snap.ToolName(app, c.ID)
	if !ok {
		return
	}
	for _, t := range v.Tools {
		if t.CapabilityID == c.ID {
			return
		}
	}
	v.Tools = append(v.Tools, toolSpec(c, name))
}

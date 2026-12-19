package platform

import "slices"

// MCP 接入阶段（第 10.9.3 节），按 off < readonly < write_confirm < write 排序。
// 取值与 registry.ParseMCPStage 接受的字符串一致，由 cmd/zeokeel 的适配器转换为 registry.MCPStage。
const (
	StageOff          = "off"
	StageReadonly     = "readonly"
	StageWriteConfirm = "write_confirm"
	StageWrite        = "write"
)

// bounded: 只读常量表，初始化后不再写入。
var stageRank = map[string]int{StageOff: 0, StageReadonly: 1, StageWriteConfirm: 2, StageWrite: 3}

// MinStage 返回较低的阶段（实际 stage = min(应用 stage, 客户端策略 stage)）。
func MinStage(a, b string) string {
	if stageRank[a] <= stageRank[b] {
		return a
	}
	return b
}

// clientStage 返回客户端策略允许该客户端访问该应用的最高阶段：没有策略为 write，应用不在允许列表中为 off。
func clientStage(policies map[string]ClientPolicy, clientID, app string) string {
	p, ok := policies[clientID]
	if !ok {
		return StageWrite
	}
	if p.Apps != nil && !slices.Contains(p.Apps, app) {
		return StageOff
	}
	return p.MaxStage
}

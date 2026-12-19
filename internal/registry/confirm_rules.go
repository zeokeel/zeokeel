package registry

import (
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// MCPStage 是应用的 MCP 接入阶段（规格第 10.9.3 节），按 off < readonly < write_confirm < write 排序。
type MCPStage int

const (
	StageOff MCPStage = iota
	StageReadonly
	StageWriteConfirm
	StageWrite
)

var stageNames = [...]string{"off", "readonly", "write_confirm", "write"}

func (s MCPStage) String() string {
	if s < StageOff || s > StageWrite {
		return "unknown"
	}
	return stageNames[s]
}

// ParseMCPStage 解析 DSL `mcp.stage` 的取值。
func ParseMCPStage(s string) (MCPStage, error) {
	for i, n := range stageNames {
		if n == s {
			return MCPStage(i), nil
		}
	}
	return 0, fmt.Errorf("MCP 阶段 %q 无效", s)
}

// MinStage 返回较低的阶段（实际 stage = min(应用 stage, 客户端策略 stage)）。
func MinStage(a, b MCPStage) MCPStage { return min(a, b) }

// NeedsConfirmation 实现规格第 10.6.2 节：满足任一条件即需要人工确认。
//  1. Confirm = human（任何通道）；
//  2. 外部通道（MCP、API）、Kind ≠ query、实际外部接入阶段为 write_confirm；
//  3. 外部通道，且 Verb = delete 或 Risk ≥ high；
//  4. 外部通道、能力为 <app>.approval.decide、approvalDecideConfirm = human。
//
// stage 只对应用能力有意义（平台能力传 StageWrite）。
func NeedsConfirmation(c *Capability, ch contract.Channel, stage MCPStage, approvalDecideHuman bool) bool {
	if c.Confirm == contract.ConfirmHuman {
		return true
	}
	if !ch.External() {
		// 外部服务工具（platform.ext.*）的按人授权对所有面向用户通道生效；
		// 其在 write_confirm 阶段上的写操作在 UI/助手/流程同样需要确认（与 MCP/API 一致）。
		return c.App == "" && strings.HasPrefix(c.ID, "platform.ext.") && c.Kind != contract.KindQuery && stage == StageWriteConfirm
	}
	if c.Kind != contract.KindQuery && stage == StageWriteConfirm {
		return true
	}
	if c.Verb == contract.VerbDelete || c.Risk >= contract.RiskHigh {
		return true
	}
	return approvalDecideHuman && isApprovalDecide(c)
}

// NeedsConfirmationForPrincipal 是带 Principal 的确认判定：ChannelAgent 按 origin 使用第 20.4.5 节的专门规则，
// 其余通道退回 NeedsConfirmation（第 10.6.2 节）。
func NeedsConfirmationForPrincipal(c *Capability, p *contract.Principal, stage MCPStage, approvalDecideHuman bool) bool {
	if p != nil && p.Channel == contract.ChannelAgent {
		origin := p.AgentOrigin
		if p.AgentGrantExcluded && c.Kind != contract.KindQuery {
			origin = contract.AgentOriginAutonomous // GrantToken 不覆盖本次写操作：改为确认（ADR-476）
		}
		return needsConfirmationAgent(c, origin, stage)
	}
	ch := contract.Channel("")
	if p != nil {
		ch = p.Channel
	}
	return NeedsConfirmation(c, ch, stage, approvalDecideHuman)
}

// needsConfirmationAgent 实现 ChannelAgent 的确认规则（第 20.4.5 节）：
//   - 外部服务工具处于 write_confirm 时，写操作仍需确认（与所有用户通道一致）；
//   - Confirm=human 一律确认；Confirm=approval 仍走审批实例（这里不额外弹确认）；
//   - Confirm=none 仅在 origin=user_directive 且 Risk<high 且非 delete 时免确认；
//   - origin 为空 / autonomous、Risk>=high、Verb=delete 一律确认。
func needsConfirmationAgent(c *Capability, origin string, stage MCPStage) bool {
	if c.Confirm == contract.ConfirmHuman {
		return true
	}
	if c.App == "" && strings.HasPrefix(c.ID, "platform.ext.") && c.Kind != contract.KindQuery && stage == StageWriteConfirm {
		return true
	}
	if c.Confirm != contract.ConfirmNone {
		return false
	}
	return !(origin == contract.AgentOriginUserDirective && c.Risk < contract.RiskHigh && c.Verb != contract.VerbDelete)
}

// isApprovalDecide 报告能力是否为 <app>.approval.decide。
func isApprovalDecide(c *Capability) bool {
	return c.App != "" && strings.TrimPrefix(c.ID, c.App+".") == "approval.decide"
}

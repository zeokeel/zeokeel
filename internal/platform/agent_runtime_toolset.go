package platform

// Agent 工具集的四轮过滤（第 20.4.2、20.4.4 节）纯函数。
//
// 口径（lead 确认）：
//   - 第 1 轮 用户能调什么：CallableCaps（registry.ListFor 口径：Expose.MCP + 能力级授权；调用时 registry 第②/⑤步再强制 stage/grant/tool_filter）；
//   - 第 2 轮 这张卡允许什么：AllowedCaps；
//   - 第 3 轮 形态允许什么：个人助理基础工具 = (AllowedCaps ∩ CallableCaps) \ 已由 Skill 声明/暂缓的能力；
//   - 第 4 轮 Skill 加载了什么：已加载 Skill 的 EffectiveCaps（仍受 AllowedCaps ∩ CallableCaps 约束）加入工具集。
//
// 即：base = (allowed ∩ callable) \ (available ∪ loaded 声明的 capabilities ∪ withheld)；
//
//	loaded = (allowed ∩ callable) ∩ ∪ loaded.EffectiveCaps；
//	tools = base ∪ loaded（按 callable 顺序去重）。
//
// 「已分发但未加载 Skill 声明的能力」暂缓（HeldCaps），load_skill 加载后才进入工具集，使第 4 轮真实改变工具集；
// 已加载 Skill 被撤回/停用后，其能力进入 withheld（used.revokedSkillCaps），不回落基础工具集（20.4.4「剩余回合不再可用其能力」）。
// 任何路径下工具集都是 allowed ∩ callable 的子集；load_skill / finish / ask_user 元工具由调用方追加。
// 接收者权限可能低于 Skill 创建者：EffectiveCaps 在加载与每回合重算时都按 allowed ∩ callable 求交，避免借 Skill 提权。

import "github.com/zeokeel/zeokeel/internal/contract"

// AgentSkillToolScope 是一个 Skill 在工具集计算中的视图：
// Capabilities 为 Skill 声明的能力（加载时快照 / 当前定义），EffectiveCaps 仅对已加载 Skill 有意义（= Skill.capabilities ∩ callable ∩ allowed）。
type AgentSkillToolScope struct {
	Name          string
	Capabilities  []string
	EffectiveCaps []string
}

// AgentToolsetInput 是工具集计算的纯输入。
type AgentToolsetInput struct {
	AllowedCaps     []string
	CallableCaps    []string
	AvailableSkills []AgentSkillToolScope // 仍分发且启用的 Skill（含已加载的）
	LoadedSkills    []AgentSkillToolScope // 已加载 Skill（EffectiveCaps 为准；Capabilities 参与声明集合）
	WithheldCaps    []string              // 本任务中曾由 Skill 声明、随后被撤回/停用的能力（不回落基础工具集）
}

// AgentToolset 是工具集计算结果（均为按 CallableCaps 顺序去重后的能力 ID）。
type AgentToolset struct {
	BaseCaps   []string // 基础工具（不来自 Skill）
	LoadedCaps []string // 已加载 Skill 带来的有效能力
	Caps       []string // 最终能力工具 = BaseCaps ∪ LoadedCaps
	HeldCaps   []string // 被（未加载）Skill 声明而暂缓的能力
}

// ComputeAgentToolset 按四轮过滤计算最终能力工具集（纯函数，不访问数据库）。
func ComputeAgentToolset(in AgentToolsetInput) AgentToolset {
	allowed := map[string]bool{}
	allowAll := false
	for _, c := range in.AllowedCaps {
		if c = trimAgentCap(c); c != "" {
			allowed[c] = true
			allowAll = allowAll || c == contract.AgentAllCaps
		}
	}
	declared := map[string]bool{}
	for _, s := range in.AvailableSkills {
		for _, c := range s.Capabilities {
			if c = trimAgentCap(c); c != "" {
				declared[c] = true
			}
		}
	}
	for _, s := range in.LoadedSkills {
		for _, c := range s.Capabilities {
			if c = trimAgentCap(c); c != "" {
				declared[c] = true
			}
		}
	}
	for _, c := range in.WithheldCaps {
		if c = trimAgentCap(c); c != "" {
			declared[c] = true
		}
	}
	effective := map[string]bool{}
	for _, s := range in.LoadedSkills {
		for _, c := range s.EffectiveCaps {
			if c = trimAgentCap(c); c != "" {
				effective[c] = true
			}
		}
	}

	out := AgentToolset{BaseCaps: []string{}, LoadedCaps: []string{}, Caps: []string{}, HeldCaps: []string{}}
	seen := map[string]bool{}
	for _, raw := range in.CallableCaps {
		c := trimAgentCap(raw)
		if c == "" || seen[c] || (!allowAll && !allowed[c]) {
			continue
		}
		seen[c] = true
		switch {
		case effective[c]:
			out.LoadedCaps = append(out.LoadedCaps, c)
			out.Caps = append(out.Caps, c)
		case declared[c]:
			out.HeldCaps = append(out.HeldCaps, c)
		default:
			out.BaseCaps = append(out.BaseCaps, c)
			out.Caps = append(out.Caps, c)
		}
	}
	return out
}

func trimAgentCap(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t' || s[0] == '\n' || s[0] == '\r') {
		s = s[1:]
	}
	for len(s) > 0 {
		c := s[len(s)-1]
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

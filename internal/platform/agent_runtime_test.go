package platform

import (
	"testing"
)

// 工具集四轮过滤（第 20.4.2、20.4.4 节）纯函数测试：
//
//	base = (allowedCaps ∩ callableCaps) \ (所有已分发且启用 Skill 声明的 capabilities ∪ 已撤回 Skill 的 withheld)
//	loaded = ∪ 已加载 Skill 的 EffectiveCaps（仍受 allowedCaps ∩ callableCaps 约束）
//	tools = base ∪ loaded（按 callableCaps 顺序去重）；load_skill / finish / ask_user 元工具由运行时追加。
func TestComputeAgentToolset(t *testing.T) {
	skill := func(name string, caps, effective []string) AgentSkillToolScope {
		return AgentSkillToolScope{Name: name, Capabilities: caps, EffectiveCaps: effective}
	}
	capsOf := func(ts AgentToolset) (base, loaded, caps, held []string) {
		return ts.BaseCaps, ts.LoadedCaps, ts.Caps, ts.HeldCaps
	}

	t.Run("无 Skill：工具=allowedCaps∩callableCaps", func(t *testing.T) {
		ts := ComputeAgentToolset(AgentToolsetInput{
			AllowedCaps:  []string{"a", "b", "c"},
			CallableCaps: []string{"a", "b", "c", "d"},
		})
		base, loaded, caps, held := capsOf(ts)
		if !agentSlicesEqual(base, []string{"a", "b", "c"}) || len(loaded) != 0 || !agentSlicesEqual(caps, []string{"a", "b", "c"}) || len(held) != 0 {
			t.Fatalf("toolset = %+v", ts)
		}
	})
	t.Run("callable 有但 allowedCaps 不含：不进入工具集", func(t *testing.T) {
		ts := ComputeAgentToolset(AgentToolsetInput{
			AllowedCaps:  []string{"b"},
			CallableCaps: []string{"a", "b", "c"},
		})
		base, _, caps, _ := capsOf(ts)
		if !agentSlicesEqual(base, []string{"b"}) || !agentSlicesEqual(caps, []string{"b"}) {
			t.Fatalf("toolset = %+v", ts)
		}
	})
	t.Run("allowedCaps 有但 callable 不可调：不进入工具集", func(t *testing.T) {
		ts := ComputeAgentToolset(AgentToolsetInput{
			AllowedCaps:  []string{"a", "z"},
			CallableCaps: []string{"a", "b"},
		})
		if !agentSlicesEqual(ts.Caps, []string{"a"}) || !agentSlicesEqual(ts.BaseCaps, []string{"a"}) {
			t.Fatalf("toolset = %+v", ts)
		}
	})
	t.Run("已分发但未加载 Skill 声明的能力暂缓（不回落基础工具集）", func(t *testing.T) {
		ts := ComputeAgentToolset(AgentToolsetInput{
			AllowedCaps:     []string{"a", "b", "c"},
			CallableCaps:    []string{"a", "b", "c", "d"},
			AvailableSkills: []AgentSkillToolScope{skill("s1", []string{"b", "d"}, nil)},
		})
		base, loaded, caps, held := capsOf(ts)
		if !agentSlicesEqual(base, []string{"a", "c"}) || len(loaded) != 0 || !agentSlicesEqual(caps, []string{"a", "c"}) || !agentSlicesEqual(held, []string{"b"}) {
			t.Fatalf("toolset = %+v", ts)
		}
	})
	t.Run("load_skill 后：该 Skill 的 EffectiveCaps 加入工具集", func(t *testing.T) {
		ts := ComputeAgentToolset(AgentToolsetInput{
			AllowedCaps:     []string{"a", "b", "c"},
			CallableCaps:    []string{"a", "b", "c", "d"},
			AvailableSkills: []AgentSkillToolScope{skill("s1", []string{"b", "d"}, []string{"b"})},
			LoadedSkills:    []AgentSkillToolScope{skill("s1", []string{"b", "d"}, []string{"b"})},
		})
		base, loaded, caps, held := capsOf(ts)
		if !agentSlicesEqual(base, []string{"a", "c"}) || !agentSlicesEqual(loaded, []string{"b"}) || !agentSlicesEqual(caps, []string{"a", "b", "c"}) || len(held) != 0 {
			t.Fatalf("toolset = %+v", ts)
		}
	})
	t.Run("EffectiveCaps 仍受 allowedCaps∩callableCaps 约束（越权能力不进入工具集）", func(t *testing.T) {
		ts := ComputeAgentToolset(AgentToolsetInput{
			AllowedCaps:  []string{"a", "b"},
			CallableCaps: []string{"a", "b"},
			LoadedSkills: []AgentSkillToolScope{{Name: "s1", Capabilities: []string{"b", "zzz"}, EffectiveCaps: []string{"b", "zzz"}}},
		})
		if !agentSlicesEqual(ts.Caps, []string{"a", "b"}) || !agentSlicesEqual(ts.LoadedCaps, []string{"b"}) {
			t.Fatalf("toolset = %+v", ts)
		}
	})
	t.Run("已撤回 Skill：能力保持 withheld，不回落基础工具集", func(t *testing.T) {
		ts := ComputeAgentToolset(AgentToolsetInput{
			AllowedCaps:  []string{"a", "b", "c"},
			CallableCaps: []string{"a", "b", "c", "d"},
			WithheldCaps: []string{"b", "c", "not-callable"},
		})
		base, loaded, caps, held := capsOf(ts)
		if !agentSlicesEqual(base, []string{"a"}) || len(loaded) != 0 || !agentSlicesEqual(caps, []string{"a"}) || !agentSlicesEqual(held, []string{"b", "c"}) {
			t.Fatalf("toolset = %+v", ts)
		}
	})
	t.Run("多个 Skill 交叉：只解锁已加载 Skill 的有效能力；交集/并集正确", func(t *testing.T) {
		// s1: [b, e]，callable 无 e；s2: [c]，已加载；s3: [b] 未加载，但 b 已由 s1 声明。
		ts := ComputeAgentToolset(AgentToolsetInput{
			AllowedCaps:  []string{"a", "b", "c", "d"},
			CallableCaps: []string{"a", "b", "c", "d"},
			AvailableSkills: []AgentSkillToolScope{
				skill("s1", []string{"b", "e"}, nil),
				skill("s2", []string{"c"}, []string{"c"}),
				skill("s3", []string{"b"}, nil),
			},
			LoadedSkills: []AgentSkillToolScope{skill("s2", []string{"c"}, []string{"c"})},
			WithheldCaps: []string{"d"},
		})
		base, loaded, caps, held := capsOf(ts)
		if !agentSlicesEqual(base, []string{"a"}) || !agentSlicesEqual(loaded, []string{"c"}) || !agentSlicesEqual(caps, []string{"a", "c"}) || !agentSlicesEqual(held, []string{"b", "d"}) {
			t.Fatalf("toolset = %+v", ts)
		}
		// 再加载 s1 后：b 解锁（c 保持已加载）。
		ts = ComputeAgentToolset(AgentToolsetInput{
			AllowedCaps:  []string{"a", "b", "c", "d"},
			CallableCaps: []string{"a", "b", "c", "d"},
			AvailableSkills: []AgentSkillToolScope{
				skill("s1", []string{"b", "e"}, []string{"b"}),
				skill("s2", []string{"c"}, []string{"c"}),
				skill("s3", []string{"b"}, nil),
			},
			LoadedSkills: []AgentSkillToolScope{
				skill("s2", []string{"c"}, []string{"c"}),
				skill("s1", []string{"b", "e"}, []string{"b"}),
			},
			WithheldCaps: []string{"d"},
		})
		base, loaded, caps, held = capsOf(ts)
		if !agentSlicesEqual(base, []string{"a"}) || !agentSlicesEqual(loaded, []string{"b", "c"}) || !agentSlicesEqual(caps, []string{"a", "b", "c"}) || !agentSlicesEqual(held, []string{"d"}) {
			t.Fatalf("toolset(加载 2 个) = %+v", ts)
		}
	})
	t.Run("空 allowedCaps：不授予任何能力（不是不限制）", func(t *testing.T) {
		ts := ComputeAgentToolset(AgentToolsetInput{CallableCaps: []string{"a", "b"}})
		if len(ts.Caps) != 0 || len(ts.BaseCaps) != 0 || len(ts.LoadedCaps) != 0 {
			t.Fatalf("toolset = %+v", ts)
		}
	})
	t.Run("重复/空白项去重且保持 callable 顺序", func(t *testing.T) {
		ts := ComputeAgentToolset(AgentToolsetInput{
			AllowedCaps:  []string{"b", "a", "b", " ", "a"},
			CallableCaps: []string{"b", "", "a", "b"},
		})
		if !agentSlicesEqual(ts.Caps, []string{"b", "a"}) || !agentSlicesEqual(ts.BaseCaps, []string{"b", "a"}) {
			t.Fatalf("toolset = %+v", ts)
		}
	})
}

func agentSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

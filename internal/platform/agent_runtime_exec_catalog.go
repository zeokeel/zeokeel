package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 能力目录 / Principal / Skill 运行时视图 ----

// normalizeAgentCapIDs 去除空白项并保序去重（元工具名不作为能力）。
func normalizeAgentCapIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		c := trimAgentCap(raw)
		if c == "" || isAgentMetaTool(c) || slices.Contains(out, c) {
			continue
		}
		out = append(out, c)
	}
	return out
}

func isAgentMetaTool(name string) bool {
	switch name {
	case AgentToolLoadSkill, AgentToolFinish, AgentToolAskUser, AgentToolBash, AgentToolSearchCaps, AgentToolDescribeCap, AgentToolInvokeCap,
		AgentToolBrowserTabs, AgentToolBrowserOpen, AgentToolBrowserRun, AgentToolBrowserConnect,
		AgentToolBrowserRead, AgentToolBrowserScreenshot, AgentToolBrowserWait, AgentToolBrowserClick, AgentToolBrowserType,
		AgentToolBrowserSelect, AgentToolBrowserPress, AgentToolBrowserScroll, AgentToolBrowserBack, AgentToolBrowserClose,
		AgentToolMemorySearch, AgentToolMemorySave, AgentToolMemoryForget,
		AgentToolWebSearch, AgentToolWebFetch,
		AgentToolReadFile, AgentToolListFiles, AgentToolSearchFiles, AgentToolEditFile, AgentToolWriteFile, AgentToolPresentFiles,
		AgentToolPresentChart, AgentToolPresentForm,
		AgentToolUpdatePlan, AgentToolSaveSkillNote,
		AgentToolKBList, AgentToolKBSearch, AgentToolKBReadPage,
		AgentToolConnectorRun, AgentToolConnectorGuide, AgentToolConnectorSend, AgentToolSpawnSubtasks,
		AgentToolSpawnTask, AgentToolTaskStatus, AgentToolWaitUntil, AgentToolShellExec, AgentToolShellOutput, AgentToolShellKill:
		return true
	}
	return false
}

// agentPrincipalOf 构造工具调用 / 能力查询用的 ChannelAgent Principal（第 10.1.1、20.4.2 节）：
// ClientID = "agent:<task_id>"、AllowedCaps = 任务卡 allowedCaps、AgentOrigin = 任务 origin（空按最保守的 autonomous）。
func agentPrincipalOf(task *Task) *contract.Principal {
	origin := string(task.Origin)
	if origin != contract.AgentOriginUserDirective && origin != contract.AgentOriginAutonomous {
		origin = contract.AgentOriginAutonomous
	}
	return &contract.Principal{
		UserID:      task.UserID,
		ClientID:    "agent:" + task.ID.String(),
		Channel:     contract.ChannelAgent,
		AllowedCaps: append([]string(nil), task.AllowedCaps...),
		AgentOrigin: origin,
		Env:         contract.EnvProd,
	}
}

// agentToolInfos 读取调用者当前可调能力（用于工具集与工具定义）：优先注入的 AgentToolCatalog（cmd 以 registry.ListFor 适配），
// 退化时使用 CapabilityCatalog.CapabilityInfo + SkillCapabilityCatalog.CallableCapabilities。
func (s *Service) agentToolInfos(ctx context.Context, p *contract.Principal) ([]AgentToolInfo, error) {
	opts := s.agentRuntimeOptions()
	if opts.Tools != nil {
		infos, err := opts.Tools.AgentTools(ctx, p)
		if err != nil {
			return nil, err
		}
		out := make([]AgentToolInfo, 0, len(infos))
		seen := map[string]bool{}
		for _, info := range infos {
			info.ID = trimAgentCap(info.ID)
			if info.ID == "" || isAgentMetaTool(info.ID) || seen[info.ID] {
				continue
			}
			seen[info.ID] = true
			if info.Title == "" {
				info.Title = info.ID
			}
			if len(bytes.TrimSpace(info.Input)) == 0 {
				info.Input = json.RawMessage(`{"type":"object"}`)
			}
			out = append(out, info)
		}
		return out, nil
	}
	cat, ok := s.d.Catalog.(SkillCapabilityCatalog)
	if !ok {
		return []AgentToolInfo{}, nil
	}
	ids, err := cat.CallableCapabilities(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("读取可调能力: %w", err)
	}
	ids = normalizeAgentCapIDs(ids)
	infos := make([]AgentToolInfo, 0, len(ids))
	for _, id := range ids {
		info := AgentToolInfo{ID: id, Title: id, Kind: contract.KindMutation} // 未知类别按最保守的写操作处理（副作用=true）
		if ci, ok := s.d.Catalog.CapabilityInfo(id); ok {
			if ci.Title != "" {
				info.Title = ci.Title
			}
			info.Input = ci.Input
		}
		if len(bytes.TrimSpace(info.Input)) == 0 {
			info.Input = json.RawMessage(`{"type":"object"}`)
		}
		infos = append(infos, info)
	}
	return infos, nil
}

// AgentCallableCapabilities 返回用户当前可调能力（个人助理入口计算 allowedCaps 用；与运行时工具集同口径）。
func (s *Service) AgentCallableCapabilities(ctx context.Context, userID uuid.UUID) ([]string, error) {
	p := &contract.Principal{UserID: userID, ClientID: contract.ClientWebConsole, Channel: contract.ChannelAgent, AgentOrigin: contract.AgentOriginAutonomous}
	infos, err := s.agentToolInfos(ctx, p)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(infos))
	for _, info := range infos {
		ids = append(ids, info.ID)
	}
	return normalizeAgentCapIDs(ids), nil
}

// agentSkillRuntime 是当前回合的 Skill 视图：可用索引、已加载（有效能力 + 定义）、withheld 能力。
type agentSkillRuntime struct {
	Available     []AgentSkillToolScope
	Loaded        []AgentSkillToolScope
	LoadedOrder   []string
	LoadedDefs    map[string]*SkillDefinition
	UnloadedIndex []SkillIndex
	Withheld      []string
	UsedSkills    []TaskLoadedSkill
	UsedMap       map[string]json.RawMessage
}

func parseAgentWithheldCaps(raw json.RawMessage) []string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var caps []string
	if json.Unmarshal(raw, &caps) != nil {
		return nil
	}
	return normalizeAgentCapIDs(caps)
}

// agentSkillRuntimeFor 计算当前回合的 Skill 运行时视图（每次调用重新计算，不复用缓存）。
func (s *Service) agentSkillRuntimeFor(ctx context.Context, task *Task, callable []string) (*agentSkillRuntime, error) {
	usedSkills, usedMap, err := parseTaskUsedSkills(task.Used)
	if err != nil {
		return nil, err
	}
	rt := &agentSkillRuntime{
		LoadedDefs: map[string]*SkillDefinition{}, UsedSkills: usedSkills, UsedMap: usedMap,
		Available: []AgentSkillToolScope{}, Loaded: []AgentSkillToolScope{},
		Withheld: parseAgentWithheldCaps(usedMap["revokedSkillCaps"]),
	}
	index, err := s.SkillsForUser(ctx, task.UserID)
	if err != nil {
		return nil, err
	}
	availableDefs := map[string]*SkillDefinition{}
	for _, it := range index {
		def, err := s.SkillForUser(ctx, task.UserID, it.Name)
		if err != nil {
			if agentIsTerminalErr(err) {
				continue
			}
			return nil, err
		}
		availableDefs[it.Name] = def
		rt.Available = append(rt.Available, AgentSkillToolScope{Name: def.Name, Capabilities: append([]string(nil), def.Capabilities...)})
	}
	loadedNames := map[string]bool{}
	for _, sk := range usedSkills {
		loadedNames[sk.Name] = true
		caps := append([]string(nil), sk.Capabilities...)
		def := availableDefs[sk.Name]
		if len(caps) == 0 {
			if def != nil {
				caps = append([]string(nil), def.Capabilities...)
			} else if d, err := s.SkillForUser(ctx, task.UserID, sk.Name); err == nil {
				def = d
				caps = append([]string(nil), d.Capabilities...)
			}
		}
		if def != nil {
			rt.LoadedDefs[sk.Name] = def
		}
		effective := IntersectSkillCaps(caps, callable, task.AllowedCaps)
		rt.LoadedOrder = append(rt.LoadedOrder, sk.Name)
		rt.Loaded = append(rt.Loaded, AgentSkillToolScope{Name: sk.Name, Capabilities: caps, EffectiveCaps: effective})
	}
	for _, it := range index {
		if !loadedNames[it.Name] {
			rt.UnloadedIndex = append(rt.UnloadedIndex, it)
		}
	}
	return rt, nil
}

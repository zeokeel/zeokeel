package platform

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"slices"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Agent 工具名映射与工具集瘦身（第 20.4.2 节、ADR-195）。
//
// 模型提供方（Anthropic / OpenAI）只接受 ^[A-Za-z0-9_-]{1,64}$ 的工具名，而能力 ID 带点号（platform.x.y / <app>.<obj>.<verb>）。
// 发给模型的工具名按 assistant.ToolName 的规则点转下划线；非法字符替换为下划线；超长、与元工具同名或在同一请求内冲突时
// 改用「截断前缀 + 能力 ID 的 FNV 哈希」形式（只取决于能力 ID 本身，跨回合稳定）。模型返回的工具名经同一张表还原为能力 ID；
// 为兼容旧检查点与测试替身，原样的能力 ID 也接受。
//
// 可调能力较多时（> agentDirectToolLimit）不再每回合下发全部工具定义：只直接下发核心工具（已加载 Skill 的能力 + 调用方指定的常用能力），
// 其余能力经三个目录工具使用：search_capabilities（搜索）、describe_capability（看参数）、invoke_capability（调用）。
// 目录工具调用的能力与直接调用走同一条执行路径（写前记录、预算、确认、审批）。

const (
	AgentToolSearchCaps  = "search_capabilities"
	AgentToolDescribeCap = "describe_capability"
	AgentToolInvokeCap   = "invoke_capability"

	// agentDirectToolLimit 是直接下发能力工具的上限：可调能力不超过它时全部直接下发，否则进入目录模式。
	agentDirectToolLimit = 40
	// agentModelToolNameMax 是提供方工具名长度上限。
	agentModelToolNameMax = 64
	// agentSearchDefaultLimit / agentSearchMaxLimit 是 search_capabilities 返回条数。
	agentSearchDefaultLimit = 10
	agentSearchMaxLimit     = 30
)

const (
	agentSearchCapsSchema  = `{"type":"object","properties":{"query":{"type":"string","maxLength":200,"description":"要找的操作，用业务词描述（如「客户 查询」「请假 提交」）；留空列出常用项"},"limit":{"type":"integer","minimum":1,"maximum":30}},"additionalProperties":false}`
	agentDescribeCapSchema = `{"type":"object","properties":{"tool":{"type":"string","minLength":1,"maxLength":200,"description":"search_capabilities 返回的 tool 名"}},"required":["tool"],"additionalProperties":false}`
	agentInvokeCapSchema   = `{"type":"object","properties":{"tool":{"type":"string","minLength":1,"maxLength":200,"description":"search_capabilities 返回的 tool 名"},"input":{"type":"object","description":"按 describe_capability 给出的参数 schema 填写"}},"required":["tool"],"additionalProperties":false}`
)

// agentModelToolNameBase 按点转下划线规则生成工具名（非法字符替换为下划线）；不处理长度与冲突。
func agentModelToolNameBase(capID string) string {
	var b strings.Builder
	for _, r := range capID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "tool"
	}
	return b.String()
}

// agentModelToolNameHashed 生成「截断前缀 + 8 位哈希」形式的工具名（只取决于能力 ID）。
func agentModelToolNameHashed(capID string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(capID))
	suffix := fmt.Sprintf("_%08x", h.Sum32())
	base := agentModelToolNameBase(capID)
	if max := agentModelToolNameMax - len(suffix); len(base) > max {
		base = base[:max]
	}
	return base + suffix
}

// agentToolNameMap 是一次请求内「能力 ID ⇄ 模型工具名」的双向映射。
type agentToolNameMap struct {
	byCap  map[string]string
	byName map[string]string
}

// agentToolNameAliases 是少数能力的固定工具名（不按点转下划线规则，ADR-301）：员工与模型都更容易理解。
// bounded: 只读常量表，初始化后不再写入。
var agentToolNameAliases = map[string]string{
	assistantFileAttachID: AgentToolSaveFileToRecord,
}

// agentAlwaysCoreTools 在目录模式下也总是直接下发（ADR-301）。
var agentAlwaysCoreTools = []string{assistantFileAttachID}

func newAgentToolNames(capIDs []string) *agentToolNameMap {
	n := &agentToolNameMap{byCap: map[string]string{}, byName: map[string]string{}}
	ids := make([]string, 0, len(capIDs))
	baseCount := map[string]int{}
	for _, id := range capIDs {
		if id == "" || n.byCap[id] != "" || slices.Contains(ids, id) {
			continue
		}
		ids = append(ids, id)
		baseCount[agentModelToolNameBase(id)]++
	}
	for _, id := range ids {
		if alias, ok := agentToolNameAliases[id]; ok {
			n.byCap[id] = alias
			n.byName[alias] = id
			continue
		}
		base := agentModelToolNameBase(id)
		name := base
		if len(base) > agentModelToolNameMax || baseCount[base] > 1 || isAgentMetaTool(base) {
			name = agentModelToolNameHashed(id)
		}
		// 哈希形式仍冲突（极小概率）时追加序号，保证同一请求内唯一。
		for i := 2; n.byName[name] != ""; i++ {
			suffix := fmt.Sprintf("_%d", i)
			name = agentModelToolNameHashed(id)
			if len(name)+len(suffix) > agentModelToolNameMax {
				name = name[:agentModelToolNameMax-len(suffix)]
			}
			name += suffix
		}
		n.byCap[id] = name
		n.byName[name] = id
	}
	return n
}

// name 返回能力的模型工具名（未登记的能力按规则即时生成）。
func (n *agentToolNameMap) name(capID string) string {
	if v, ok := n.byCap[capID]; ok {
		return v
	}
	if alias, ok := agentToolNameAliases[capID]; ok {
		return alias
	}
	base := agentModelToolNameBase(capID)
	if len(base) > agentModelToolNameMax || isAgentMetaTool(base) {
		return agentModelToolNameHashed(capID)
	}
	return base
}

// capID 把模型返回的工具名还原为能力 ID；也接受原样的能力 ID（旧检查点/测试替身）。
func (n *agentToolNameMap) capID(name string) (string, bool) {
	if id, ok := n.byName[name]; ok {
		return id, true
	}
	if _, ok := n.byCap[name]; ok {
		return name, true
	}
	return "", false
}

// agentToolIndex 是一次回合的工具视图：发给模型的定义、全部可调能力（含目录模式下未直接下发的）与名称映射。
type agentToolIndex struct {
	Defs    []AgentToolDef
	Known   map[string]AgentToolInfo // 能力 ID → 元数据（本回合可调用的全部能力）
	Order   []string                 // 可调用能力按工具集顺序
	Names   *agentToolNameMap
	Catalog bool // 是否处于目录模式
}

// buildAgentToolDefs 按工具集构造模型工具定义：能力较少时全部直接下发；否则直接下发核心工具（已加载 Skill 的能力 + core）
// 并追加目录工具。元工具（load_skill / finish / ask_user / bash）总是追加。
func buildAgentToolDefs(toolset AgentToolset, infos []AgentToolInfo, core []string, shellEnabled bool) agentToolIndex {
	byID := make(map[string]AgentToolInfo, len(infos))
	for _, info := range infos {
		byID[info.ID] = info
	}
	ix := agentToolIndex{Known: map[string]AgentToolInfo{}}
	for _, id := range toolset.Caps {
		info, ok := byID[id]
		if !ok {
			continue
		}
		if len(bytes.TrimSpace(info.Input)) == 0 {
			info.Input = json.RawMessage(`{"type":"object"}`)
		}
		ix.Known[id] = info
		ix.Order = append(ix.Order, id)
	}
	ix.Names = newAgentToolNames(ix.Order)
	direct := ix.Order
	if len(ix.Order) > agentDirectToolLimit {
		ix.Catalog = true
		pick := map[string]bool{}
		for _, id := range toolset.LoadedCaps {
			pick[id] = true
		}
		for _, id := range core {
			pick[id] = true
		}
		for _, id := range agentAlwaysCoreTools {
			pick[id] = true
		}
		direct = make([]string, 0, agentDirectToolLimit)
		for _, id := range ix.Order {
			if pick[id] && len(direct) < agentDirectToolLimit {
				direct = append(direct, id)
			}
		}
	}
	defs := make([]AgentToolDef, 0, len(direct)+8)
	for _, id := range direct {
		info := ix.Known[id]
		defs = append(defs, AgentToolDef{Name: ix.Names.name(id), CapabilityID: id, Title: info.Title, Description: agentToolDescription(info), InputSchema: info.Input})
	}
	if ix.Catalog {
		defs = append(defs,
			AgentToolDef{Name: AgentToolSearchCaps, Title: "查找可用操作", Description: fmt.Sprintf("当前可用的业务操作共 %d 个，未全部列为工具。按业务词搜索可用操作，返回 tool 名、标题与是否为写操作。", len(ix.Order)), InputSchema: json.RawMessage(agentSearchCapsSchema)},
			AgentToolDef{Name: AgentToolDescribeCap, Title: "查看操作参数", Description: "查看某个操作（search_capabilities 返回的 tool 名）的说明与参数 schema。", InputSchema: json.RawMessage(agentDescribeCapSchema)},
			AgentToolDef{Name: AgentToolInvokeCap, Title: "执行操作", Description: "执行某个操作：tool 为 search_capabilities 返回的 tool 名，input 按 describe_capability 的参数 schema 填写。写操作同样受确认与预算约束。", InputSchema: json.RawMessage(agentInvokeCapSchema)},
		)
	}
	defs = append(defs,
		AgentToolDef{Name: AgentToolLoadSkill, Title: "加载 Skill", Description: "按名称加载一个可用的 Skill：返回完整说明，并把其能力加入本任务后续回合的工具集。", InputSchema: json.RawMessage(agentLoadSkillSchema)},
		AgentToolDef{Name: AgentToolFinish, Title: "提交结果", Description: "任务完成时调用：提交给用户的结果摘要并结束任务。", InputSchema: json.RawMessage(agentFinishSchema)},
		AgentToolDef{Name: AgentToolAskUser, Title: "向用户提问", Description: "信息不足时向用户提出结构化问题（每次至多 3 个问题、每题至多 8 个选项）；调用后任务进入等待用户回答。", InputSchema: json.RawMessage(agentAskUserSchema)},
	)
	if shellEnabled {
		defs = append(defs, AgentToolDef{Name: AgentToolBash, Title: "执行命令", Description: agentBashToolDescription, InputSchema: json.RawMessage(agentBashSchema)})
		defs = append(defs, agentShellJobToolDefs()...) // 后台命令 shell_exec / shell_output / shell_kill（E3，ADR-473）
	}
	ix.Defs = defs
	return ix
}

func agentToolDescription(info AgentToolInfo) string {
	desc := info.Title
	if info.Description != "" {
		if desc == "" {
			desc = info.Description
		} else if info.Description != desc {
			desc = desc + "：" + info.Description
		}
	}
	return desc
}

// agentSearchCapabilities 在本回合可调用的能力中按关键词搜索（标题/说明/能力 ID，不区分大小写；多个词按命中数排序）。
func agentSearchCapabilities(ix agentToolIndex, query string, limit int) []map[string]any {
	if limit <= 0 {
		limit = agentSearchDefaultLimit
	}
	if limit > agentSearchMaxLimit {
		limit = agentSearchMaxLimit
	}
	terms := strings.Fields(strings.ToLower(query))
	type hit struct {
		id    string
		score int
		pos   int
	}
	hits := []hit{}
	for pos, id := range ix.Order {
		info := ix.Known[id]
		hay := strings.ToLower(id + " " + agentModelToolNameBase(id) + " " + info.Title + " " + info.Description)
		score := 0
		for _, t := range terms {
			if strings.Contains(hay, t) {
				score++
			}
		}
		if len(terms) > 0 && score == 0 {
			continue
		}
		hits = append(hits, hit{id: id, score: score, pos: pos})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].pos < hits[j].pos
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]map[string]any, 0, len(hits))
	for _, h := range hits {
		info := ix.Known[h.id]
		m := map[string]any{"tool": ix.Names.name(h.id), "title": info.Title, "write": info.Kind != contract.KindQuery}
		if info.Description != "" {
			m["description"] = truncateAgentRunes(info.Description, 200)
		}
		out = append(out, m)
	}
	return out
}

// agentDescribeCapability 返回一个能力的说明与参数 schema（供 invoke_capability 使用）。
func agentDescribeCapability(ix agentToolIndex, tool string) (map[string]any, bool) {
	id, ok := ix.Names.capID(strings.TrimSpace(tool))
	if !ok {
		return nil, false
	}
	info, ok := ix.Known[id]
	if !ok {
		return nil, false
	}
	m := map[string]any{
		"tool": ix.Names.name(id), "title": info.Title, "description": info.Description,
		"write": info.Kind != contract.KindQuery, "inputSchema": json.RawMessage(info.Input),
	}
	if info.Confirm == contract.ConfirmHuman || info.Risk == contract.RiskHigh {
		m["needsConfirmation"] = true
	}
	return m, true
}

// AgentModelToolName 返回满足提供方约束的工具名：已合法的名称原样返回（元工具、已映射的工具名），
// 否则按点转下划线规则映射（旧检查点中带点号的历史 tool_use 名称在发送前经此规整）。
func AgentModelToolName(name string) string {
	if name != "" && len(name) <= agentModelToolNameMax && agentModelToolNameBase(name) == name {
		return name
	}
	base := agentModelToolNameBase(name)
	if len(base) > agentModelToolNameMax {
		return agentModelToolNameHashed(name)
	}
	return base
}

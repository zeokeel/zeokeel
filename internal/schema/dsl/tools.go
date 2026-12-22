package dsl

import (
	"regexp"
	"strings"
)

// Tool 是应用端点上一个由 DSL 生成（或每个应用固定生成）的能力及其 MCP 工具名（第 10.2、10.4 节）。
type Tool struct {
	Capability string // 能力 ID，如 crm.opportunity.win
	Name       string // MCP 工具名，如 opportunity_win
	Tier       Tier
	Object     string // 对象级能力的对象名
	Verb       string // 生成动词、流转名或动作名
}

// MaxToolNameLength 是 MCP 工具名的最大长度（第 10.2 节）。
const MaxToolNameLength = 48

var toolNameRe = regexp.MustCompile(`^[a-z0-9_]+$`)

// appDomainTools 是每个应用固定生成的领域能力（第 10.4.2 节），值为默认层级。
// catalog_* 只在 exposure: progressive 时生成，search 只在有对象声明 search.fields 时生成，sql.query 只在 BI 开启时生成。
// 仅界面（hidden、Expose.MCP = false）且不在下表中的能力（assistant.status、assistant.conversation.*）没有工具名。
var appDomainTools = []struct {
	cap  string
	tier Tier
}{
	{"ui.manifest", TierExtended},
	{"approval.list_tasks", TierCore}, {"approval.list_instances", TierCore}, {"approval.get", TierCore},
	{"approval.decide", TierCore}, {"approval.withdraw", TierCore},
	{"approval.transfer", TierExtended}, {"approval.add_signer", TierExtended}, {"approval.return_to", TierExtended}, {"approval.reassign", TierExtended},
	{"file.upload", TierCore}, {"file.extract_text", TierCore}, {"file.get", TierCore},
	{"job.get", TierCore}, {"job.cancel", TierCore},
	{"dsl.get", TierExtended}, {"dsl.schema", TierExtended}, {"dsl.versions", TierExtended},
	{"dsl.outline", TierExtended}, {"dsl.read", TierExtended}, {"dsl.search", TierExtended}, {"dsl.refs", TierExtended},
	{"dsl.draft.get", TierExtended}, {"dsl.draft.validate", TierExtended}, {"dsl.draft.plan", TierExtended},
	{"dsl.draft.save", TierExtended}, {"dsl.draft.revert", TierExtended}, {"dsl.publish", TierExtended}, {"dsl.rollback", TierExtended},
	{"dsl.adopt", TierExtended}, {"dsl.alias.expire", TierExtended}, {"dsl.load_status", TierExtended},
	{"migration.get", TierExtended}, {"migration.list", TierExtended}, {"migration.drift_check", TierExtended},
	{"migration.resume", TierExtended}, {"migration.abort", TierExtended}, {"migration.drift_accept", TierExtended},
	{"migration.drift_repair", TierExtended},
	{"role.list", TierExtended}, {"role.members", TierExtended}, {"role.bind", TierExtended}, {"role.unbind", TierExtended},
	{"trash.list", TierExtended}, {"trash.restore", TierExtended}, {"trash.purge", TierExtended},
	{"flow.list", TierExtended}, {"flow.get", TierExtended}, {"flow.cancel", TierExtended},
	{"inbound.list", TierExtended}, {"inbound.logs", TierExtended},
	{"bi.credentials.reset", TierExtended},
	{"secret.list", TierHidden}, {"secret.set", TierHidden}, {"secret.delete", TierHidden},
	{"comment.list", TierExtended}, {"comment.create", TierExtended}, {"comment.delete", TierExtended},
	{"view.save", TierHidden}, {"view.delete", TierHidden},
	{"assistant.chat", TierHidden},
}

// objectVerbTier 是每个对象生成的能力（第 10.4.1 节）。tier 为空表示取对象的 mcp.tier。
var objectVerbs = []struct {
	verb string
	tier Tier
}{
	{"query", TierCore}, {"get", TierCore}, {"aggregate", TierCore},
	{"create", ""}, {"update", ""},
	{"assign", TierExtended}, {"delete", TierExtended}, {"restore", TierExtended}, {"history", TierExtended},
	{"share", TierExtended}, {"unshare", TierExtended}, {"shares", TierExtended},
	{"bulk_update", TierExtended}, {"bulk_transition", TierExtended}, {"bulk_delete", TierExtended},
	{"import", TierExtended}, {"export", TierExtended},
}

// ToolNameOf 把能力 ID（去掉 "<app>." 前缀后）转换为 MCP 工具名：点换成下划线。
func ToolNameOf(path string) string { return strings.ReplaceAll(path, ".", "_") }

// Tools 返回应用端点的全部生成能力与 MCP 工具名（对象级名称已应用 mcp.names 覆盖）。
func (a *App) Tools() []Tool {
	var out []Tool
	historyDefault := true
	exposure := "progressive"
	if a.Application != nil {
		historyDefault = a.Application.Spec.HistoryEnabled()
		exposure = a.Application.Spec.MCPExposure()
	}
	hasSearch, declaredSearch := false, false
	for _, o := range a.Objects {
		name := o.Metadata.Name
		objTier := o.Spec.ObjectTier()
		tierOf := func(t Tier) Tier {
			if objTier == TierHidden {
				return TierHidden
			}
			if t == "" {
				return objTier
			}
			return t
		}
		add := func(verb string, t Tier) {
			tool := name + "_" + verb
			if o.Spec.MCP != nil && o.Spec.MCP.Names[verb] != "" {
				tool = o.Spec.MCP.Names[verb]
			}
			out = append(out, Tool{Capability: a.Key + "." + name + "." + verb, Name: tool, Tier: tierOf(t), Object: name, Verb: verb})
		}
		history := historyDefault
		if o.Spec.History != nil {
			history = *o.Spec.History
		}
		for _, ov := range objectVerbs {
			if o.Spec.Disabled(ov.verb) || (ov.verb == "history" && !history) {
				continue
			}
			add(ov.verb, ov.tier)
		}
		if sm := o.Spec.StateMachine; sm != nil {
			for _, tr := range sm.Transitions {
				add(tr.Name, "")
			}
		}
		for _, ac := range a.ObjectActions(name) {
			add(ac.Metadata.Name, "")
		}
		for _, c := range a.ObjectConversions(name) {
			add(c.Metadata.Name, "") // 转换能力 <app>.<from>.<name>（ADR-066），层级同 update
		}
		if len(o.SearchFields()) > 0 {
			hasSearch = true
		}
		declaredSearch = declaredSearch || o.DeclaresSearch()
	}
	for _, ac := range a.AppActions() {
		t := TierExtended
		if ac.Spec.MCP != nil && ac.Spec.MCP.Tier != "" {
			t = ac.Spec.MCP.Tier
		}
		out = append(out, Tool{Capability: a.Key + "." + ac.Metadata.Name, Name: ac.Metadata.Name, Tier: t, Verb: ac.Metadata.Name})
	}
	fixed := func(path string, t Tier) {
		out = append(out, Tool{Capability: a.Key + "." + path, Name: ToolNameOf(path), Tier: t})
	}
	searchAt := -1
	if hasSearch {
		searchAt = len(out)
		fixed("search", TierExtended) // 层级在最后确定（见下）
	}
	if exposure == "progressive" {
		fixed("catalog.search", TierCore)
		fixed("catalog.describe", TierCore)
		fixed("catalog.invoke", TierCore)
	}
	for _, d := range appDomainTools {
		fixed(d.cap, d.tier)
	}
	if a.Application != nil && a.Application.Spec.BI != nil && a.Application.Spec.BI.Enabled {
		fixed("sql.query", TierExtended) // 只在 spec.bi.enabled 时生成（第 10.4.5 节）
	}
	// <app>.search 的层级（ADR-103）：有对象显式声明 search.fields、且其余 core 工具未达 MaxCoreTools 时为 core；
	// 只有标题与编号兜底检索、或 core 层已满时为 extended（可经 catalog_search 发现），不挤占 core 层上限。
	if searchAt >= 0 && declaredSearch {
		core := 0
		for _, t := range out {
			if t.Tier == TierCore {
				core++
			}
		}
		if core < MaxCoreTools {
			out[searchAt].Tier = TierCore
		}
	}
	return out
}

// SearchTier 返回 <app>.search 工具的层级（见 Tools）；应用没有可检索对象时为空。
func (a *App) SearchTier() Tier {
	for _, t := range a.Tools() {
		if t.Capability == a.Key+".search" {
			return t.Tier
		}
	}
	return ""
}

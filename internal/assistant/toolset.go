package assistant

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// CapabilityInfo 是助手需要的能力描述（由 cmd/zeokeel 以 registry.ListFor 的结果适配）。
type CapabilityInfo struct {
	ID          string
	Title       string
	Description string
	Kind        contract.Kind
	Input       json.RawMessage // inputSchema 原始文档
	// 以下用于可调用能力索引与 capability_describe（第 14.3.1 节）。
	Output     json.RawMessage // outputSchema 原始文档
	Examples   []contract.Example
	Risk       contract.Risk
	Confirm    contract.ConfirmPolicy
	Idempotent bool
	Source     contract.Source
}

// Catalog 列出调用者在应用中有权调用、且对其通道暴露的能力（registry 实现，cmd/zeokeel 注入）。
// 助手以 AssistantPrincipal 调用，因此只会得到 Expose.MCP = true 的能力（第 10.5 节第 ① 步）。
type Catalog interface {
	ListFor(ctx context.Context, p *contract.Principal, app string) ([]CapabilityInfo, error)
}

// 助手工具集中的应用领域能力（第 14.3.1 节；去掉 "<app>." 前缀）→ 期望的类别。v2 起除一个窄例外外全部为 query：
// 助手不能调用 dsl.draft.save、dsl.publish 或任何其他 mutation（allowTestWrites 下测试环境的 <obj>.create 除外）——
// 草稿只由用户接受提议时写入，正式发布与迁移操作只由用户在界面上完成。
// 窄例外（ADR-468）：testenv.sync（job，只把当前草稿同步到测试版，数据可丢弃、不影响正式版，以 unique_key 去重）
// 让助手在用户接受修复后重试测试版同步；同领域的 reset / clear / seed 仍不在工具集中。
// bounded: 只读常量表，初始化后不再写入。
var fixedTools = map[string]contract.Kind{
	"dsl.get":            contract.KindQuery,
	"dsl.schema":         contract.KindQuery,
	"dsl.versions":       contract.KindQuery,
	"dsl.draft.get":      contract.KindQuery,
	"dsl.draft.validate": contract.KindQuery,
	"dsl.draft.plan":     contract.KindQuery,
	// 大应用的按需读取（ADR-511）
	"dsl.outline":    contract.KindQuery,
	"dsl.read":       contract.KindQuery,
	"dsl.search":     contract.KindQuery,
	"dsl.refs":       contract.KindQuery,
	"migration.get":  contract.KindQuery,
	"migration.list": contract.KindQuery,
	"ui.manifest":    contract.KindQuery,
	"testenv.get":    contract.KindQuery,
	"testenv.sync":   contract.KindJob, // 窄例外：重试测试版同步（见上）
	// 读取失败原因（ADR-468）：能力加载状态（被丢弃的能力及原因）与结构漂移检测
	"dsl.load_status":       contract.KindQuery,
	"migration.drift_check": contract.KindQuery,
}

// 内部工具（第 14.3.1 节）：由助手适配层执行，不是能力。
const (
	ToolProposeChanges = "propose_changes"
	ToolAskUser        = "ask_user"
)

// 对象名禁止使用的领域名（第 10.2 节保留名）：<领域>.query 不是对象查询。
// bounded: 只读常量表，初始化后不再写入。
var reservedDomains = map[string]bool{
	"file": true, "approval": true, "job": true, "catalog": true, "confirmation": true, "dsl": true,
	"migration": true, "role": true, "trash": true, "ui": true, "search": true, "assistant": true,
	"comment": true, "audit": true, "webhook": true, "view": true, "sql": true, "flow": true, "bi": true, "secret": true,
}

// ToolName 按第 10.2 节规则生成发给模型的工具名：去掉 "<app>." 前缀，点换成下划线。
func ToolName(app, id string) string {
	return strings.ReplaceAll(strings.TrimPrefix(id, app+"."), ".", "_")
}

// objectVerb 返回 <app>.<obj>.<verb> 中的对象名与动词；不是对象能力时返回空。
func objectVerb(rest string) (string, string) {
	obj, verb, ok := strings.Cut(rest, ".")
	if !ok || strings.Contains(verb, ".") || reservedDomains[obj] || obj == "" {
		return "", ""
	}
	return obj, verb
}

// objectOf 返回 <app>.<obj>.query / aggregate 中的对象名；不是对象查询时返回空。
func objectOf(rest string) string {
	obj, verb := objectVerb(rest)
	if verb != "query" && verb != "aggregate" {
		return ""
	}
	return obj
}

// ToolsetOptions 是一个对话轮次的工具集选项。
type ToolsetOptions struct {
	// AllowData：用户明确要求查询数据（allowDataQuery，第 14.2 节）；为 false 时不含 <app>.<obj>.query / aggregate。
	AllowData bool
	// AllowTestWrites：在测试版写入示例数据（第 14.9 节）：含 <app>.<obj>.create（以 Principal.Env = test 调用），
	// 且不含正式版的 query / aggregate（即使 AllowData 为 true）。
	AllowTestWrites bool
	// AllowAsk：连续澄清未达上限时含内部工具 ask_user（第 14.3 节第 ② 步）。
	AllowAsk bool
	// AllowDescribe：含内部工具 capability_describe（可调用能力索引可用时，第 14.3.1 节）。
	AllowDescribe bool
	// Data：应用站点的数据问答（mode: data，第 14.10 节）：只含 <app>.<obj>.query / aggregate 与 ask_user，
	// 没有 propose_changes、capability_describe、DSL 与测试版工具。
	Data bool
	// AllowTemplates：构建轮次是否下发模板读取内部工具 template_get（数据问答不下发）。
	AllowTemplates bool
}

// InToolset 判断能力是否属于助手工具集（第 14.3.1 节）：工具集之外的能力（dsl.draft.save、dsl.publish、migration 的
// mutation、testenv 的 reset / clear / seed 及其他任何 mutation）一律不在其中；例外只有 testenv.sync（重试测试版同步，ADR-468）；
// allowTestWrites 时另多出测试环境的 <obj>.create。
func InToolset(app, id string, kind contract.Kind, o ToolsetOptions) bool {
	rest, ok := strings.CutPrefix(id, app+".")
	if !ok || app == "" {
		return false
	}
	if o.Data {
		_, verb := objectVerb(rest)
		return (verb == "query" || verb == "aggregate") && kind == contract.KindQuery
	}
	if want, ok := fixedTools[rest]; ok {
		return kind == want
	}
	switch _, verb := objectVerb(rest); verb {
	case "query", "aggregate":
		return o.AllowData && !o.AllowTestWrites && kind == contract.KindQuery
	case "create":
		return o.AllowTestWrites && kind == contract.KindMutation
	}
	return false
}

// ToolDef 是发给模型的工具定义。
type ToolDef struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}

// Toolset 是一次对话轮次的工具集：工具名 → 能力 ID 的映射（不靠字符串拆分还原，第 10.2 节）与内部工具。
type Toolset struct {
	defs     []ToolDef
	byName   map[string]string
	testEnv  map[string]bool // 在测试环境调用的工具（allowTestWrites 下的 <obj>.create）
	internal map[string]bool
	objects  []string
}

// NewToolset 从 Catalog 结果中筛选助手工具集，并加入内部工具 propose_changes 与（AllowAsk 时）ask_user。
func NewToolset(app string, caps []CapabilityInfo, o ToolsetOptions) *Toolset {
	ts := &Toolset{byName: map[string]string{}, testEnv: map[string]bool{}, internal: map[string]bool{}}
	objs := map[string]bool{}
	for _, c := range caps {
		if !InToolset(app, c.ID, c.Kind, o) {
			continue
		}
		name := ToolName(app, c.ID)
		if _, dup := ts.byName[name]; dup {
			continue
		}
		ts.byName[name] = c.ID
		desc := c.Description
		if desc == "" {
			desc = c.Title
		} else if c.Title != "" && c.Title != c.ID {
			desc = c.Title + "：" + desc
		}
		rest := strings.TrimPrefix(c.ID, app+".")
		if obj, verb := objectVerb(rest); verb == "create" && obj != "" {
			ts.testEnv[name] = true
			desc = "【测试版】" + desc + "（只写入测试版，用于示例数据）"
		}
		ts.defs = append(ts.defs, ToolDef{Name: name, Description: desc, InputSchema: c.Input})
		if ob := objectOf(rest); ob != "" {
			objs[ob] = true
		}
	}
	if !o.Data {
		ts.addInternal(ToolProposeChanges, proposeChangesDesc, proposeChangesSchema)
	}
	if o.AllowAsk {
		ts.addInternal(ToolAskUser, askUserDesc, askUserSchema)
	}
	if o.AllowDescribe && !o.Data {
		ts.addInternal(ToolCapabilityDescribe, capabilityDescribeDesc, capabilityDescribeSchema)
	}
	if o.AllowTemplates && !o.Data {
		ts.addInternal(ToolTemplateGet, templateGetDesc, templateGetSchema)
	}
	sort.Slice(ts.defs, func(i, j int) bool { return ts.defs[i].Name < ts.defs[j].Name })
	for ob := range objs {
		ts.objects = append(ts.objects, ob)
	}
	sort.Strings(ts.objects)
	return ts
}

func (t *Toolset) addInternal(name, desc, schema string) {
	if _, dup := t.byName[name]; dup {
		return
	}
	t.internal[name] = true
	t.defs = append(t.defs, ToolDef{Name: name, Description: desc, InputSchema: json.RawMessage(schema)})
}

// Tools 返回工具定义（按名称排序，保证提示缓存稳定）。
func (t *Toolset) Tools() []ToolDef { return t.defs }

// Resolve 把模型给出的工具名映射为能力 ID；工具集之外的名字与内部工具返回 false。
func (t *Toolset) Resolve(name string) (string, bool) {
	id, ok := t.byName[name]
	return id, ok
}

// Internal 报告 name 是否为本轮可用的内部工具。
func (t *Toolset) Internal(name string) bool { return t.internal[name] }

// TestEnv 报告工具是否在测试环境调用（Principal.Env = test）。
func (t *Toolset) TestEnv(name string) bool { return t.testEnv[name] }

// Objects 返回工具集中可查询的对象名。
func (t *Toolset) Objects() []string { return t.objects }

// testEnvPrincipal 返回在测试环境调用的同一调用者（Principal.Env = test，第 14.9 节）。
func testEnvPrincipal(p *contract.Principal) *contract.Principal {
	q := *p
	q.Env = contract.EnvTest
	return &q
}

// systemFlowPrincipal 是以 system 身份运行的 app 应用流程（第 11.4.2 节）；助手只用它列出流程可调用的能力，从不以它调用。
func systemFlowPrincipal(app string) *contract.Principal {
	return &contract.Principal{UserID: contract.SystemUserID, Channel: contract.ChannelWorkflow, App: app,
		ClientID: "workflow:assistant-catalog"}
}

// AssistantPrincipal 由浏览器会话的 Principal 派生助手调用者：同一用户，Channel = ChannelAssistant，
// ClientID = web-console:assistant（第 10.1.1 节、第 14.1 节）。不拥有任何额外权限。
func AssistantPrincipal(user *contract.Principal) *contract.Principal {
	return &contract.Principal{
		UserID:   user.UserID,
		ClientID: contract.ClientAssistant,
		Channel:  contract.ChannelAssistant,
		AuthTime: user.AuthTime,
	}
}

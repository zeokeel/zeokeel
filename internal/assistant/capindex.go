package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 可调用能力索引与内部工具 capability_describe（第 14.3.1 节）：让模型知道流程（call: zeokeel）、脚本（ctx.call）与
// 跨应用调用可以使用哪些能力及其参数。来源是本轮以助手调用者身份列出的能力（registry.ListFor，已按暴露与能力级授权裁剪），
// 因此只包含当前用户有权调用的能力。系统提示词中放紧凑索引，完整 Schema 由 capability_describe 按需返回。

// ChannelInfo 是一个通知渠道（平台设置 notify.channels）的公开部分：只有名称、类型与推送类别，不含地址与密钥。
type ChannelInfo struct {
	Name  string
	Type  string
	Kinds []string
}

// ChannelSource 列出已启用的通知渠道（platform 实现、cmd/zeokeel 注入；可选）。
type ChannelSource interface {
	NotifyChannels(ctx context.Context) ([]ChannelInfo, error)
}

// ToolCapabilityDescribe 是查看能力完整定义的内部工具。
const ToolCapabilityDescribe = "capability_describe"

// MaxDescribeIDs 是 capability_describe 一次最多查看的能力数；MaxDescribePrefix 是按前缀列出的上限。
const (
	MaxDescribeIDs    = 10
	MaxDescribePrefix = 100
)

// DefaultCapIndexBudget 是系统提示词中可调用能力索引的体积上限（字节，第 14.3.1 节）。
const DefaultCapIndexBudget = 16 << 10

const capabilityDescribeDesc = `查看能力的完整定义（inputSchema、outputSchema、示例、风险、确认策略、能否在流程中调用），用于在 Workflow 的 call: zeokeel、` +
	`Script 的 ctx.call 或 Action 中正确填写参数。ids 为能力 ID（至多 10 个）；或用 prefix（如 "hr." 或 "platform."）列出索引中被省略的能力。` +
	`只返回当前用户有权调用的能力。`

var capabilityDescribeSchema = `{"type":"object","properties":{` +
	`"ids":{"type":"array","minItems":1,"maxItems":10,"items":{"type":"string"},"description":"能力 ID"},` +
	`"prefix":{"type":"string","minLength":1,"description":"按能力 ID 前缀列出（紧凑形式）"}}}`

// 构建类领域：不是业务调用的目标，不进入索引（仍可经 capability_describe 查看）。
// bounded: 只读常量表，初始化后不再写入。
var builderDomains = map[string]bool{
	"dsl": true, "migration": true, "testenv": true, "assistant": true, "catalog": true, "role": true, "trash": true,
	"bi": true, "secret": true, "view": true, "sql": true,
}

// ObjectVerbs 是每个对象生成的能力动词（第 10.4.1 节；与 naming.GeneratedVerbs 一致，由 cmd/zeokeel 的测试保证）。
// 索引中对象能力按此顺序紧凑列出。
var ObjectVerbs = []string{"query", "get", "aggregate", "create", "update", "assign", "delete", "restore",
	"history", "share", "unshare", "shares", "bulk_update", "bulk_transition", "bulk_delete", "import", "export"}

// appCaps 是一个应用在索引中的能力：按对象分组的对象能力与其他（应用级动作、approval.*、file.* 等）。
type appCaps struct {
	objects map[string][]CapabilityInfo
	misc    []CapabilityInfo
}

type capIndex struct {
	app  string
	byID map[string]CapabilityInfo
	own  *appCaps
	plat []CapabilityInfo
	ext  []CapabilityInfo
	apps map[string]*appCaps // 其他应用
}

// newCapIndex 按本应用、平台、外部工具、其他应用分组。caps 为当前用户有权调用的能力；sysFlow 为以 system 身份运行的
// 本应用流程可调用的能力（本应用能力与 platform.notification.send，第 11.4.2 节），其中的平台能力列入平台能力一节。
func newCapIndex(app string, caps, sysFlow []CapabilityInfo) *capIndex {
	x := &capIndex{app: app, byID: map[string]CapabilityInfo{}, own: &appCaps{objects: map[string][]CapabilityInfo{}},
		apps: map[string]*appCaps{}}
	sys := map[string]bool{}
	for _, c := range sysFlow {
		if strings.HasPrefix(c.ID, "platform.") {
			sys[c.ID] = true
			caps = append(caps, c)
		}
	}
	for _, c := range caps {
		if _, dup := x.byID[c.ID]; dup {
			continue
		}
		x.byID[c.ID] = c
		head, rest, _ := strings.Cut(c.ID, ".")
		dom, _, _ := strings.Cut(rest, ".")
		switch {
		case c.Source == contract.SourceFederated:
			x.ext = append(x.ext, c)
		case head == "platform":
			// 平台能力只列查询类与 system 流程可调用的（platform.notification.send）
			if workflowCallable(c) && (c.Kind == contract.KindQuery || sys[c.ID]) {
				x.plat = append(x.plat, c)
			}
		case builderDomains[dom]:
		default:
			ac := x.own
			if head != app {
				if x.apps[head] == nil {
					x.apps[head] = &appCaps{objects: map[string][]CapabilityInfo{}}
				}
				ac = x.apps[head]
			}
			switch obj, _ := objectVerb(rest); {
			case obj != "":
				ac.objects[obj] = append(ac.objects[obj], c)
			case head == app || (!strings.Contains(rest, ".") && !reservedDomains[rest]): // 其他应用只列对象能力与应用级动作
				ac.misc = append(ac.misc, c)
			}
		}
	}
	sortCaps(x.plat)
	sortCaps(x.ext)
	return x
}

func sortCaps(l []CapabilityInfo) { sort.Slice(l, func(i, j int) bool { return l[i].ID < l[j].ID }) }

// lines 生成一个应用的索引行：每个对象一行（紧凑），其他能力每个一行。
func (a *appCaps) lines(app string) []string {
	var objs []string
	for o := range a.objects {
		objs = append(objs, o)
	}
	sort.Strings(objs)
	var out []string
	for _, o := range objs {
		out = append(out, objectLine(app, o, a.objects[o]))
	}
	sortCaps(a.misc)
	for _, c := range a.misc {
		out = append(out, line(c))
	}
	return out
}

// objectLine 紧凑列出一个对象的能力：可在流程中调用的生成动词（create 附必填参数）、流转与对象级动作（附 id、row_version 之外的必填参数）、
// 流程中不可用的（需确认或非幂等）。
func objectLine(app, obj string, caps []CapabilityInfo) string {
	by := map[string]CapabilityInfo{}
	title := obj
	for _, c := range caps {
		verb := c.ID[len(app)+len(obj)+2:]
		by[verb] = c
		if verb == "query" && c.Title != "" && c.Title != c.ID {
			title = strings.TrimPrefix(c.Title, "查询")
		}
	}
	std := map[string]bool{}
	var gen, other, blocked []string
	param := func(c CapabilityInfo) string {
		var req []string
		for _, r := range requiredParams(c.Input) {
			if r != "id" && r != "row_version" {
				req = append(req, r)
			}
		}
		if len(req) == 0 {
			return ""
		}
		return "(" + strings.Join(req, ", ") + ")"
	}
	for _, v := range ObjectVerbs {
		std[v] = true
		c, ok := by[v]
		switch {
		case !ok:
		case !workflowCallable(c):
			blocked = append(blocked, v)
		case v == "create":
			gen = append(gen, v+param(c))
		default:
			gen = append(gen, v)
		}
	}
	var rest []string
	for v := range by {
		if !std[v] {
			rest = append(rest, v)
		}
	}
	sort.Strings(rest)
	for _, v := range rest {
		c := by[v]
		if !workflowCallable(c) {
			blocked = append(blocked, v)
			continue
		}
		other = append(other, v+param(c))
	}
	s := fmt.Sprintf("- %s.%s（%s）：%s", app, obj, title, strings.Join(gen, " "))
	if len(other) > 0 {
		s += "｜流转 / 动作：" + strings.Join(other, " ")
	}
	if len(blocked) > 0 {
		s += "｜流程中不可用（需确认或非幂等）：" + strings.Join(blocked, " ")
	}
	return s + "\n"
}

// workflowCallable：流程的 call: zeokeel 只能调用 query 或幂等的能力，且需要人工确认的能力返回 confirmation_unavailable（第 5.7 节）。
func workflowCallable(c CapabilityInfo) bool {
	if c.Confirm == contract.ConfirmHuman {
		return false
	}
	return c.Kind == contract.KindQuery || c.Idempotent
}

// requiredParams 返回 inputSchema 顶层的必填参数（不含 idempotency_key）。
func requiredParams(input json.RawMessage) []string {
	var s struct {
		Required []string `json:"required"`
	}
	_ = json.Unmarshal(input, &s)
	out := s.Required[:0:0]
	for _, r := range s.Required {
		if r != "idempotency_key" {
			out = append(out, r)
		}
	}
	return out
}

func riskName(r contract.Risk) string {
	if r == 0 {
		return contract.RiskLow.String()
	}
	return r.String()
}

func kindName(k contract.Kind) string {
	switch k {
	case contract.KindQuery:
		return "query"
	case contract.KindJob:
		return "job"
	}
	return "mutation"
}

// line 生成一行索引：ID｜标题｜类别·风险·标记｜必填参数。
func line(c CapabilityInfo) string {
	mark := "流程可用"
	switch {
	case c.Confirm == contract.ConfirmHuman:
		mark = "需确认（流程中不可用）"
	case c.Kind != contract.KindQuery && !c.Idempotent:
		mark = "非幂等（流程中不可用）"
	case c.Confirm == contract.ConfirmApproval:
		mark = "需审批（流程中返回 pending_approval）"
	}
	title := c.Title
	if title == "" || title == c.ID {
		title = "-"
	}
	s := fmt.Sprintf("- %s｜%s｜%s·%s·%s", c.ID, title, kindName(c.Kind), riskName(c.Risk), mark)
	if req := requiredParams(c.Input); len(req) > 0 {
		s += "｜必填 " + strings.Join(req, ", ")
	}
	return s + "\n"
}

// capSection 是索引的一节：标题与各行；超出预算时整节折叠为一行摘要。
type capSection struct {
	head   string
	prefix string
	lines  []string
}

func (s capSection) full() string { return s.head + strings.Join(s.lines, "") }
func (s capSection) folded() string {
	return fmt.Sprintf("%s- （共 %d 个，已省略：用 capability_describe {\"prefix\":%q} 列出）\n", s.head, len(s.lines), s.prefix)
}

// text 生成系统提示词中的索引，总长不超过 budget：按 本应用 → 平台 → 外部工具 → 其他应用 的优先级保留，
// 放不下的节从低优先级起折叠为一行摘要。
func (x *capIndex) text(budget int) string {
	mk := func(head, prefix string, l []CapabilityInfo) capSection {
		s := capSection{head: head, prefix: prefix}
		for _, c := range l {
			s.lines = append(s.lines, line(c))
		}
		return s
	}
	secs := []capSection{{head: "### 本应用 " + x.app + "（已发布的能力）\n", prefix: x.app + ".", lines: x.own.lines(x.app)},
		mk("### 平台能力（查询类与 system 流程可调用的）\n", "platform.", x.plat),
		mk("### 外部工具（联邦 MCP / OpenAPI，run-as: system 的流程不能调用）\n", "platform.ext.", x.ext)}
	var keys []string
	for k, a := range x.apps {
		if len(a.objects)+len(a.misc) > 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		secs = append(secs, capSection{head: "### 其他应用（跨应用调用：run-as: initiator 的流程按触发者权限调用）\n"})
		for _, k := range keys {
			secs = append(secs, capSection{head: "#### " + k + "\n", prefix: k + ".", lines: x.apps[k].lines(k)})
		}
	}
	header := "格式：对象行 `- <app>.<对象>（名称）：<可在流程中调用的动词>｜流转 / 动作｜流程中不可用的动词`，括号内为 id、row_version 之外的必填参数；" +
		"其他行 `- <能力 ID>｜标题｜类别·风险·标记｜必填参数`，标记 \"流程可用\" 表示可在 Workflow call: zeokeel / Script ctx.call 中调用。" +
		"用 capability_describe 查看完整参数与输出。\n"
	kept := secs[:0]
	for i, sec := range secs {
		// 空节不输出（"其他应用" 的总标题后面紧跟各应用小节，保留）
		if len(sec.lines) > 0 || (sec.prefix == "" && i+1 < len(secs)) {
			kept = append(kept, sec)
		}
	}
	secs = kept
	parts := make([]string, len(secs))
	total := len(header)
	for i, s := range secs {
		parts[i] = s.full()
		total += len(parts[i])
	}
	for i := len(secs) - 1; i >= 1 && total > budget; i-- {
		if len(secs[i].lines) == 0 {
			continue
		}
		f := secs[i].folded()
		total += len(f) - len(parts[i])
		parts[i] = f
	}
	out := header + strings.Join(parts, "")
	if len(out) > budget { // 本应用能力本身就超出预算：截断本节
		own, rest := secs[0], strings.Join(parts[1:], "")
		room := budget - len(header) - len(own.head) - len(rest) - 160
		var kept strings.Builder
		n := 0
		for _, l := range own.lines {
			if kept.Len()+len(l) > room {
				break
			}
			kept.WriteString(l)
			n++
		}
		out = header + own.head + kept.String() +
			fmt.Sprintf("- （另有 %d 个，用 capability_describe {\"prefix\":%q} 列出）\n", len(own.lines)-n, own.prefix) + rest
	}
	return out
}

// describe 执行 capability_describe。
func (x *capIndex) describe(args json.RawMessage) (any, *contract.Error) {
	var in struct {
		IDs    []string `json:"ids"`
		Prefix string   `json:"prefix"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "capability_describe 参数无效：%v", err)
	}
	switch {
	case len(in.IDs) > MaxDescribeIDs:
		return nil, contract.Errorf(contract.CodeInvalidInput, "ids 至多 %d 个", MaxDescribeIDs)
	case len(in.IDs) > 0:
		tools := []map[string]any{}
		var notFound []string
		for _, id := range in.IDs {
			c, ok := x.byID[id]
			if !ok {
				notFound = append(notFound, id)
				continue
			}
			t := map[string]any{"id": c.ID, "title": c.Title, "description": c.Description, "kind": kindName(c.Kind),
				"risk": riskName(c.Risk), "confirm": confirmName(c.Confirm), "idempotent": c.Idempotent,
				"workflowCallable": workflowCallable(c), "inputSchema": rawOrNull(c.Input), "outputSchema": rawOrNull(c.Output)}
			if len(c.Examples) > 0 {
				var ex []map[string]any
				for _, e := range c.Examples {
					m := map[string]any{"title": e.Title, "input": rawOrNull(e.Input)}
					if len(e.Output) > 0 {
						m["output"] = e.Output
					}
					ex = append(ex, m)
				}
				t["examples"] = ex
			}
			tools = append(tools, t)
		}
		out := map[string]any{"tools": tools}
		if len(notFound) > 0 {
			out["notFound"] = notFound
		}
		return out, nil
	case in.Prefix != "":
		ids := make([]string, 0)
		for id := range x.byID {
			if strings.HasPrefix(id, in.Prefix) {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		truncated := len(ids) > MaxDescribePrefix
		if truncated {
			ids = ids[:MaxDescribePrefix]
		}
		var b strings.Builder
		for _, id := range ids {
			b.WriteString(line(x.byID[id]))
		}
		return map[string]any{"index": b.String(), "count": len(ids), "truncated": truncated}, nil
	}
	return nil, contract.Errorf(contract.CodeInvalidInput, "需要 ids 或 prefix")
}

func confirmName(c contract.ConfirmPolicy) string {
	if c == "" {
		return string(contract.ConfirmNone)
	}
	return string(c)
}

func rawOrNull(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("null")
	}
	return r
}

// prompt 返回系统提示词中的索引；x 为 nil 时为空。
func (x *capIndex) prompt() string {
	if x == nil {
		return ""
	}
	return x.text(DefaultCapIndexBudget)
}

// channels 读取通知渠道（只取名称、类型与类别）；未注入或出错时不提供。
func (s *Service) channels(ctx context.Context) []ChannelInfo {
	if s.opts.Channels == nil {
		return nil
	}
	chs, err := s.opts.Channels.NotifyChannels(ctx)
	if err != nil {
		return nil
	}
	out := make([]ChannelInfo, 0, len(chs))
	for _, c := range chs {
		out = append(out, ChannelInfo{Name: c.Name, Type: c.Type, Kinds: c.Kinds})
	}
	return out
}

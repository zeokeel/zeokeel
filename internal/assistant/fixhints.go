package assistant

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/goccy/go-yaml"
)

// 校验错误的修正指引（第 14.3.2 节）：propose_changes 把校验错误交回模型时，按错误码注册表（FixHints）附上
// 修正说明、正例与反例、相关上下文（例如对象实际存在的字段）与出错位置的当前片段；同一错误在连续两次校验中原样重复时
// 升级说明并给出具体替换建议。注册表的每一项与校验器的错误码和消息对应（cmd/zeokeel 的测试逐项核对）。

// diagnostic 是 dsl.draft.validate 返回的一条诊断（第 5.16 节）。
type diagnostic struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Message  string `json:"message"`
	// 结构化字段（ADR-510），平台较旧时为空。
	ResourceLine int             `json:"resourceLine"`
	Allowed      []string        `json:"allowed"`
	Suggestion   string          `json:"suggestion"`
	Fix          json.RawMessage `json:"fix"`
}

func (d diagnostic) resource() string {
	if d.Kind == "" || d.Name == "" {
		return ""
	}
	return d.Kind + "/" + d.Name
}

// fullDiagnostics 取出 dsl.draft.validate 输出中的全部诊断。
func fullDiagnostics(content []byte) []diagnostic {
	var v struct {
		Diagnostics []diagnostic `json:"diagnostics"`
	}
	_ = json.Unmarshal(content, &v)
	return v.Diagnostics
}

// fixError 是交给模型的一条校验错误（带修正指引）。
type fixError struct {
	Resource   string `json:"resource,omitempty"`
	Line       int    `json:"line,omitempty"`
	Column     int    `json:"column,omitempty"`
	Path       string `json:"path,omitempty"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message"`
	Hint       string `json:"hint,omitempty"`       // 修正说明
	Bad        string `json:"wrong,omitempty"`      // 反例
	Good       string `json:"right,omitempty"`      // 正例
	Context    string `json:"context,omitempty"`    // 相关上下文（例如对象实际存在的字段）
	Current    string `json:"current,omitempty"`    // 出错位置的当前片段（YAML）
	Suggestion string `json:"suggestion,omitempty"` // 按当前值给出的具体替换建议
	Repeated   bool   `json:"repeated,omitempty"`   // 与上一次校验中的错误原样相同
	Escalation string `json:"escalation,omitempty"` // 重复时的升级说明
	// 检查器给出的结构化信息（ADR-510）：资源内行号、可选值、可直接套用的修复操作（JSON Patch，路径相对资源）。
	ResourceLine int             `json:"resourceLine,omitempty"`
	Allowed      []string        `json:"allowed,omitempty"`
	Fix          json.RawMessage `json:"fix,omitempty"`
}

// signature 标识 "同一个错误"：资源、错误码、路径与消息相同（行号随批次变化，不计入）。
func (e fixError) signature() string {
	return e.Resource + "\x00" + e.Code + "\x00" + e.Path + "\x00" + e.Message
}

func signatures(es []fixError) map[string]bool {
	out := map[string]bool{}
	for _, e := range es {
		out[e.signature()] = true
	}
	return out
}

// FixHint 是一类校验错误的修正指引。Code 为校验器的错误码（第 5.16 节），Pattern 匹配诊断消息（捕获组交给上下文函数）。
type FixHint struct {
	Key     string
	Code    string
	Pattern string
	// Pending 表示 "引用了尚未提交的资源"：分批提交的中间批次中视为待定，不计为错误（第 14.3.2 节）。
	Pending bool
	// Guide 是该易错点在 assistant_guide.md "常见错误" 中的关键短语（该行同时注明 "错误码 `<Code>`"，cmd/zeokeel 的测试核对）。
	Guide string
	Hint  string
	Bad   string
	Good  string

	context func(hc hintContext, m []string) string
	suggest func(hc hintContext, m []string) string

	once sync.Once
	rx   *regexp.Regexp
}

func (h *FixHint) re() *regexp.Regexp {
	h.once.Do(func() { h.rx = regexp.MustCompile(h.Pattern) })
	return h.rx
}

// Matches 报告诊断（错误码与消息）是否属于本项；返回消息的捕获组。
func (h *FixHint) Matches(code, message string) ([]string, bool) {
	if code != h.Code {
		return nil, false
	}
	m := h.re().FindStringSubmatch(message)
	return m, m != nil
}

// hintContext 是生成上下文与建议时可用的信息：候选中的资源（基线 + 本轮变更）、诊断与出错位置的值。
type hintContext struct {
	res  Resources
	d    diagnostic
	node any // 出错位置的值（路径无法解析时为 nil）
}

// FixHints 返回修正指引注册表（按匹配顺序）。
func FixHints() []*FixHint { return fixHints }

var fixHints = []*FixHint{
	{
		Key: "workflow_runtime_expr", Code: "embedded_schema", Pattern: `运行时表达式必须写成`, Guide: "Workflow 运行时表达式",
		Hint: "Workflow 中 if、switch 的 when、for.in、catch.when / exceptWhen 以及字符串形式的 input.from、output.as、export.as " +
			"只能是运行时表达式，必须整体写成 '${ … }'（CEL）。export.as 的结果是写入 context 的对象（替换整个 context），不是变量名。",
		Bad:     "export: {as: valid}\nif: input.amount > 100",
		Good:    "export: {as: '${ {\"valid\": output} }'}   # 之后用 context.valid 读取\nif: '${ input.amount > 100.0 }'",
		suggest: suggestRuntimeExpr,
	},
	{
		Key: "cel_undefined_field", Code: "expr", Pattern: `未定义的字段 '([^']+)'`, Guide: "表达式引用不存在的字段",
		Hint: "表达式只能引用对象中已声明的字段与系统列。Role 的 rows.filter 对该权限项 objects 中的每个对象都要成立：" +
			"各对象字段不同时，把权限项拆成每个对象一项、各自写 filter；需要的字段不存在时先在 Object 中增加该字段（同一批提交），或改用已有字段。",
		Bad:     "- objects: [complaint, complaint_followup]\n  rows: [{filter: 'self.assignee_dept in user.departments'}]",
		Good:    "- objects: [complaint]\n  rows: [{filter: 'self.assignee_dept in user.departments'}]\n- objects: [complaint_followup]\n  rows: [{scope: own}]",
		context: fieldsContext,
		suggest: func(hc hintContext, m []string) string {
			return fmt.Sprintf("删除对字段 %s 的引用，或改用上面列出的字段；权限项含多个对象时按对象拆分", m[1])
		},
	},
	fieldAccessHint,
	{
		Key: "workflow_then_target", Code: "embedded_schema", Pattern: `^then: "([^"]*)" 不是同一任务列表中的任务名`,
		Hint: "then 只能跳到同一层任务列表中的任务（或 continue / exit / end）：for / try 内部的任务不能跳到外层任务，" +
			"外层也不能跳进内部。需要从循环里提前结束时用 exit，需要重复外层步骤时把 then 写在外层任务上（ADR-508）。",
		Bad:  "- loop:\n    for: {each: c, in: '${ context.items }'}\n    do:\n      - next: {set: {x: 1}, then: fetch}   # fetch 在外层",
		Good: "- loop:\n    for: {each: c, in: '${ context.items }'}\n    do:\n      - next: {set: {x: 1}}\n- more:\n    switch:\n      - again: {when: '${ context.hasMore }', then: fetch}",
	},
	{
		Key: "form_scope_field", Code: "reference", Pattern: `^scope "([^"]*)" 应为 "#/properties/<字段名>" 且字段 "([^"]*)" 存在`,
		Guide: "Form 的 scope",
		Hint: "Form 的 Control.scope 必须是 '#/properties/<字段名>'，且字段在该对象的 spec.schema.properties 中声明；" +
			"系统列（owner_id、created_at、created_by 等）不能作为表单控件，在视图中展示即可。",
		Bad:     "- {type: Control, scope: '#/properties/owner_id'}",
		Good:    "- {type: Control, scope: '#/properties/name'}",
		context: fieldsContext,
		suggest: func(hc hintContext, m []string) string {
			return fmt.Sprintf("删除 scope 为 %q 的控件，或改为上面列出的某个字段", m[1])
		},
	},
	{
		Key: "view_field", Code: "reference", Pattern: `^对象 (\S+) 没有字段 "([^"]+)"`,
		Hint:    "视图中的列、分组、日期等字段必须是该对象已声明的字段（部分位置允许系统列）。",
		context: fieldsContext,
	},
	{
		Key: "filter_field", Code: "reference", Pattern: `^过滤字段 "([^"]+)" 不存在`,
		Hint:    "过滤条件的 field 只能是本对象字段、系统列或 <ref 字段>.<目标字段>。",
		context: fieldsContext,
	},
	{
		Key: "duplicate_navigation", Code: "duplicate", Pattern: `^每个应用只能有一个 Navigation 资源`, Guide: "新建应用不完整",
		Hint: "Navigation 每个应用只有一个：不要为补充入口新建第二个 Navigation，把新增入口合并到已有的 Navigation 中，" +
			"重新提交包含全部菜单项的完整 YAML，多余的 Navigation 用 op: delete 删除。",
		Bad:  "另提交 Navigation/more，items: [{object: visit}]",
		Good: "重新提交 Navigation/main，items: [{object: customer}, {object: visit}]，并 {op: delete, kind: Navigation, name: more}",
	},
	{
		Key: "missing_calendar", Code: "reference", Pattern: `^工作日历 "([^"]+)" 不存在`,
		Hint: "工作日历由平台管理员在 平台管理 → 工作日历 中维护，DSL 中不能创建：改用已有的日历名，" +
			"或删除 calendar（服务时限的 calendar 与 Application.spec.calendar 都省略时使用 default）。",
		Bad:  "sla:\n  - {name: resolve, calendar: cn_support, stop: \"self.status == 'closed'\", target: \"duration('8h')\"}",
		Good: "sla:\n  - {name: resolve, stop: \"self.status == 'closed'\", target: \"duration('8h')\"}   # 使用 default 日历",
		suggest: func(hc hintContext, m []string) string {
			return fmt.Sprintf("删除 calendar: %s（使用 default），或请平台管理员先创建日历 %s", m[1], m[1])
		},
	},
	{
		Key: "sla_field_writable", Code: "semantic", Pattern: `^写回字段 (\S+) 必须只读`,
		Hint: "服务时限写回的截止时间与状态字段由平台计算，任何角色都不能修改：在字段上设置 readOnly: true（推荐），" +
			"或在每个能新建、修改该对象的角色的 fields.readOnly 中列出该字段。",
		Bad:  "due_at: {type: string, format: date-time, x-zeokeel-type: datetime, title: 截止时间}",
		Good: "due_at: {type: string, format: date-time, x-zeokeel-type: datetime, title: 截止时间, readOnly: true}",
		suggest: func(hc hintContext, m []string) string {
			return fmt.Sprintf("在字段 %s 的定义中加上 readOnly: true", m[1])
		},
	},
	{
		Key: "application_branding_under_spec", Code: "structure", Pattern: `不允许的键 "branding"`,
		Hint: "Application 的站点外观 branding（标题、主题色、图标等）必须写在 spec.branding 下，不能放在顶层；Application 顶层只允许 apiVersion、kind、metadata、spec。" +
			"把 branding 移到 spec 下后重新提交完整的 Application（同时保留原有 spec 字段）。",
		Bad:  "kind: Application\nmetadata: {...}\nspec: {timezone: Asia/Shanghai}\nbranding: {title: 客户}",
		Good: "kind: Application\nmetadata: {...}\nspec:\n  timezone: Asia/Shanghai\n  branding: {title: 客户}",
	},
	{
		Key: "call_args_missing_row_version", Code: "call_args", Pattern: `缺少必需的键 "row_version"`,
		Hint: "流程/自动化调用本应用对象的 update、transition（如 close、reopen、finish）等能力时，args 必须带齐该能力的必填参数；" +
			"row_version 是乐观锁版本号，不能省略：先 query 得到记录（含 row_version），在 args 里引用它，或使用上一步返回的 row_version；" +
			"参数名以 capability_describe 返回的 inputSchema 为准。",
		Bad:  "args: {id: '${ input.id }'}",
		Good: "args: {id: '${ input.id }', row_version: '${ context.record.row_version }'}   # 先用 query 能力取记录",
	},
	{
		Key: "form_condition_scope_schema", Code: "embedded_schema", Pattern: `Schema 条件必须给出 scope 与 schema`,
		Hint: "Form 元素的显示/隐藏规则条件必须同时给出 scope 与 schema（或用 type: x-zeokeel-cel 写 expression、type: AND/OR 写 conditions）；" +
			"不需要的条件直接删除整段，不要只写 scope。",
		Bad:  "condition: {scope: '#/properties/name'}",
		Good: "condition: {scope: '#/properties/name', schema: {const: 'vip'}}",
	},
	{
		Key: "cel_type_mismatch", Code: "expr", Pattern: `不接受参数类型`,
		Hint: "表达式两边的类型必须一致：例如 CEL 不会把整数常量自动转成 double（常见于小数/金额计算与比较），数字与字符串也不能直接比较。" +
			"把整数常量写成小数（如 100.0、0.0），或先把两边转成同一类型再比较/运算；金额字段请按平台的金额函数处理。",
		Bad:  "context.total > 100",
		Good: "context.total > 100.0",
	},
	missingHint("missing_object", `^(?:引用的|反向关系引用的)?对象 "([^"]+)" 不存在`, "对象"),
	missingHint("missing_role", `^角色 "([^"]+)" 不存在`, "角色（Role）"),
	missingHint("missing_view", `^(?:branding\.home 引用的)?视图 "([^"]+)" 不存在`, "视图（View）"),
	missingHint("missing_approval", `^Approval "([^"]+)" 不存在`, "审批（Approval）"),
	missingHint("missing_script", `^Script "([^"]+)" 不存在`, "脚本（Script）"),
	missingHint("missing_workflow", `^Workflow "([^"]+)" 不存在`, "流程（Workflow）"),
	missingHint("missing_action", `^应用级 Action "([^"]+)" 不存在`, "应用级动作（Action）"),
	missingHint("missing_object_action", `^"([^"]+)" 不是对象 (\S+) 的流转或动作`, "对象级动作（Action，spec.object 为该对象）"),
	missingHint("missing_form", `^表单 "([^"]+)" 不存在`, "表单（Form）"),
	missingHint("missing_capability", `^(?:流程|入站接口)调用的能力 (\S+) 不存在`, "能力（对应的对象、流转或动作）"),
}

func missingHint(key, pattern, what string) *FixHint {
	return &FixHint{Key: key, Code: "reference", Pattern: pattern, Pending: true, Guide: "引用尚未提交的资源",
		Hint: "引用的" + what + "尚未提交或名字不对：在后续批次中提交它（中间批次中视为待定，不计为错误），或改为已存在的名字；" +
			"全部提交后仍不存在时为错误。"}
}

func lookupHint(d diagnostic) (*FixHint, []string) {
	for _, h := range fixHints {
		if m, ok := h.Matches(d.Code, d.Message); ok {
			return h, m
		}
	}
	return nil, nil
}

// annotate 把诊断中的错误转换为带修正指引的错误；final 为 false（分批提交的中间批次）时，"引用了尚未提交的资源"
// 归入 pending。prev 为上一次校验的错误签名，用于标出原样重复的错误。警告不在结果中。
func annotate(ds []diagnostic, res Resources, prev map[string]bool, final bool) (errs, pending []fixError) {
	errs, pending = []fixError{}, []fixError{}
	for _, d := range ds {
		if d.Severity != "" && d.Severity != "error" {
			continue
		}
		e := fixError{Resource: d.resource(), Line: d.Line, Column: d.Column, Path: d.Path, Code: d.Code, Message: d.Message,
			ResourceLine: d.ResourceLine, Allowed: d.Allowed, Fix: d.Fix}
		hc := hintContext{res: res, d: d}
		if r := res[e.Resource]; r != nil && d.Path != "" {
			if node, parent, ok := pointer(r, d.Path); ok {
				hc.node = node
				show := node
				if !isContainer(node) && parent != nil {
					show = parent
				}
				e.Current = snippet(show)
			}
		}
		h, m := lookupHint(d)
		if h != nil {
			e.Hint, e.Bad, e.Good = h.Hint, h.Bad, h.Good
			if h.context != nil {
				e.Context = h.context(hc, m)
			}
			if h.suggest != nil {
				e.Suggestion = h.suggest(hc, m)
			}
		}
		if e.Suggestion == "" {
			e.Suggestion = d.Suggestion
		}
		if prev[e.signature()] {
			e.Repeated = true
			e.Escalation = escalation(e)
		}
		if h != nil && h.Pending && !final {
			pending = append(pending, e)
			continue
		}
		errs = append(errs, e)
	}
	return errs, pending
}

// escalation 是同一错误原样重复时的升级说明（第 14.3.2 节）。
func escalation(e fixError) string {
	var b strings.Builder
	where := e.Path
	if where == "" {
		where = e.Resource
	}
	fmt.Fprintf(&b, "上一轮未修改此处：%s 的 %s 与上一次校验报告的错误完全相同，说明上一轮的修改没有改到这个位置。", e.Resource, where)
	if e.Current != "" {
		fmt.Fprintf(&b, "当前内容为：\n%s\n", strings.TrimRight(e.Current, "\n"))
	}
	switch {
	case e.Suggestion != "":
		fmt.Fprintf(&b, "请把它替换为：%s。", e.Suggestion)
	case e.Good != "":
		fmt.Fprintf(&b, "请按正例改写：\n%s", e.Good)
	default:
		b.WriteString("请在提交的资源中直接改写这个位置，或删除这一项。")
	}
	b.WriteString("重新提交时给出该资源的完整 YAML，或用 op=patch 只改这一处。")
	return b.String()
}

// suggestRuntimeExpr 按出错位置的当前值给出 '${ … }' 写法。
func suggestRuntimeExpr(hc hintContext, _ []string) string {
	s, ok := hc.node.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return ""
	}
	s = strings.TrimSpace(s)
	p := hc.d.Path
	if (strings.HasSuffix(p, "/export/as") || strings.HasSuffix(p, "/output/as")) && identRx.MatchString(s) {
		if strings.HasSuffix(p, "/export/as") {
			return fmt.Sprintf(`'${ {"%s": output} }'（之后用 context.%s 读取）`, s, s)
		}
		return fmt.Sprintf(`'${ {"%s": output} }'`, s)
	}
	return fmt.Sprintf("'${ %s }'", s)
}

var identRx = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// fieldsContext 列出出错位置相关对象的字段：路径上最近的 object / objects，Object 资源本身，或消息中给出的对象。
func fieldsContext(hc hintContext, m []string) string {
	objs := relatedObjects(hc)
	if len(objs) == 0 {
		return ""
	}
	missing := ""
	if hc.d.Code == "expr" && len(m) > 1 {
		missing = m[1]
	}
	var parts []string
	for _, o := range objs {
		fs, ok := objectFields(hc.res, o)
		if !ok {
			parts = append(parts, fmt.Sprintf("对象 %s 不在当前候选中", o))
			continue
		}
		s := fmt.Sprintf("对象 %s 的字段：%s", o, strings.Join(fs, "、"))
		if len(fs) == 0 {
			s = fmt.Sprintf("对象 %s 没有声明字段", o)
		}
		if missing != "" && !contains(fs, missing) {
			s += "（没有 " + missing + "）"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "；") + "。系统列：id、owner_id、created_at、created_by、updated_at、updated_by（表单中不能使用）"
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func relatedObjects(hc hintContext) []string {
	d := hc.d
	if d.Kind == "Object" {
		return []string{d.Name}
	}
	if m := regexp.MustCompile(`^对象 (\S+) 没有字段`).FindStringSubmatch(d.Message); m != nil {
		return []string{m[1]}
	}
	r := hc.res[d.resource()]
	if r == nil {
		return nil
	}
	// 从出错位置向上找最近的 object / objects
	segs := splitPointer(d.Path)
	for n := len(segs); n >= 0; n-- {
		node, _, ok := walk(r, segs[:n])
		if !ok {
			continue
		}
		mm, isMap := node.(map[string]any)
		if !isMap {
			continue
		}
		if o, ok := mm["object"].(string); ok && o != "" {
			return []string{o}
		}
		if os, ok := mm["objects"].([]any); ok && len(os) > 0 {
			var out []string
			for _, x := range os {
				if s, ok := x.(string); ok {
					out = append(out, s)
				}
			}
			return out
		}
	}
	return nil
}

// objectFields 返回对象在候选中声明的字段名（排序）。
func objectFields(res Resources, name string) ([]string, bool) {
	o := res.Get("Object", name)
	if o == nil {
		return nil, false
	}
	props, _ := dig(o, "spec", "schema", "properties").(map[string]any)
	out := make([]string, 0, len(props))
	for k := range props {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, true
}

func splitPointer(p string) []string {
	if p == "" || p == "/" {
		return nil
	}
	segs := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, s := range segs {
		segs[i] = strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
	}
	return segs
}

// walk 按路径段取值；返回值、父节点与是否找到。
func walk(v any, segs []string) (node, parent any, ok bool) {
	node = v
	for _, s := range segs {
		parent = node
		switch c := node.(type) {
		case map[string]any:
			x, has := c[s]
			if !has {
				return nil, nil, false
			}
			node = x
		case []any:
			i, err := strconv.Atoi(s)
			if err != nil || i < 0 || i >= len(c) {
				return nil, nil, false
			}
			node = c[i]
		default:
			return nil, nil, false
		}
	}
	return node, parent, true
}

// pointer 按 JSON Pointer（RFC 6901，相对资源根）取值。
func pointer(r map[string]any, p string) (node, parent any, ok bool) {
	return walk(r, splitPointer(p))
}

func isContainer(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

// 片段的上限：至多 snippetMaxLines 行、snippetMaxBytes 字节。
const (
	snippetMaxLines = 20
	snippetMaxBytes = 1500
)

func snippet(v any) string {
	b, err := yaml.Marshal(v)
	if err != nil {
		return ""
	}
	s := strings.TrimRight(string(b), "\n")
	lines := strings.Split(s, "\n")
	cut := false
	if len(lines) > snippetMaxLines {
		lines, cut = lines[:snippetMaxLines], true
	}
	s = strings.Join(lines, "\n")
	if len(s) > snippetMaxBytes {
		s, cut = truncateUTF8(s, snippetMaxBytes), true
	}
	if cut {
		s += "\n…（片段已截断）"
	}
	return s
}

package dsl

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// Options 是校验参数。
type Options struct {
	// APIGroup 是本部署的 API 组名；为空时接受任意合法组名（zeokeel dsl validate 离线校验），
	// 但同一份输入中的全部资源必须使用同一个组名。
	APIGroup string
	// AppKey 是应用 key；为空时取 Application.metadata.name。
	AppKey string
	// Features 是支持的功能集合；nil 时为 FeaturesM1。
	Features *Features
	// RequireIDs 为 true 时要求全部稳定 ID 已存在（保存草稿时平台先执行 AssignIDs，之后每个资源都必须有 id）。
	RequireIDs bool
	// PreviousIDs 是当前版本中各资源的稳定 ID，键为 "<kind>/<name>"；同一资源的 id 与之不一致时校验失败。
	PreviousIDs map[string]string
	// NameHolds 是仍被占用的物理名（回收站、别名保留期、同一次迁移中释放），用于第 6.5 节第 3 条。
	NameHolds []naming.NameHold
	// Now 是判断占用是否过期的当前时间；零值时取 time.Now()。
	Now time.Time
	// Expr 检查 CEL 表达式（第 6 步）；nil 时只做本地检查并给出一条警告。
	Expr ExprChecker
	// Apps 检查跨应用引用的目标应用与对象是否存在（P1）；nil 时跳过该检查。
	Apps AppLookup
	// Capabilities 查询本应用以外的能力（流程 call: zeokeel 的检查，第 5.16 节第 5 步）；nil 时跳过对其他能力的
	// 存在性、暴露与幂等检查（本应用的能力由 DSL 自身推出，run-as: system 的应用边界始终检查）。
	Capabilities CapabilityCatalog
	// OwnCapabilities 按草稿给出本应用能力的 inputSchema（能力 ID → JSON Schema），用于检查流程调用本应用能力的参数
	// （ADR-505）；与运行时注册的定义同源。nil 时不检查本应用能力的参数。
	OwnCapabilities func(app *App) map[string]json.RawMessage
	// OwnObjectCapabilities 只为对象 objects 生成本应用数据能力的 inputSchema（objects 为 nil 时生成应用级能力，如评论）；
	// 设置时代替 OwnCapabilities，大应用增量检查只为受影响的对象重新生成（ADR-512）。结果必须与 OwnCapabilities 中
	// 这些对象的部分相同，且只取决于这些对象、它们的组成明细（向下）、主对象（向上）、转换目标与它们提到的资源。
	OwnObjectCapabilities func(app *App, objects []string) map[string]json.RawMessage
	// NoIncremental 为 true 时不使用增量检查的缓存，每项检查都对整个应用重新执行（发布时，ADR-512）。
	NoIncremental bool
	// Calendars 查询平台工作日历是否存在（Application.spec.calendar 与对象 sla 的 calendar，ADR-090）；nil 时跳过。
	Calendars CalendarLookup
	// Runtime 在前 7 步全部通过后，用服务端运行时的编译器编译草稿（第 8 步，ADR-508）：物理模型、迁移计划、
	// 数据模型与生成能力、能力注册、流程与审批定义。保证 "过了检查就能发布、能加载"：前 7 步漏掉的问题在保存时
	// 报告，而不是发布或加载快照时才失败。nil 时跳过（单元测试、只做语法检查的场合）。
	Runtime func(app *App) []RuntimeIssue
}

// RuntimeIssue 是第 8 步运行时编译器报告的一个问题；Kind、Name 为空时定位到 Application。
type RuntimeIssue struct {
	Kind    Kind
	Name    string
	Message string
}

// CapabilityInfo 是流程调用检查所需的能力属性（第 10.1.1 节）。
type CapabilityInfo struct {
	Kind       string // query | mutation | job
	Idempotent bool
	MCP        bool // Expose.MCP（Tier = hidden 的能力为 false）
	// Input 是能力的 inputSchema（ADR-505）；为空时不检查流程调用的参数。
	Input json.RawMessage
}

// CapabilityCatalog 按当前注册表快照查询能力（由 registry 或 cmd/zeokeel 适配实现）。
type CapabilityCatalog interface {
	CapabilityInfo(id string) (CapabilityInfo, bool)
}

// AppLookup 查询其他应用（跨应用引用，第 5.5.3 节）。
type AppLookup interface {
	ObjectExists(app, object string) bool
}

// App 是一份完整的应用 DSL（第 2 步之后的类型化结果）。各列表按输入顺序排列。
type App struct {
	Key         string
	Application *Application
	Objects     []*Object
	Roles       []*Role
	Workflows   []*Workflow
	Approvals   []*Approval
	Actions     []*Action
	Scripts     []*Script
	Forms       []*Form
	Views       []*View
	Navigation  *Navigation
	Prompts     []*Prompt
	Connectors  []*Connector
	Postings    []*Posting
	Conversions []*Conversion
	// 集成与输出（ADR-081、086、087）。
	Inbounds       []*Inbound
	PublicForms    []*PublicForm
	PrintTemplates []*PrintTemplate

	docs  map[Resource]*Document
	group string
	ix    appIndexCache
	base  *App // Restrict 得到的视图：按名字查找在完整应用中进行
	fp    func(object string) ([sha256.Size]byte, bool)
}

// Object 返回名为 name 的对象；不存在时返回 nil。
func (a *App) Object(name string) *Object {
	return a.index().objects[name]
}

// Role 返回名为 name 的角色。
func (a *App) Role(name string) *Role {
	return a.index().roles[name]
}

// ObjectActions 返回对象 obj 的对象级 Action。
func (a *App) ObjectActions(obj string) []*Action {
	return append([]*Action(nil), a.index().actions[obj]...)
}

// AppActions 返回应用级 Action。
func (a *App) AppActions() []*Action { return a.ObjectActions("") }

// Doc 返回资源对应的文档。
func (a *App) Doc(r Resource) *Document { return a.docs[r] }

// Resources 返回全部资源（输入顺序）。
func (a *App) Resources() []Resource {
	var out []Resource
	add := func(r Resource) { out = append(out, r) }
	if a.Application != nil {
		add(a.Application)
	}
	for _, x := range a.Objects {
		add(x)
	}
	for _, x := range a.Roles {
		add(x)
	}
	for _, x := range a.Workflows {
		add(x)
	}
	for _, x := range a.Approvals {
		add(x)
	}
	for _, x := range a.Actions {
		add(x)
	}
	for _, x := range a.Scripts {
		add(x)
	}
	for _, x := range a.Forms {
		add(x)
	}
	for _, x := range a.Views {
		add(x)
	}
	if a.Navigation != nil {
		add(a.Navigation)
	}
	for _, x := range a.Prompts {
		add(x)
	}
	for _, x := range a.Connectors {
		add(x)
	}
	for _, x := range a.Postings {
		add(x)
	}
	for _, x := range a.Conversions {
		add(x)
	}
	for _, x := range a.Inbounds {
		add(x)
	}
	for _, x := range a.PublicForms {
		add(x)
	}
	for _, x := range a.PrintTemplates {
		add(x)
	}
	return out
}

// Result 是一次校验的结果。
type Result struct {
	Docs        []*Document
	App         *App // 第 2 步通过后才有
	Diagnostics Diagnostics
	LastStep    int // 执行到的最后一步
}

// OK 报告是否没有错误。
func (r *Result) OK() bool { return !r.Diagnostics.HasErrors() }

// ValidateSource 解析并校验整份 DSL（第 5.16 节第 1–6 步）。某一步出现错误时返回该步及之前的全部诊断，
// 不再执行后续步骤（后续步骤依赖前面的结构）。警告不阻止后续步骤。
// 第 7 步（依赖分析）与第 8 步（迁移计划）不在本函数中。
func ValidateSource(src []byte, opts Options) *Result {
	docs, ds := Parse(src)
	return ValidateDocuments(docs, ds, opts)
}

// ValidateDocuments 校验已解析的文档；parseDiags 为 Parse 返回的诊断。
func ValidateDocuments(docs []*Document, parseDiags Diagnostics, opts Options) *Result {
	if opts.Features == nil {
		opts.Features = FeaturesM1
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	v := &validator{opts: opts, feat: opts.Features, docs: docs, cache: !opts.NoIncremental && cacheable(docs)}
	v.ds = append(v.ds, parseDiags...)
	res := &Result{Docs: docs}
	steps := []func(){v.step1, v.step2, v.step3, v.step4, v.step5, v.step6, v.step7}
	// 一次报出全部错误（ADR-510）：第 1、2 步之后，结构有错的资源不再参与后面各步的诊断，其余资源继续检查到第 7 步。
	var bad map[int]bool
	for i, step := range steps {
		if i == 2 {
			if v.app == nil {
				break
			}
			bad = v.docsWithErrors()
		}
		if i < 2 || bad == nil {
			step()
		} else if !v.runGuarded(step, bad) {
			res.LastStep = i + 1
			break
		}
		res.LastStep = i + 1
	}
	if res.LastStep == 7 && !v.ds.HasErrors() && opts.Runtime != nil {
		v.step8()
		res.LastStep = 8
	}
	if res.LastStep >= 2 && v.app != nil {
		res.App = v.app
	}
	v.ds.Sort()
	res.Diagnostics = v.ds
	return res
}

// guardedPanics 统计 runGuarded 吞掉的崩溃次数（fuzz 测试要求始终为 0：吞掉只是兜底，不是正常路径）。
var guardedPanics atomic.Int64

// onGuardedPanic 是测试钩子：报告被吞掉的崩溃与堆栈。
var onGuardedPanic func(p any, stack []byte)

// mentionsAny 报告消息是否以完整标识符的形式提到 names 中的某个名字。
func mentionsAny(msg string, names []string) bool {
	for _, n := range names {
		for i := 0; ; {
			j := strings.Index(msg[i:], n)
			if j < 0 {
				break
			}
			j += i
			end := j + len(n)
			if (j == 0 || !isIdentRune(msg[j-1])) && (end == len(msg) || !isIdentRune(msg[end])) {
				return true
			}
			i = end
		}
	}
	return false
}

func isIdentRune(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// docsWithErrors 返回已有错误的文档序号。
func (v *validator) docsWithErrors() map[int]bool {
	out := map[int]bool{}
	for _, d := range v.ds {
		if d.Severity == SeverityError && d.Doc >= 0 {
			out[d.Doc] = true
		}
	}
	return out
}

// runGuarded 执行第 3 步起的一步：丢弃已出错资源上的新诊断；前面已有错误时，这一步因不满足的前提而崩溃
// 不再向外传播（已有错误会被报告，不影响结论），返回 false 停止后面的步骤。前面没有错误时照常传播。
func (v *validator) runGuarded(step func(), bad map[int]bool) (ok bool) {
	before := len(v.ds)
	defer func() {
		kept := v.ds[:before]
		for _, d := range v.ds[before:] {
			if (d.Doc < 0 || !bad[d.Doc]) && !mentionsAny(d.Message, v.excluded) {
				kept = append(kept, d)
			}
		}
		v.ds = kept
		if p := recover(); p != nil {
			if !v.ds.HasErrors() && len(bad) == 0 {
				panic(p)
			}
			guardedPanics.Add(1)
			if onGuardedPanic != nil {
				onGuardedPanic(p, debug.Stack())
			}
			ok = false
		}
	}()
	step()
	return true
}

type validator struct {
	opts  Options
	feat  *Features
	docs  []*Document
	app   *App
	ds    Diagnostics
	group string
	step  int
	tools map[string]Tier // 本应用能力 ID → 层级，首次用到时生成一次（大应用，ADR-504）
	// ownInputs 是本应用能力的 inputSchema，首次用到时由 Options.OwnCapabilities 生成一次（ADR-505）。
	ownInputs map[string]json.RawMessage
	// ownObj 是按对象生成的本应用能力 inputSchema（Options.OwnObjectCapabilities；"" 为应用级能力），本次校验内生成一次。
	ownObj map[string]map[string]json.RawMessage
	// excluded 是前两步出错、没有放进应用的资源名（ADR-510）。
	excluded []string
	// cache 为 true（大应用）时按资源原文缓存只取决于单个资源的检查（ADR-511）。
	cache bool
	// incs 是增量检查的索引，rec 是正在缓存的检查记下的外部查询（ADR-512）。
	incs *incState
	rec  *[]extRead
}

// ownTools 返回本应用的能力层级表；App.Tools 要遍历全部资源，不能按每个流程 / 入站接口重复生成。
func (v *validator) ownTools() map[string]Tier {
	if v.tools == nil {
		v.tools = map[string]Tier{}
		for _, t := range v.app.Tools() {
			if _, dup := v.tools[t.Capability]; !dup {
				v.tools[t.Capability] = t.Tier
			}
		}
	}
	return v.tools
}

// report 追加一条诊断。doc 可为 nil。
func (v *validator) report(sev Severity, code string, doc *Document, ptr string, format string, args ...any) {
	d := Diagnostic{Severity: sev, Step: v.step, Code: code, Doc: -1, Path: ptr, Message: fmt.Sprintf(format, args...)}
	if doc != nil {
		d.Doc, d.Kind, d.Name = doc.Index, doc.Kind(), doc.Name()
		p := doc.Pos(ptr)
		d.Line, d.Column = p.Line, p.Column
		d.ResourceID = doc.ID()
		if p.Line > 0 && doc.StartLine > 0 {
			d.ResourceLine = p.Line - doc.StartLine + 1
		}
		d.Actual = actualJSON(lookup(doc.Value, ptr))
	}
	v.ds = append(v.ds, d)
}

func (v *validator) errorf(code string, doc *Document, ptr string, format string, args ...any) {
	v.report(SeverityError, code, doc, ptr, format, args...)
}

func (v *validator) warnf(code string, doc *Document, ptr string, format string, args ...any) {
	v.report(SeverityWarning, code, doc, ptr, format, args...)
}

// res 返回资源 r 的文档。
func (v *validator) doc(r Resource) *Document { return v.app.docs[r] }

// unsupportedf 在功能 key 尚未支持时报错并返回 true。
func (v *validator) unsupported(key string, doc *Document, ptr string) bool {
	if m := v.feat.unsupported(key); m != "" {
		v.errorf(CodeUnsupported, doc, ptr, "%s 尚未支持（计划于 %s）", key, m)
		return true
	}
	return false
}

// step1：apiVersion 的组名与版本（语法错误已由 Parse 给出）。
func (v *validator) step1() {
	v.step = 1
	for _, d := range v.docs {
		av := d.APIVersion()
		g, ver, ok := ParseAPIVersion(av)
		if !ok || naming.CheckAPIGroup(g) != nil {
			v.errorf(CodeAPIVersion, d, "/apiVersion", "apiVersion %q 格式非法，应为 <api-group>/<版本>，例如 %s", av, APIVersion(ExampleAPIGroup, VersionV1))
			continue
		}
		switch {
		case v.opts.APIGroup != "" && g != v.opts.APIGroup:
			v.errorf(CodeAPIVersion, d, "/apiVersion", "apiVersion 的组名 %q 与本部署的组名 %q 不一致", g, v.opts.APIGroup)
		case v.opts.APIGroup == "" && v.group != "" && g != v.group:
			v.errorf(CodeAPIVersion, d, "/apiVersion", "同一份 DSL 中的组名不一致：%q 与 %q", g, v.group)
		}
		if v.group == "" {
			v.group = g
		}
		if !contains(SupportedVersions, ver) {
			v.errorf(CodeAPIVersion, d, "/apiVersion", "不支持的 DSL 版本 %q，支持：%s", ver, strings.Join(SupportedVersions, "、"))
		}
	}
	if v.opts.APIGroup != "" {
		v.group = v.opts.APIGroup
	}
}

// step2：按 kind 的 JSON Schema 校验结构，并组装 App。
func (v *validator) step2() {
	v.step = 2
	if v.group == "" {
		v.group = ExampleAPIGroup
	}
	vals, err := kindValidators(v.group)
	if err != nil {
		v.errorf(CodeStructure, nil, "", "内部错误：%v", err)
		return
	}
	earlier := v.docsWithErrors() // 第 1 步已报错（语法、apiVersion）的资源不再按结构重复报告
	for _, d := range v.docs {
		if earlier[d.Index] {
			continue
		}
		k := d.Kind()
		if _, ok := d.Value.(map[string]any); !ok {
			v.errorf(CodeStructure, d, "", "资源必须是映射（apiVersion、kind、metadata、spec）")
			continue
		}
		if !k.Known() {
			v.errorf(CodeStructure, d, "/kind", "未知的 kind %q", k)
			continue
		}
		if !v.feat.Kinds[k] {
			v.errorf(CodeUnsupported, d, "/kind", "kind %s 尚未支持", k)
			continue
		}
		v.checkDeprecated(d)
		if err := structMemo.get(v.cache, v.group+"\x00"+srcKey(d), func() error { return vals[k].Validate(d.Value) }); err != nil {
			for _, ve := range leafErrors(err) {
				ptr := pointerOf(ve.InstanceLocation)
				msg := translate(ve)
				if k, ok := ve.ErrorKind.(*kind.AdditionalProperties); ok {
					props := v.withoutDeprecated(d, ptr, k.Properties)
					if len(props) == 0 {
						continue
					}
					msg = "不允许的键 " + quoteList(props)
				}
				v.errorf(CodeStructure, d, ptr, "%s", msg)
			}
			continue
		}
		if d.Resource == nil {
			msg := "结构不符"
			if d.DecodeErr != nil {
				msg += "：" + d.DecodeErr.Error()
			}
			v.errorf(CodeStructure, d, "", "%s", msg)
		}
	}
	// 一次报出全部错误（ADR-510）：前两步出错的资源不放进应用，后面各步只检查结构完好的资源（与 "全部通过才继续"
	// 时的前提相同）；其他资源上提到这些资源名的后续诊断（多为连带的 "不存在"）由 ValidateDocuments 丢弃。
	bad := v.docsWithErrors()
	var usable []*Document
	for _, d := range v.docs {
		if d.Resource != nil && !bad[d.Index] {
			usable = append(usable, d)
		} else if n := d.Name(); n != "" {
			v.excluded = append(v.excluded, n)
		}
	}
	v.app = buildApp(usable, v.opts.AppKey)
	v.app.group = v.group
	hasAppDoc := false
	for _, d := range v.docs {
		if d.Kind() == KindApplication {
			hasAppDoc = true
			if v.app.Key == "" && d.Name() != "" {
				v.app.Key = d.Name() // Application 结构有错时仍以它的名字作为应用 key（ADR-510）
			}
		}
	}
	if !hasAppDoc {
		v.errorf(CodeStructure, nil, "", "缺少 Application 资源")
	}
	if v.app.Application != nil {
		v.checkBrandingStructure(v.app.Application)
	}
}

// deprecated 是已废弃的键：路径 → 提示（第 5.16 节第 2 步）。
// bounded: 只读常量表，初始化后不再写入。
var deprecated = map[Kind]map[string]string{
	KindApplication: {"/spec/mcp/enabled": "Application.spec.mcp.enabled 已废弃，请改用 mcp.stage（stage: off 即关闭应用的 MCP 端点）"},
	KindObject:      {"/spec/mcp/hidden": "Object.spec.mcp.hidden 已废弃：不生成能力请用 capabilities.disabled；只在界面可用请用 mcp.tier: hidden"},
}

func (v *validator) checkDeprecated(d *Document) {
	for ptr, msg := range deprecated[d.Kind()] {
		if lookup(d.Value, ptr) != nil {
			v.errorf(CodeDeprecated, d, ptr, "%s", msg)
		}
	}
}

// withoutDeprecated 从 "不允许的键" 中去掉已单独报错的废弃键。
func (v *validator) withoutDeprecated(d *Document, ptr string, props []string) []string {
	var out []string
	for _, p := range props {
		if _, ok := deprecated[d.Kind()][ptr+"/"+escapePtr(p)]; !ok {
			out = append(out, p)
		}
	}
	return out
}

// lookup 按 JSON Pointer 取通用值中的节点；不存在时返回 nil。
func lookup(v any, ptr string) any {
	if ptr == "" {
		return v
	}
	for _, seg := range strings.Split(ptr[1:], "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		switch x := v.(type) {
		case map[string]any:
			var ok bool
			if v, ok = x[seg]; !ok {
				return nil
			}
		case []any:
			var i int
			if _, err := fmt.Sscanf(seg, "%d", &i); err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

func buildApp(docs []*Document, key string) *App {
	a := &App{Key: key, docs: map[Resource]*Document{}}
	for _, d := range docs {
		r := d.Resource
		a.docs[r] = d
		switch x := r.(type) {
		case *Application:
			if a.Application == nil {
				a.Application = x
			}
		case *Object:
			a.Objects = append(a.Objects, x)
		case *Role:
			a.Roles = append(a.Roles, x)
		case *Workflow:
			a.Workflows = append(a.Workflows, x)
		case *Approval:
			a.Approvals = append(a.Approvals, x)
		case *Action:
			a.Actions = append(a.Actions, x)
		case *Script:
			a.Scripts = append(a.Scripts, x)
		case *Form:
			a.Forms = append(a.Forms, x)
		case *View:
			a.Views = append(a.Views, x)
		case *Navigation:
			if a.Navigation == nil {
				a.Navigation = x
			}
		case *Prompt:
			a.Prompts = append(a.Prompts, x)
		case *Connector:
			a.Connectors = append(a.Connectors, x)
		case *Posting:
			a.Postings = append(a.Postings, x)
		case *Conversion:
			a.Conversions = append(a.Conversions, x)
		case *Inbound:
			a.Inbounds = append(a.Inbounds, x)
		case *PublicForm:
			a.PublicForms = append(a.PublicForms, x)
		case *PrintTemplate:
			a.PrintTemplates = append(a.PrintTemplates, x)
		}
	}
	return a
}

func contains[T comparable](xs []T, x T) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// step8：用服务端运行时的编译器编译草稿（Options.Runtime，ADR-508）。
func (v *validator) step8() {
	v.step = 8
	if v.opts.Runtime == nil || v.app == nil {
		return
	}
	if v.cache {
		v.app.fp = func(n string) ([sha256.Size]byte, bool) {
			if v.app.Object(n) == nil {
				return [sha256.Size]byte{}, false
			}
			var out [sha256.Size]byte
			copy(out[:], v.ownKey(n))
			return out, true
		}
		defer func() { v.app.fp = nil }()
	}
	for _, is := range v.opts.Runtime(v.app) {
		var d *Document
		if is.Kind != "" {
			d = v.app.DocOf(is.Kind, is.Name)
		}
		if d == nil && v.app.Application != nil {
			d = v.doc(v.app.Application)
		}
		v.errorf(CodeRuntimeCompile, d, "", "运行时编译失败（检查器尚未覆盖的问题，请按说明修正）：%s", is.Message)
	}
}

// DocOf 返回类别 kind、名为 name 的资源文档；没有时返回 nil。
func (a *App) DocOf(kind Kind, name string) *Document {
	for r, d := range a.docs {
		if d != nil && d.Kind() == kind && d.Name() == name && r != nil {
			return d
		}
	}
	return nil
}

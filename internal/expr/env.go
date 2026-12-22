package expr

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/types"
	"github.com/maypok86/otter/v2"
)

// 第 5.15.3 节的限制。
const (
	MaxSourceLen  = 2048   // 源码长度（字符）
	MaxEstimated  = 10000  // 编译时估算的最大成本
	RuntimeCost   = 100000 // 运行时成本上限
	defaultStrLen = 4096   // 未声明 maxLength 的字符串尺寸上界
	defaultListN  = 1000   // 未声明 maxItems 的列表尺寸上界
)

// OldSelfMode 指定 oldSelf 的声明方式（第 5.5.5 节）。
type OldSelfMode int

const (
	OldSelfNone     OldSelfMode = iota // 不声明 oldSelf
	OldSelfPlain                       // oldSelf 与 self 同类型
	OldSelfOptional                    // optionalOldSelf: true，oldSelf 为 optional 类型
)

// Decls 是一个表达式位置可用的变量（第 5.15.1 节）。user 与 now 在所有位置都可用。
type Decls struct {
	Self      *Record // self 为记录
	SelfField *Field  // self 为字段值（字段级规则）
	DynSelf   bool    // self 为结构未知的 map（Self、SelfField 都为空时）
	OldSelf   OldSelfMode
	Child     *Record // rollup filter 的 child
	Input     bool    // 流转或动作的输入（dyn）
	Workflow  bool    // 流程变量：input context output workflow task runtime event（dyn）
	// 跨对象变量（ADR-062，只在服务端求值）。
	Refs     map[string]*Record // ref.<ref 字段>.<目标字段>：ref 字段名 → 目标记录结构
	Parent   *Record            // parent：组成明细的父记录
	Children map[string]*Record // children.<关系名>：关系名 → 明细记录结构（列表元素）
	Line     *Record            // line：Posting / Conversion 的当前明细
	// Request 声明入站接口与公开表单的 request、result（dyn，ADR-081、086），值取自 Activation.Vars。
	Request bool
}

// DeclOption 为表达式位置追加跨对象变量（ADR-062）。
type DeclOption func(*Decls)

// WithRefs 声明 ref 变量：ref 字段名 → 目标记录结构（目标字段只读一层）。
func WithRefs(refs map[string]*Record) DeclOption {
	return func(d *Decls) {
		if len(refs) > 0 {
			d.Refs = refs
		}
	}
}

// WithParent 声明 parent 变量（组成明细的父记录）。
func WithParent(parent *Record) DeclOption { return func(d *Decls) { d.Parent = parent } }

// WithChildren 声明 children 变量：关系名 → 明细记录结构。
func WithChildren(children map[string]*Record) DeclOption {
	return func(d *Decls) {
		if len(children) > 0 {
			d.Children = children
		}
	}
}

func (d Decls) with(opts []DeclOption) Decls {
	for _, o := range opts {
		o(&d)
	}
	return d
}

// ConstraintDecls：spec.constraints（self、oldSelf、user、now，及 ref / parent / children，ADR-063）。
// oldSelf 与 self 同类型；新建记录时调用方应以 self 作为 oldSelf 绑定。
func ConstraintDecls(r *Record, opts ...DeclOption) Decls {
	return Decls{Self: r, OldSelf: OldSelfPlain}.with(opts)
}

// PostingDecls：Posting 的 where / key / increment / set（self 为源记录，line 为当前明细；
// line 为 nil 表示按源记录本身过账；可加 WithRefs 声明 self 的 ref）。
func PostingDecls(self, line *Record, opts ...DeclOption) Decls {
	return Decls{Self: self, Line: line}.with(opts)
}

// ConversionDecls：Conversion 的 when / map / lines.where / lines.map（self 为源表头；line 为源明细，
// 表头位置传 nil；可加 WithRefs 声明 self 的 ref）。
func ConversionDecls(self, line *Record, opts ...DeclOption) Decls {
	return Decls{Self: self, Line: line}.with(opts)
}

// RecordRuleDecls：对象级 x-zeokeel-validations（self、oldSelf、user、now）。
// 可追加 WithRefs / WithParent / WithChildren（ADR-062）。
func RecordRuleDecls(r *Record, old OldSelfMode, opts ...DeclOption) Decls {
	return Decls{Self: r, OldSelf: old}.with(opts)
}

// FieldRuleDecls：字段级 x-zeokeel-validations，self 为该字段的值。
func FieldRuleDecls(f Field, old OldSelfMode) Decls { return Decls{SelfField: &f, OldSelf: old} }

// FormulaDecls：x-zeokeel-formula、表单条件与 Role 的行级 filter（self、user、now）。
func FormulaDecls(r *Record) Decls { return Decls{Self: r} }

// ConditionDecls：守卫、审批条件、动作条件 when、审批人表达式（self、user、now、input）。
// 可追加 WithRefs / WithParent / WithChildren（ADR-062）。
func ConditionDecls(r *Record, opts ...DeclOption) Decls {
	return Decls{Self: r, Input: true}.with(opts)
}

// RollupFilterDecls：x-zeokeel-rollup.filter（child）。
func RollupFilterDecls(child *Record) Decls { return Decls{Child: child} }

// WorkflowDecls：流程表达式（第 11 章）。
func WorkflowDecls() Decls { return Decls{Workflow: true} }

// EngineOptions 配置 Engine。
type EngineOptions struct {
	CacheSize int // 编译缓存的条目上限，默认 10000
	// Calendars 是工作日函数使用的平台日历（ADR-090）；也可在装配后用 SetCalendars 设置。
	Calendars Calendars
}

// Engine 持有 Env 与编译结果的缓存。可并发使用。
type Engine struct {
	envs  *otter.Cache[string, *Env]
	progs *otter.Cache[string, *Program]
	cals  calendarHolder
}

// NewEngine 创建 Engine。
func NewEngine(o EngineOptions) *Engine {
	if o.CacheSize <= 0 {
		o.CacheSize = 10000
	}
	e := &Engine{
		envs:  otter.Must(&otter.Options[string, *Env]{MaximumSize: 1024}),
		progs: otter.Must(&otter.Options[string, *Program]{MaximumSize: o.CacheSize}),
	}
	if o.Calendars != nil {
		e.SetCalendars(o.Calendars)
	}
	return e
}

// Env 是一组变量声明与应用时区下的 CEL 环境。
type Env struct {
	engine *Engine
	key    string
	env    *cel.Env
	decls  Decls
	loc    *time.Location
	self   *cel.Type
	names  map[string]bool // 声明的变量名
}

// Env 返回（必要时创建）给定声明与应用时区的环境；loc 为 nil 时取 UTC。
func (e *Engine) Env(d Decls, loc *time.Location) (*Env, error) {
	if loc == nil {
		loc = time.UTC
	}
	key := d.fingerprint() + "|" + loc.String()
	if env, ok := e.envs.GetIfPresent(key); ok {
		return env, nil
	}
	env, err := newEnv(d, loc)
	if err != nil {
		return nil, err
	}
	env.engine, env.key = e, key
	e.envs.Set(key, env)
	return env, nil
}

func (d Decls) fingerprint() string {
	var b strings.Builder
	rec := func(tag string, r *Record) {
		if r == nil {
			return
		}
		fmt.Fprintf(&b, "%s:%s{", tag, r.Name)
		for _, f := range r.Fields {
			fmt.Fprintf(&b, "%s:%s:%d:%d,", f.Name, f.Type, f.MaxLength, f.MaxItems)
		}
		b.WriteString("}")
	}
	rec("self", d.Self)
	rec("child", d.Child)
	rec("parent", d.Parent)
	rec("line", d.Line)
	for _, n := range sortedRecordKeys(d.Refs) {
		rec("ref."+n, d.Refs[n])
	}
	for _, n := range sortedRecordKeys(d.Children) {
		fmt.Fprintf(&b, "|max=%d|", d.Children[n].MaxItems)
		rec("children."+n, d.Children[n])
	}
	if f := d.SelfField; f != nil {
		fmt.Fprintf(&b, "field:%s:%s:%d:%d", f.Name, f.Type, f.MaxLength, f.MaxItems)
	}
	fmt.Fprintf(&b, "|dyn=%t|old=%d|in=%t|wf=%t|req=%t", d.DynSelf, d.OldSelf, d.Input, d.Workflow, d.Request)
	return b.String()
}

func newEnv(d Decls, loc *time.Location) (*Env, error) {
	p, err := newProvider()
	if err != nil {
		return nil, err
	}
	env := &Env{decls: d, loc: loc, names: map[string]bool{}}
	var vars []cel.EnvOption
	declare := func(name string, t *cel.Type) {
		vars = append(vars, cel.Variable(name, t))
		env.names[name] = true
	}
	declare("user", types.NewObjectType(userTypeName))
	declare("now", cel.TimestampType)
	switch {
	case d.Self != nil:
		env.self, err = p.addRecord("zeokeel.record", d.Self)
	case d.SelfField != nil:
		env.self, err = celTypeOf(d.SelfField.Type)
	case d.DynSelf:
		env.self = cel.MapType(cel.StringType, cel.DynType)
	}
	if err != nil {
		return nil, err
	}
	if env.self != nil {
		declare("self", env.self)
		switch d.OldSelf {
		case OldSelfPlain:
			declare("oldSelf", env.self)
		case OldSelfOptional:
			declare("oldSelf", cel.OptionalType(env.self))
		}
	}
	if d.Child != nil {
		ct, err := p.addRecord("zeokeel.child", d.Child)
		if err != nil {
			return nil, err
		}
		declare("child", ct)
	}
	if err := declareCrossObject(p, d, declare); err != nil {
		return nil, err
	}
	if d.Input || d.Workflow {
		declare("input", cel.DynType)
	}
	if d.Workflow {
		for _, n := range []string{"context", "output", "workflow", "task", "runtime", "event"} {
			declare(n, cel.DynType)
		}
	}
	if d.Request {
		declare("request", cel.DynType)
		declare("result", cel.DynType)
	}
	opts := []cel.EnvOption{
		cel.CustomTypeAdapter(p.Registry),
		cel.CustomTypeProvider(p),
		cel.OptionalTypes(),
		cel.ParserExpressionSizeLimit(MaxSourceLen),
	}
	opts = append(opts, vars...)
	opts = append(opts, library(loc)...)
	env.env, err = cel.NewEnv(opts...)
	if err != nil {
		return nil, fmt.Errorf("创建 CEL 环境：%w", err)
	}
	return env, nil
}

// Result 指定表达式结果的期望类型。
type Result struct {
	name string
	t    *cel.Type
}

var (
	AnyResult    = Result{name: "any"}
	BoolResult   = Result{name: "bool", t: cel.BoolType}
	StringResult = Result{name: "string", t: cel.StringType}
	// DurationResult 用于 SLA 目标时长（ADR-091）。
	DurationResult = Result{name: "duration", t: cel.DurationType}
	// StringListResult 用于审批人表达式（用户 ID 列表）。
	StringListResult = Result{name: "list(string)", t: cel.ListType(cel.StringType)}
)

// CELResult 返回 CEL 类型名（bool、string、int、double、timestamp、list(string)、map、dyn，
// 与第 5.5.4 节 "CEL 中的类型" 一列一致）对应的结果类型；空串与 dyn 表示任意类型。
func CELResult(name string) (Result, error) {
	switch name {
	case "", "dyn", "any":
		return AnyResult, nil
	case "bool":
		return BoolResult, nil
	case "string":
		return StringResult, nil
	case "list(string)":
		return StringListResult, nil
	case "int":
		return Result{name: name, t: cel.IntType}, nil
	case "double":
		return Result{name: name, t: cel.DoubleType}, nil
	case "timestamp":
		return Result{name: name, t: cel.TimestampType}, nil
	case "map":
		return Result{name: name, t: cel.MapType(cel.StringType, cel.DynType)}, nil
	case "duration":
		return DurationResult, nil
	}
	return Result{}, fmt.Errorf("未知的 CEL 结果类型 %q", name)
}

// FieldResult 返回逻辑类型在 CEL 中对应的结果类型（公式字段）。未知类型按 any 处理。
func FieldResult(logical string) Result {
	t, err := celTypeOf(logical)
	if err != nil {
		return AnyResult
	}
	return Result{name: logical, t: t}
}

// Issue 是一条编译错误，Line / Column 从 1 开始。
type Issue struct {
	Line    int
	Column  int
	Message string
}

// CompileError 是编译、类型检查或成本估算失败的错误（中文，带位置）。
type CompileError struct {
	Issues []Issue
}

func (e *CompileError) Error() string {
	parts := make([]string, len(e.Issues))
	for i, is := range e.Issues {
		parts[i] = fmt.Sprintf("第 %d 行第 %d 列：%s", is.Line, is.Column, is.Message)
	}
	return strings.Join(parts, "；")
}

func oneIssue(format string, a ...any) *CompileError {
	return &CompileError{Issues: []Issue{{Line: 1, Column: 1, Message: fmt.Sprintf(format, a...)}}}
}

// Program 是编译后的表达式。可并发求值。
type Program struct {
	env  *Env
	src  string
	ast  *cel.Ast
	prg  cel.Program
	vars map[string]bool
	self []string
	// paths 是以顶层变量开头的字段访问链（ADR-509）
	paths [][]string
	// 跨对象引用（ADR-062）
	refPaths   map[string][]string
	childPaths map[string][]string
}

// Source 返回源码。
func (p *Program) Source() string { return p.src }

// AST 返回类型检查后的 AST（供 sqlgen 使用）。
func (p *Program) AST() *cel.Ast { return p.ast }

// Location 返回应用时区。
func (p *Program) Location() *time.Location { return p.env.loc }

// Decls 返回编译时使用的变量声明。
func (p *Program) Decls() Decls { return p.env.decls }

// UsesVar 报告表达式是否引用了变量 name。
func (p *Program) UsesVar(name string) bool { return p.vars[name] }

// Vars 返回表达式引用的已声明变量名（排序；不含宏的迭代变量）。
func (p *Program) Vars() []string {
	var out []string
	for v := range p.vars {
		if p.env.names[v] {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// RefPaths 返回表达式用到的跨对象字段（ADR-062）：ref 字段名 → 目标字段名（排序、去重），
// 供服务端按目标对象批量预取。键 "parent" 收集 parent.<字段>。未引用时返回空 map。
func (p *Program) RefPaths() map[string][]string { return p.refPaths }

// ChildPaths 返回表达式用到的 children.<关系名> 及其元素字段：关系名 → 字段名（排序、去重；
// 宏中通过迭代变量访问的字段一并收集，无法静态确定时为空列表，表示需要全部字段）。
func (p *Program) ChildPaths() map[string][]string { return p.childPaths }

// Paths 返回以顶层变量开头的字段访问链（如 event.data.record.amount，含各级前缀；排序、去重；
// 宏的迭代变量开头的不算），供检查器核对 dyn 变量（event 等）的字段（ADR-509）。
func (p *Program) Paths() [][]string { return p.paths }

// SelfFields 返回引用的 self.<字段>（排序、去重），用于公式依赖图（第 7.6 节）。
func (p *Program) SelfFields() []string { return p.self }

// Compile 编译、类型检查并估算成本（第 5.15.3 节）。结果按 (环境, 期望类型, 源码) 缓存。
func (env *Env) Compile(src string, want Result) (*Program, error) {
	key := env.key + "|" + want.name + "|" + src
	if env.engine != nil {
		if p, ok := env.engine.progs.GetIfPresent(key); ok {
			return p, nil
		}
	}
	p, err := env.compile(src, want)
	if err != nil {
		return nil, err
	}
	if env.engine != nil {
		env.engine.progs.Set(key, p)
	}
	return p, nil
}

func (env *Env) compile(src string, want Result) (*Program, error) {
	if n := utf8.RuneCountInString(src); n > MaxSourceLen {
		return nil, oneIssue("表达式长度 %d 超过上限 %d 字符", n, MaxSourceLen)
	}
	a, iss := env.env.Compile(src)
	if iss != nil && iss.Err() != nil {
		return nil, translateIssues(iss)
	}
	if want.t != nil {
		out := a.OutputType()
		if !out.IsExactType(types.DynType) && !want.t.IsAssignableType(out) {
			return nil, oneIssue("结果类型为 %s，期望 %s", out, want.name)
		}
	}
	est, err := env.env.EstimateCost(a, &estimator{decls: env.decls, ranges: comprehensionRanges(a)})
	if err != nil {
		return nil, oneIssue("成本估算失败：%v", err)
	}
	if est.Max > MaxEstimated {
		return nil, oneIssue("表达式估算成本 %d 超过上限 %d；请在 Schema 中为字符串、列表字段声明 maxLength / maxItems", est.Max, MaxEstimated)
	}
	prg, err := env.env.Program(a,
		cel.CostLimit(RuntimeCost),
		cel.InterruptCheckFrequency(100),
	)
	if err != nil {
		return nil, oneIssue("生成程序失败：%v", err)
	}
	p := &Program{env: env, src: src, ast: a, prg: prg, vars: map[string]bool{}}
	p.collectRefs()
	if msg := p.collectCrossRefs(); msg != "" {
		return nil, oneIssue("%s", msg)
	}
	return p, nil
}

// collectRefs 收集引用的变量与 self 字段。
func (p *Program) collectRefs() {
	fields := map[string]bool{}
	nav := ast.NavigateAST(p.ast.NativeRep())
	for _, e := range ast.MatchDescendants(nav, func(e ast.NavigableExpr) bool {
		return e.Kind() == ast.IdentKind || e.Kind() == ast.SelectKind
	}) {
		switch e.Kind() {
		case ast.IdentKind:
			p.vars[e.AsIdent()] = true
		case ast.SelectKind:
			s := e.AsSelect()
			if s.Operand().Kind() == ast.IdentKind && s.Operand().AsIdent() == "self" && p.env.decls.Self != nil {
				fields[s.FieldName()] = true
			}
		}
	}
	for f := range fields {
		p.self = append(p.self, f)
	}
	sort.Strings(p.self)
	p.collectPaths(nav)
}

// collectPaths 收集字段访问链（Paths）。
func (p *Program) collectPaths(nav ast.NavigableExpr) {
	iter := map[string]bool{}
	for _, e := range ast.MatchDescendants(nav, func(e ast.NavigableExpr) bool { return e.Kind() == ast.ComprehensionKind }) {
		c := e.AsComprehension()
		iter[c.IterVar()], iter[c.AccuVar()] = true, true
		if v2 := c.IterVar2(); v2 != "" {
			iter[v2] = true
		}
	}
	seen := map[string]bool{}
	for _, e := range ast.MatchDescendants(nav, func(e ast.NavigableExpr) bool { return e.Kind() == ast.SelectKind }) {
		var chain []string
		x := ast.Expr(e)
		for x.Kind() == ast.SelectKind {
			s := x.AsSelect()
			chain = append(chain, s.FieldName())
			x = s.Operand()
		}
		if x.Kind() != ast.IdentKind || iter[x.AsIdent()] {
			continue
		}
		chain = append(chain, x.AsIdent())
		slices.Reverse(chain)
		if k := strings.Join(chain, "."); !seen[k] {
			seen[k] = true
			p.paths = append(p.paths, chain)
		}
	}
	slices.SortFunc(p.paths, func(a, b []string) int { return strings.Compare(strings.Join(a, "."), strings.Join(b, ".")) })
}

// estimator 以字段的 maxLength / maxItems 作为尺寸上界（第 5.15.3 节）。
type estimator struct {
	decls  Decls
	ranges map[int64]bool // 宏迭代范围的表达式 ID
}

// comprehensionRanges 返回宏（all、exists 等）迭代范围的表达式 ID。
func comprehensionRanges(a *cel.Ast) map[int64]bool {
	out := map[int64]bool{}
	nav := ast.NavigateAST(a.NativeRep())
	for _, e := range ast.MatchDescendants(nav, func(e ast.NavigableExpr) bool { return e.Kind() == ast.ComprehensionKind }) {
		out[e.AsComprehension().IterRange().ID()] = true
	}
	return out
}

// EstimateCallCost 为 optional 的取值（oldSelf.value()、oldSelf.orValue(x)）给出结果尺寸：
// optionalOldSelf 时 oldSelf 为 optional，cel-go 不为函数调用结果推导尺寸，否则对其使用宏的估算为无界。
func (e *estimator) EstimateCallCost(function, overloadID string, target *cost.AstNode, args []cost.AstNode) *cost.CallEstimate {
	switch overloadID {
	case "optional_value", "optional_orValue_value":
	default:
		return nil
	}
	if target == nil {
		return nil
	}
	t := (*target).Type()
	if t == nil || t.Kind() != types.OpaqueKind || len(t.Parameters()) != 1 {
		return nil
	}
	size := e.sizeOf((*target).Path(), t.Parameters()[0])
	if size == nil {
		return nil
	}
	if overloadID == "optional_orValue_value" && len(args) == 1 {
		other := args[0].ComputedSize()
		if other == nil {
			other = e.sizeOf(args[0].Path(), args[0].Type())
		}
		if other == nil {
			return nil
		}
		u := size.Union(*other)
		size = &u
	}
	return &cost.CallEstimate{CostEstimate: cost.FixedCostEstimate(1), ResultSize: size}
}

func (e *estimator) EstimateSize(n cost.AstNode) *cost.SizeEstimate {
	path := n.Path()
	if path == nil && n.Expr() != nil {
		path = optionalPath(n.Expr())
	}
	// 结构未知的 dyn 值作为宏的迭代范围时是列表，按 1000 个元素估算（第 5.15.3 节）
	if t := n.Type(); t != nil && t.Kind() == types.DynKind && n.Expr() != nil && e.ranges[n.Expr().ID()] {
		if _, ok := e.fieldOf(path); !ok {
			return &cost.SizeEstimate{Min: 0, Max: defaultListN}
		}
	}
	return e.sizeOf(path, n.Type())
}

// optionalPath 解析经过 optional 取值的字段路径：oldSelf.value().x、oldSelf.orValue(...).x、
// oldSelf.?x 等，cel-go 不为这类表达式记录路径。不能解析时返回 nil。
func optionalPath(x ast.Expr) []string {
	switch x.Kind() {
	case ast.IdentKind:
		return []string{x.AsIdent()}
	case ast.SelectKind:
		if p := optionalPath(x.AsSelect().Operand()); p != nil {
			return append(p, x.AsSelect().FieldName())
		}
	case ast.CallKind:
		c := x.AsCall()
		switch {
		case c.IsMemberFunction() && (c.FunctionName() == "value" || c.FunctionName() == "orValue"):
			return optionalPath(c.Target())
		case c.FunctionName() == "_?._" && len(c.Args()) == 2 && c.Args()[1].Kind() == ast.LiteralKind:
			if f, ok := c.Args()[1].AsLiteral().(types.String); ok {
				if p := optionalPath(c.Args()[0]); p != nil {
					return append(p, string(f))
				}
			}
		}
	}
	return nil
}

// sizeOf 返回路径对应字段声明的上界，未声明时按类型取默认上界。
func (e *estimator) sizeOf(path []string, t *types.Type) *cost.SizeEstimate {
	if f, ok := e.fieldOf(path); ok {
		if f.MaxLength > 0 {
			return &cost.SizeEstimate{Min: 0, Max: uint64(f.MaxLength)}
		}
		if f.MaxItems > 0 {
			return &cost.SizeEstimate{Min: 0, Max: uint64(f.MaxItems)}
		}
	}
	if t == nil {
		return nil
	}
	switch t.Kind() {
	case types.StringKind, types.BytesKind:
		return &cost.SizeEstimate{Min: 0, Max: defaultStrLen}
	case types.ListKind, types.MapKind, types.StructKind:
		return &cost.SizeEstimate{Min: 0, Max: defaultListN}
	case types.DynKind:
		return &cost.SizeEstimate{Min: 0, Max: defaultStrLen}
	}
	return nil
}

func (e *estimator) fieldOf(path []string) (Field, bool) {
	if len(path) == 0 {
		return Field{}, false
	}
	switch path[0] {
	case "self", "oldSelf":
		if len(path) == 1 && e.decls.SelfField != nil {
			return *e.decls.SelfField, true
		}
		if len(path) == 2 && e.decls.Self != nil {
			return e.decls.Self.field(path[1])
		}
	case "child":
		if len(path) == 2 && e.decls.Child != nil {
			return e.decls.Child.field(path[1])
		}
	case "parent":
		if len(path) == 2 && e.decls.Parent != nil {
			return e.decls.Parent.field(path[1])
		}
	case "line":
		if len(path) == 2 && e.decls.Line != nil {
			return e.decls.Line.field(path[1])
		}
	case "ref":
		if r := e.decls.Refs[path[min(1, len(path)-1)]]; len(path) == 3 && r != nil {
			return r.field(path[2])
		}
	case "children":
		// children.<关系名> 的列表上界为组成关系的 maxItems（第 5.15.3 节）
		if r := e.decls.Children[path[min(1, len(path)-1)]]; len(path) == 2 && r != nil {
			n := r.MaxItems
			if n <= 0 {
				n = defaultListN
			}
			return Field{Name: path[1], MaxItems: n}, true
		}
	}
	return Field{}, false
}

// issuePatterns 把 cel-go 的英文错误改写为中文。
var issuePatterns = []struct {
	re  *regexp.Regexp
	out string
}{
	{regexp.MustCompile(`^undeclared reference to '([^']*)'.*$`), "未声明的标识符 '$1'"},
	{regexp.MustCompile(`^undefined field '([^']*)'.*$`), "未定义的字段 '$1'"},
	{regexp.MustCompile(`^found no matching overload for '([^']*)' applied to '(.*)'.*$`), "函数或运算符 '$1' 不接受参数类型 $2"},
	{regexp.MustCompile(`^Syntax error: (.*)$`), "语法错误：$1"},
	{regexp.MustCompile(`^expression size code point count exceeds limit.*$`), "表达式长度超过上限 2048 字符"},
	{regexp.MustCompile(`^type '([^']*)' does not support field selection.*$`), "类型 $1 不支持字段访问"},
}

func translateMessage(msg string) string {
	for _, p := range issuePatterns {
		if p.re.MatchString(msg) {
			return p.re.ReplaceAllString(msg, p.out)
		}
	}
	return "CEL 错误：" + msg
}

func translateIssues(iss *cel.Issues) *CompileError {
	ce := &CompileError{}
	for _, e := range iss.Errors() {
		line, col := e.Location.Line(), e.Location.Column()+1
		if line < 1 {
			line = 1
		}
		if col < 1 {
			col = 1
		}
		ce.Issues = append(ce.Issues, Issue{Line: line, Column: col, Message: translateMessage(e.Message)})
	}
	if len(ce.Issues) == 0 {
		ce.Issues = []Issue{{Line: 1, Column: 1, Message: "CEL 错误：" + iss.String()}}
	}
	return ce
}

// CheckRuleFlags 检查 x-zeokeel-validations 中 optionalOldSelf 与 when 的组合（第 5.5.5 节）。
// usesOldSelf 由 Program.UsesVar("oldSelf") 得到；when 为 create / update / always（空串视为 always）。
func CheckRuleFlags(usesOldSelf, optionalOldSelf bool, when string) []string {
	var out []string
	if !usesOldSelf && optionalOldSelf {
		out = append(out, "规则未引用 oldSelf，不能设置 optionalOldSelf")
	}
	if usesOldSelf && !optionalOldSelf && when == "create" {
		out = append(out, "引用 oldSelf 且未设置 optionalOldSelf 的规则在新建时不执行，when: create 使其永远不会执行")
	}
	return out
}

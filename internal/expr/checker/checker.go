// Package checker 是 DSL 校验第 6 步（规格第 5.16 节）对 CEL 表达式的检查：编译、类型检查、
// 成本估算（第 5.15.3 节），以及行级条件与汇总过滤的可翻译子集检查（第 8.6 节）。
//
// 它是 schema 所需的 dsl.ExprChecker 的底层实现。expr 位于第 4 层，不能 import schema/dsl，
// 因此这里定义与 dsl.ExprRequest / dsl.ExprInfo 一一对应的 Request / Info，由 cmd/zeokeel
// 做字段拷贝的适配后注入。
package checker

import (
	"fmt"
	"sort"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

// 表达式位置，与 dsl.ExprKind 的取值相同。
const (
	KindValidation        = "validation"
	KindMessageExpression = "message_expression"
	KindFormula           = "formula"
	KindRollupFilter      = "rollup_filter"
	KindGuard             = "guard"
	KindApprovalWhen      = "approval_when"
	KindRowFilter         = "row_filter"
	KindPermissionWhen    = "permission_when"
	KindStepWhen          = "step_when"
	KindAssigneeUser      = "assignee_user"
	KindAssigneeList      = "assignee_list"
	KindFormCondition     = "form_condition"
)

// Field 是记录字段在 CEL 中的类型与成本估算上界（对应 dsl.Field）。
type Field struct {
	// Type 是 CEL 类型名：string、int、double、bool、timestamp、list(string)、map、dyn。
	Type string
	// Logical 是逻辑类型（第 5.5.4 节，可选）。给出时按它声明字段并做可翻译子集检查；
	// 省略时按 CEL 类型取代表性的逻辑类型（系统列取第 4.7 节的类型），uuid 字段与 date 字段
	// 的可翻译性因此可能判断不准。
	Logical   string
	MaxLength int
	MaxItems  int
}

// Request 是一个待检查的表达式（对应 dsl.ExprRequest）。
type Request struct {
	Expr string
	Kind string
	// Result 是期望的结果类型（CEL 类型名）；空串或 dyn 表示任意。
	Result string
	// Translatable 为 true 时表达式必须属于可翻译为 SQL 的子集（第 8.6 节）。
	Translatable bool
	// Vars 是可用的变量。user 与 now 在所有位置都可用（第 5.15.1 节）。
	Vars []string
	// Self 是 self 为记录时的字段（含系统列）；字段级规则时为 nil，改用 SelfType。
	// self 可用而 Self、SelfType 都为空时，self 为结构未知的 map。
	Self map[string]Field
	// SelfType / SelfLogical / SelfMaxLength / SelfMaxItems 描述字段级规则中 self 的类型。
	SelfType      string
	SelfLogical   string
	SelfMaxLength int
	SelfMaxItems  int
	// OptionalOldSelf 为 true 时 oldSelf 声明为 optional（第 5.5.5 节）。
	OptionalOldSelf bool
	// Input 是 input 变量的字段类型；目前 input 一律按 dyn 声明（字段类型保留供以后使用）。
	Input map[string]Field
	// Child 是汇总过滤中 child 变量的字段。
	Child map[string]Field
	// 跨对象变量（ADR-062）：Vars 含对应变量名时才声明。
	Ref         map[string]map[string]Field // ref 字段名 → 目标对象字段
	Parent      map[string]Field            // 组成明细的父对象字段
	Children    map[string]map[string]Field // 组成关系名 → 明细字段
	ChildrenMax map[string]int              // 组成关系名 → maxItems（成本估算）
	Line        map[string]Field            // 过账 / 转换的当前明细字段
}

// Info 是检查通过后的表达式信息（对应 dsl.ExprInfo）。
type Info struct {
	// Vars 是表达式实际引用的已声明变量名（排序）。
	Vars []string
	// RefPaths / ChildPaths 见 expr.Program.RefPaths / ChildPaths。
	RefPaths map[string][]string
	// Paths 见 expr.Program.Paths（ADR-509）。
	Paths      [][]string
	ChildPaths map[string][]string
}

// Checker 检查表达式。可并发使用。
type Checker struct {
	engine *expr.Engine
}

// New 创建 Checker；engine 的编译缓存与求值共用。
func New(engine *expr.Engine) *Checker { return &Checker{engine: engine} }

// workflowVars 是流程表达式的变量（第 11 章）。
// bounded: 只读常量表，初始化后不再写入。
var workflowVars = map[string]bool{"context": true, "output": true, "workflow": true, "task": true, "runtime": true, "event": true}

// Check 编译、类型检查并估算成本；Translatable 时再检查可翻译子集。
// 编译与翻译错误为 *expr.CompileError（中文，带位置），其他错误为请求本身有误。
func (c *Checker) Check(r Request) (Info, error) {
	want, err := expr.CELResult(r.Result)
	if err != nil {
		return Info{}, err
	}
	d, err := decls(r)
	if err != nil {
		return Info{}, err
	}
	env, err := c.engine.Env(d, nil)
	if err != nil {
		return Info{}, err
	}
	p, err := env.Compile(r.Expr, want)
	if err != nil {
		return Info{}, err
	}
	if r.Translatable {
		mode := sqlgen.RowFilter
		known := d.Self != nil
		if r.Kind == KindRollupFilter {
			mode, known = sqlgen.RollupFilter, d.Child != nil
		}
		// 记录结构未知（例如条目作用于多个对象）时无法检查列，留给按对象生成 SQL 时报错
		if known {
			if err := sqlgen.Check(p, mode); err != nil {
				return Info{}, err
			}
		}
	}
	return Info{Vars: p.Vars(), RefPaths: p.RefPaths(), ChildPaths: p.ChildPaths(), Paths: p.Paths()}, nil
}

func decls(r Request) (expr.Decls, error) {
	has := map[string]bool{}
	for _, v := range r.Vars {
		has[v] = true
	}
	var d expr.Decls
	if has["self"] {
		switch {
		case r.Self != nil:
			rec, err := record("self", r.Self)
			if err != nil {
				return d, err
			}
			d.Self = rec
		case r.SelfType != "":
			lt, err := logical("", Field{Type: r.SelfType, Logical: r.SelfLogical})
			if err != nil {
				return d, err
			}
			d.SelfField = &expr.Field{Name: "self", Type: lt, MaxLength: r.SelfMaxLength, MaxItems: r.SelfMaxItems}
		default:
			d.DynSelf = true
		}
		if has["oldSelf"] {
			d.OldSelf = expr.OldSelfPlain
			if r.OptionalOldSelf {
				d.OldSelf = expr.OldSelfOptional
			}
		}
	}
	if has["child"] {
		rec, err := record("child", r.Child)
		if err != nil {
			return d, err
		}
		d.Child = rec
	}
	if has["ref"] && len(r.Ref) > 0 {
		d.Refs = map[string]*expr.Record{}
		for n, fs := range r.Ref {
			rec, err := record(n, fs)
			if err != nil {
				return d, err
			}
			d.Refs[n] = rec
		}
	}
	if has["parent"] && r.Parent != nil {
		rec, err := record("parent", r.Parent)
		if err != nil {
			return d, err
		}
		d.Parent = rec
	}
	if has["children"] && len(r.Children) > 0 {
		d.Children = map[string]*expr.Record{}
		for n, fs := range r.Children {
			rec, err := record(n, fs)
			if err != nil {
				return d, err
			}
			rec.MaxItems = r.ChildrenMax[n]
			d.Children[n] = rec
		}
	}
	if has["line"] && r.Line != nil {
		rec, err := record("line", r.Line)
		if err != nil {
			return d, err
		}
		d.Line = rec
	}
	d.Input = has["input"]
	d.Request = has["request"] || has["result"] // 入站接口与公开表单（ADR-081、086）
	for v := range has {
		if workflowVars[v] {
			d.Workflow = true
		}
	}
	return d, nil
}

// record 按字段名排序构造记录结构（排序使编译缓存的键稳定）。
func record(name string, fields map[string]Field) (*expr.Record, error) {
	names := make([]string, 0, len(fields))
	for n := range fields {
		names = append(names, n)
	}
	sort.Strings(names)
	rec := &expr.Record{Name: name}
	for _, n := range names {
		f := fields[n]
		lt, err := logical(n, f)
		if err != nil {
			return nil, err
		}
		rec.Fields = append(rec.Fields, expr.Field{Name: n, Type: lt, MaxLength: f.MaxLength, MaxItems: f.MaxItems})
	}
	return rec, nil
}

// celLogical 是只知道 CEL 类型时取的代表性逻辑类型。
// bounded: 只读常量表，初始化后不再写入。
var celLogical = map[string]string{
	"string": "text", "int": "integer", "double": "decimal", "bool": "boolean", "timestamp": "datetime",
	"list(string)": "multienum", "map": "json", "dyn": "json",
}

// systemCEL 是系统列（第 4.7 节）逻辑类型的 CEL 类型名。
// bounded: 只读常量表，初始化后不再写入。
var systemCEL = map[string]string{"ref": "string", "user": "string", "datetime": "timestamp", "integer": "int"}

func logical(name string, f Field) (string, error) {
	if f.Logical != "" {
		return f.Logical, nil
	}
	for _, s := range expr.SystemFields() {
		if s.Name == name && systemCEL[s.Type] == f.Type {
			return s.Type, nil
		}
	}
	if lt, ok := celLogical[f.Type]; ok {
		return lt, nil
	}
	return "", fmt.Errorf("字段 %s 的类型 %q 不是 CEL 类型名", name, f.Type)
}

package expr

import (
	"context"
	"errors"
	"fmt"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
)

// User 是 CEL 中的 user 变量（第 5.15.1 节）。
type User struct {
	ID                string
	Roles             []string // 本应用中的角色名
	Departments       []string
	PrimaryDepartment string // 空串表示没有主部门（在 CEL 中不出现）
	Level             int    // 职级（主岗位职级，ADR-070）；没有岗位时为 0
	// Company 是主公司（主部门向上最近的公司部门，ADR-095）；空串表示没有（在 CEL 中不出现）。
	Company string
	// Companies 是所属公司（每个所属部门向上最近的公司部门，去重）。
	Companies []string
}

// Org 提供组织关系查询，供 isSubordinateOf / inDepartment 在内存求值时使用。
// 由调用方（platform 等更高层模块）实现并注入。
type Org interface {
	// IsSubordinateOf 报告 userID 是否为 managerID 的直接或间接下属。
	IsSubordinateOf(ctx context.Context, userID, managerID string) (bool, error)
	// InDepartment 报告 userID 是否属于 deptID 或其下级部门。
	InDepartment(ctx context.Context, userID, deptID string) (bool, error)
}

// DeptOrg 是可选的部门关系查询（ADR-077）：Org 同时实现它时 deptUnder 在内存中可求值，否则求值出错。
// 单独定义以保持 Org 接口向后兼容。
type DeptOrg interface {
	// DeptUnder 报告部门 deptID 是否为 ancestorID 本身或其下级部门。
	DeptUnder(ctx context.Context, deptID, ancestorID string) (bool, error)
}

// Activation 是一次求值的变量绑定。记录类值（Self、OldSelf、Child）应为 Record.Value 的结果；
// 值为 nil 的键在绑定时被去掉（第 5.15.1 节）。
type Activation struct {
	Self    any // 记录 map[string]any，或字段级规则中的字段值
	OldSelf any // OldSelfPlain：旧记录；OldSelfOptional：nil 表示 optional.none()
	Child   map[string]any
	User    *User
	Now     time.Time      // 零值时取当前时间
	Input   any            // 流转 / 动作输入，流程实例输入
	Vars    map[string]any // 流程变量：context output workflow task runtime event；入站与公开表单：request result
	Org     Org
	// 跨对象变量（ADR-062）：值为记录的 JSON 表示（与 Self 相同，经 Record.Value 转换）。
	Refs     map[string]map[string]any   // ref 字段名 → 目标记录；空值或已删除的目标不出现
	Parent   map[string]any              // 组成明细的父记录
	Children map[string][]map[string]any // 关系名 → 明细记录列表
	Line     map[string]any              // Posting / Conversion 的当前明细
	// Calendar 是工作日函数省略日历名时使用的日历（应用的 Application.spec.calendar）；空串为 default（ADR-090）。
	Calendar string
}

// EvalError 是求值错误（含超出运行时成本上限）。
type EvalError struct {
	Message string
	cause   error
}

func (e *EvalError) Error() string { return "表达式求值失败：" + e.Message }
func (e *EvalError) Unwrap() error { return e.cause }

// Eval 求值并返回 Go 值：bool、int64、uint64、float64、string、[]byte、time.Time、
// time.Duration、[]any、map[string]any、nil（null）。optional 值解包，none 返回 nil。
func (p *Program) Eval(ctx context.Context, a Activation) (any, error) {
	v, err := p.eval(ctx, a)
	if err != nil {
		return nil, err
	}
	return toNative(v)
}

// EvalBool 求值并要求结果为 bool。
func (p *Program) EvalBool(ctx context.Context, a Activation) (bool, error) {
	v, err := p.eval(ctx, a)
	if err != nil {
		return false, err
	}
	b, ok := v.(types.Bool)
	if !ok {
		return false, &EvalError{Message: fmt.Sprintf("结果类型为 %s，期望 bool", v.Type().TypeName())}
	}
	return bool(b), nil
}

// EvalString 求值并要求结果为 string。
func (p *Program) EvalString(ctx context.Context, a Activation) (string, error) {
	v, err := p.eval(ctx, a)
	if err != nil {
		return "", err
	}
	s, ok := v.(types.String)
	if !ok {
		return "", &EvalError{Message: fmt.Sprintf("结果类型为 %s，期望 string", v.Type().TypeName())}
	}
	return string(s), nil
}

func (p *Program) eval(ctx context.Context, a Activation) (ref.Val, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	act, err := p.activation(ctx, a)
	if err != nil {
		return nil, err
	}
	v, _, err := p.prg.ContextEval(ctx, act)
	if err != nil {
		return nil, &EvalError{Message: err.Error(), cause: err}
	}
	if types.IsError(v) {
		ev := &EvalError{Message: fmt.Sprint(v)}
		if e, ok := v.(*types.Err); ok {
			ev.cause = e
		}
		return nil, ev
	}
	return v, nil
}

func (p *Program) activation(ctx context.Context, a Activation) (cel.Activation, error) {
	env := p.env
	adapter := env.env.CELTypeAdapter()
	now := a.Now
	if now.IsZero() {
		now = time.Now()
	}
	vars := map[string]any{"now": now}
	u := a.User
	if u == nil {
		u = &User{}
	}
	um := map[string]any{"id": u.ID, "roles": nonNil(u.Roles), "departments": nonNil(u.Departments), "level": int64(u.Level),
		"companies": nonNil(u.Companies)}
	if u.PrimaryDepartment != "" {
		um["primaryDepartment"] = u.PrimaryDepartment
	}
	if u.Company != "" {
		um["company"] = u.Company
	}
	vars["user"] = &objVal{typ: types.NewObjectType(userTypeName), m: um, adapter: adapter}

	bindSelf := func(v any) any {
		if env.decls.Self == nil {
			if m, ok := v.(map[string]any); ok {
				return dropNil(m)
			}
			return v
		}
		m, _ := v.(map[string]any)
		return &objVal{typ: env.self, m: dropNil(m), adapter: adapter}
	}
	if env.self != nil {
		if a.Self == nil && env.decls.Self == nil && !env.decls.DynSelf {
			return nil, &EvalError{Message: "字段级规则的 self 不能为 NULL"}
		}
		vars["self"] = bindSelf(a.Self)
		switch env.decls.OldSelf {
		case OldSelfPlain:
			if a.OldSelf != nil {
				vars["oldSelf"] = bindSelf(a.OldSelf)
			} else if p.UsesVar("oldSelf") {
				return nil, &EvalError{Message: "oldSelf 未提供（引用 oldSelf 的规则在新建时不执行）"}
			}
		case OldSelfOptional:
			if a.OldSelf == nil {
				vars["oldSelf"] = types.OptionalNone
			} else {
				vars["oldSelf"] = types.OptionalOf(adapter.NativeToValue(bindSelf(a.OldSelf)))
			}
		}
	}
	if env.decls.Child != nil {
		vars["child"] = &objVal{typ: types.NewObjectType(childTypeName(env.decls.Child)), m: dropNil(a.Child), adapter: adapter}
	}
	bindCrossObject(env.decls, a, adapter, vars)
	if env.decls.Input || env.decls.Workflow {
		vars["input"] = a.Input
	}
	if env.decls.Workflow {
		for _, n := range []string{"context", "output", "workflow", "task", "runtime", "event"} {
			vars[n] = a.Vars[n]
		}
	}
	if env.decls.Request {
		vars["request"], vars["result"] = a.Vars["request"], a.Vars["result"]
	}
	org := a.Org
	today := types.Timestamp{Time: startOfDay(now, env.loc)}
	orgCall := func(f func(context.Context, string, string) (bool, error)) cel.LateBoundFunction {
		return func(_ string, args ...ref.Val) ref.Val {
			if org == nil {
				return types.NewErr("未提供组织关系查询")
			}
			ok, err := f(ctx, string(args[0].(types.String)), string(args[1].(types.String)))
			if err != nil {
				return types.NewErr("组织关系查询失败：%s", err.Error())
			}
			return types.Bool(ok)
		}
	}
	defCal := a.Calendar
	if defCal == "" {
		defCal = CalendarFromContext(ctx)
	}
	funcs := calendarFuncs(ctx, env.engine.calendars(), defCal)
	funcs["today"] = func(string, ...ref.Val) ref.Val { return today }
	if org != nil {
		funcs["isSubordinateOf"] = orgCall(org.IsSubordinateOf)
		funcs["inDepartment"] = orgCall(org.InDepartment)
	} else {
		funcs["isSubordinateOf"] = orgCall(nil)
		funcs["inDepartment"] = orgCall(nil)
	}
	if d, ok := org.(DeptOrg); ok {
		funcs["deptUnder"] = orgCall(d.DeptUnder)
	} else {
		funcs["deptUnder"] = func(string, ...ref.Val) ref.Val { return types.NewErr("未提供部门关系查询") }
	}
	return cel.FunctionVars(vars, funcs)
}

func childTypeName(r *Record) string {
	if r.Name == "" {
		return "zeokeel.child"
	}
	return "zeokeel.child." + r.Name
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func dropNil(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if v != nil {
			out[k] = v
		}
	}
	return out
}

// toNative 把 CEL 值转换为 Go 值。
func toNative(v ref.Val) (any, error) {
	switch x := v.(type) {
	case types.Bool:
		return bool(x), nil
	case types.Int:
		return int64(x), nil
	case types.Uint:
		return uint64(x), nil
	case types.Double:
		return float64(x), nil
	case types.String:
		return string(x), nil
	case types.Bytes:
		return []byte(x), nil
	case types.Timestamp:
		return x.Time, nil
	case types.Duration:
		return x.Duration, nil
	case types.Null:
		return nil, nil
	case *types.Optional:
		if !x.HasValue() {
			return nil, nil
		}
		return toNative(x.GetValue())
	case *objVal:
		return x.m, nil
	}
	if l, ok := v.(traits.Lister); ok {
		n := int(l.Size().(types.Int))
		out := make([]any, n)
		for i := 0; i < n; i++ {
			e, err := toNative(l.Get(types.Int(i)))
			if err != nil {
				return nil, err
			}
			out[i] = e
		}
		return out, nil
	}
	if m, ok := v.(traits.Mapper); ok {
		out := map[string]any{}
		it := m.Iterator()
		for it.HasNext() == types.True {
			k := it.Next()
			ks, ok := k.(types.String)
			if !ok {
				return nil, errors.New("map 的键不是字符串")
			}
			e, err := toNative(m.Get(k))
			if err != nil {
				return nil, err
			}
			out[string(ks)] = e
		}
		return out, nil
	}
	if t, ok := v.(ref.Type); ok {
		return t.TypeName(), nil
	}
	return v.Value(), nil
}

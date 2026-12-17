package expr

import (
	"context"
	"sync/atomic"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"

	"github.com/zeokeel/zeokeel/internal/expr/worktime"
)

// Calendars 提供平台工作日历（ADR-090），供工作日函数在内存中求值。
// 由 cmd/zeokeel 用平台日历缓存实现并注入（规格 3.3 expr → platform）。
type Calendars interface {
	// Calendar 返回指定名称的日历；不存在时返回错误。
	Calendar(ctx context.Context, name string) (*worktime.Calendar, error)
}

// DefaultCalendar 是省略日历名且应用未声明 calendar 时使用的日历名。
const DefaultCalendar = "default"

// ServerOnlyFunctions 是只在服务端求值的函数（ADR-090）：前端 cel 包只声明不实现，
// 引用它们的规则界面不求值；不能翻译为 SQL（不能用于行级条件）。须与 web/packages/cel/src/serveronly.ts 一致。
var ServerOnlyFunctions = []string{"isWorkday", "workdaysBetween", "addWorkdays", "addWorkHours", "workHoursBetween"}

// calendarHolder 保存可在装配完成后设置的日历来源。
type calendarHolder struct{ v atomic.Value }

type calendarsBox struct{ c Calendars }

func (h *calendarHolder) get() Calendars {
	if b, ok := h.v.Load().(calendarsBox); ok {
		return b.c
	}
	return nil
}

// SetCalendars 设置工作日历来源（启动装配时调用；可并发安全地替换）。
func (e *Engine) SetCalendars(c Calendars) { e.cals.v.Store(calendarsBox{c}) }

// calendarLibrary 声明工作日函数；实现为延迟绑定，求值时按 Activation 取日历。
func calendarLibrary() []cel.EnvOption {
	ts, str, dur, i := cel.TimestampType, cel.StringType, cel.DurationType, cel.IntType
	decl := func(name string, ret *cel.Type, args ...*cel.Type) cel.EnvOption {
		withCal := append(append([]*cel.Type{}, args...), str)
		return cel.Function(name,
			cel.Overload(name+"_"+typeSuffix(args), args, ret, cel.LateFunctionBinding()),
			cel.Overload(name+"_"+typeSuffix(withCal), withCal, ret, cel.LateFunctionBinding()))
	}
	return []cel.EnvOption{
		decl("isWorkday", cel.BoolType, ts),
		decl("workdaysBetween", i, ts, ts),
		decl("addWorkdays", ts, ts, i),
		decl("addWorkHours", ts, ts, dur),
		decl("workHoursBetween", dur, ts, ts),
	}
}

func typeSuffix(ts []*cel.Type) string {
	s := ""
	for k, t := range ts {
		if k > 0 {
			s += "_"
		}
		s += t.String()
	}
	return s
}

// calendarFuncs 返回工作日函数的延迟绑定实现。
func calendarFuncs(ctx context.Context, cals Calendars, defName string) map[string]cel.LateBoundFunction {
	if defName == "" {
		defName = DefaultCalendar
	}
	// resolve 取第 n 个参数之后的日历名参数（没有时用默认日历）。
	resolve := func(args []ref.Val, n int) (*worktime.Calendar, ref.Val) {
		if cals == nil {
			return nil, types.NewErr("未提供工作日历")
		}
		name := defName
		if len(args) > n {
			name = string(args[n].(types.String))
		}
		c, err := cals.Calendar(ctx, name)
		if err != nil {
			return nil, types.NewErr("工作日历 %s：%s", name, err.Error())
		}
		return c, nil
	}
	tsArg := func(v ref.Val) time.Time { return v.(types.Timestamp).Time }
	wrapErr := func(fn string, err error) ref.Val { return types.NewErr("%s：%s", fn, err.Error()) }
	return map[string]cel.LateBoundFunction{
		"isWorkday": func(_ string, args ...ref.Val) ref.Val {
			c, e := resolve(args, 1)
			if e != nil {
				return e
			}
			return types.Bool(c.IsWorkday(tsArg(args[0])))
		},
		"workdaysBetween": func(_ string, args ...ref.Val) ref.Val {
			c, e := resolve(args, 2)
			if e != nil {
				return e
			}
			n, err := c.WorkdaysBetween(tsArg(args[0]), tsArg(args[1]))
			if err != nil {
				return wrapErr("workdaysBetween", err)
			}
			return types.Int(n)
		},
		"addWorkdays": func(_ string, args ...ref.Val) ref.Val {
			c, e := resolve(args, 2)
			if e != nil {
				return e
			}
			n := int64(args[1].(types.Int))
			if n > 10*366 || n < -10*366 {
				return wrapErr("addWorkdays", worktime.ErrRange)
			}
			t, err := c.AddWorkdays(tsArg(args[0]), int(n))
			if err != nil {
				return wrapErr("addWorkdays", err)
			}
			return types.Timestamp{Time: t}
		},
		"addWorkHours": func(_ string, args ...ref.Val) ref.Val {
			c, e := resolve(args, 2)
			if e != nil {
				return e
			}
			t, err := c.AddWorkDuration(tsArg(args[0]), args[1].(types.Duration).Duration)
			if err != nil {
				return wrapErr("addWorkHours", err)
			}
			return types.Timestamp{Time: t}
		},
		"workHoursBetween": func(_ string, args ...ref.Val) ref.Val {
			c, e := resolve(args, 2)
			if e != nil {
				return e
			}
			d, err := c.WorkDurationBetween(tsArg(args[0]), tsArg(args[1]))
			if err != nil {
				return wrapErr("workHoursBetween", err)
			}
			return types.Duration{Duration: d}
		},
	}
}

// UsesServerOnlyFunction 按词法报告表达式是否调用只在服务端求值的函数（跳过字符串字面量与字段选择）。
func UsesServerOnlyFunction(src string) bool {
	return lexIdent(src, func(id string) bool {
		for _, f := range ServerOnlyFunctions {
			if f == id {
				return true
			}
		}
		return false
	})
}

// lexIdent 对 src 中不是字段选择（前面不是 "."）的标识符调用 hit，命中即返回 true。
func lexIdent(src string, hit func(string) bool) bool {
	prevDot := false
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '"' || c == '\'':
			q := c
			j := i + 1
			for j < len(src) && src[j] != q {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			i = j + 1
			prevDot = false
		case c == '.':
			prevDot = true
			i++
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			j := i + 1
			for j < len(src) && (src[j] == '_' || (src[j] >= 'a' && src[j] <= 'z') || (src[j] >= 'A' && src[j] <= 'Z') || (src[j] >= '0' && src[j] <= '9')) {
				j++
			}
			if !prevDot && hit(src[i:j]) {
				return true
			}
			prevDot = false
			i = j
		default:
			prevDot = false
			i++
		}
	}
	return false
}

// calendars 返回当前的日历来源；e 为 nil 时返回 nil。
// CalendarSource 返回注入的日历来源（流程的 SLA 计时使用）；未注入时为 nil。
func (e *Engine) CalendarSource() Calendars { return e.calendars() }

func (e *Engine) calendars() Calendars {
	if e == nil {
		return nil
	}
	return e.cals.get()
}

type defaultCalendarKey struct{}

// WithDefaultCalendar 在上下文中记下应用的默认日历（Application.spec.calendar）：Activation.Calendar 为空时
// 工作日函数省略日历参数时使用它（data 的写入管道在入口设置一次，不必修改每个求值点）。name 为空时不设置。
func WithDefaultCalendar(ctx context.Context, name string) context.Context {
	if name == "" {
		return ctx
	}
	return context.WithValue(ctx, defaultCalendarKey{}, name)
}

// CalendarFromContext 返回 WithDefaultCalendar 设置的日历名；没有时为空串。
func CalendarFromContext(ctx context.Context) string {
	s, _ := ctx.Value(defaultCalendarKey{}).(string)
	return s
}

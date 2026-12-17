package expr

import (
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
)

// library 返回平台函数库（第 5.15.2 节）。依赖求值上下文的函数（today、isSubordinateOf、
// inDepartment、deptUnder）使用延迟绑定，在求值时由 Activation 提供实现。
func library(loc *time.Location) []cel.EnvOption {
	return append(calendarLibrary(), []cel.EnvOption{
		cel.Function("today",
			cel.Overload("today", nil, cel.TimestampType, cel.LateFunctionBinding())),
		cel.Function("daysBetween",
			cel.Overload("daysBetween_timestamp_timestamp", []*cel.Type{cel.TimestampType, cel.TimestampType}, cel.IntType,
				cel.BinaryBinding(func(a, b ref.Val) ref.Val {
					return types.Int(daysBetween(a.Value().(time.Time), b.Value().(time.Time), loc))
				}))),
		cel.Function("addDays",
			cel.Overload("addDays_timestamp_int", []*cel.Type{cel.TimestampType, cel.IntType}, cel.TimestampType,
				cel.BinaryBinding(func(t, n ref.Val) ref.Val {
					d := int64(n.(types.Int))
					if d > 1e6 || d < -1e6 {
						return types.NewErr("addDays：天数超出范围")
					}
					return types.Timestamp{Time: addDays(t.Value().(time.Time), int(d), loc)}
				}))),
		cel.Function("round",
			cel.Overload("round_double_int", []*cel.Type{cel.DoubleType, cel.IntType}, cel.DoubleType,
				cel.BinaryBinding(func(x, n ref.Val) ref.Val {
					r, err := roundHalfEven(float64(x.(types.Double)), int64(n.(types.Int)))
					if err != nil {
						return types.NewErr("%s", err.Error())
					}
					return types.Double(r)
				}))),
		cel.Function("hasRole",
			cel.MemberOverload("user_hasRole_string", []*cel.Type{types.NewObjectType(userTypeName), cel.StringType}, cel.BoolType,
				cel.BinaryBinding(func(u, name ref.Val) ref.Val {
					m, _ := u.Value().(map[string]any)
					roles, _ := m["roles"].([]string)
					for _, r := range roles {
						if r == string(name.(types.String)) {
							return types.True
						}
					}
					return types.False
				}))),
		// distinct(list) list：去重并保持首次出现的顺序（ADR-062；cel-js 端同名实现）。
		cel.Function("distinct",
			cel.Overload("distinct_list", []*cel.Type{cel.ListType(cel.TypeParamType("T"))}, cel.ListType(cel.TypeParamType("T")),
				cel.UnaryBinding(distinct))),
		cel.Function("isSubordinateOf",
			cel.Overload("isSubordinateOf_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.BoolType,
				cel.LateFunctionBinding())),
		cel.Function("inDepartment",
			cel.Overload("inDepartment_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.BoolType,
				cel.LateFunctionBinding())),
		// deptUnder(dept, ancestor)：dept 是 ancestor 本身或其下级部门（ADR-077）。
		cel.Function("deptUnder",
			cel.Overload("deptUnder_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.BoolType,
				cel.LateFunctionBinding())),
	}...)
}

// distinct 返回去重后的列表（按 CEL 相等判断，保持首次出现的顺序）。
func distinct(v ref.Val) ref.Val {
	l, ok := v.(traits.Lister)
	if !ok {
		return types.NewErr("distinct：参数不是列表")
	}
	n := int(l.Size().(types.Int))
	out := make([]ref.Val, 0, n)
	for i := 0; i < n; i++ {
		e := l.Get(types.Int(i))
		dup := false
		for _, x := range out {
			if x.Equal(e) == types.True {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, e)
		}
	}
	return types.NewRefValList(types.DefaultTypeAdapter, out)
}

// startOfDay 返回 t 在 loc 中当日 00:00。
func startOfDay(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// daysBetween 返回 b 与 a 在应用时区中的日历日之差（b − a）。
func daysBetween(a, b time.Time, loc *time.Location) int64 {
	ya, ma, da := a.In(loc).Date()
	yb, mb, db := b.In(loc).Date()
	ua := time.Date(ya, ma, da, 0, 0, 0, 0, time.UTC)
	ub := time.Date(yb, mb, db, 0, 0, 0, 0, time.UTC)
	return int64(ub.Sub(ua).Hours() / 24)
}

// addDays 在应用时区中给 t 加 n 个日历日（保持当地钟点）。
func addDays(t time.Time, n int, loc *time.Location) time.Time {
	return t.In(loc).AddDate(0, 0, n)
}

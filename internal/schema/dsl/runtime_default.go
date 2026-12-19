package dsl

import "strings"

// runtimeDefaults 是运行时默认值及其允许的逻辑类型（第 6.3 节：不生成 DB DEFAULT，由写入管道第 7 步填充；
// 特殊值见第 7.2 节：$me 当前用户、$my_department 主部门、$today 应用时区的今天、$now 当前时间）。
// bounded: 只读常量表，初始化后不再写入。
var runtimeDefaults = map[string]LogicalType{
	"$me":            TypeUser,
	"$my_department": TypeDepartment,
	"$today":         TypeDate,
	"$now":           TypeDatetime,
}

// IsRuntimeDefault 报告 v 是否是运行时默认值的写法（以 "$" 开头的字符串）。
func IsRuntimeDefault(v any) bool {
	s, ok := v.(string)
	return ok && strings.HasPrefix(s, "$")
}

// RuntimeDefaultType 返回运行时默认值适用的逻辑类型；未知的运行时默认值返回 ok = false。
func RuntimeDefaultType(v string) (LogicalType, bool) {
	t, ok := runtimeDefaults[v]
	return t, ok
}

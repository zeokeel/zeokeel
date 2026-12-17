// Package jsonfmt（第 6 层）：平台统一的 JSON Schema 编译器配置（规格第 5.5.2、5.5.4 节）。
//
// format 一律作断言；"time" 的语义为平台约定的 HH:MM:SS（不带时区与小数秒），
// 覆盖 JSON Schema 默认的 RFC 3339 full-time。前端 ajv 使用相同的定义。
package jsonfmt

import (
	"regexp"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

var timeRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]$`)

// TimeFormat 是平台的 time 格式。
var TimeFormat = &jsonschema.Format{
	Name: "time",
	Validate: func(v any) error {
		s, ok := v.(string)
		if !ok {
			return nil // 非字符串由 type 关键字处理
		}
		if !timeRe.MatchString(s) {
			return errTime
		}
		return nil
	},
}

type timeError struct{}

func (timeError) Error() string { return "时间格式应为 HH:MM:SS" }

var errTime = timeError{}

// Configure 为编译器开启 format 断言并注册平台格式。
func Configure(c *jsonschema.Compiler) {
	c.AssertFormat()
	c.RegisterFormat(TimeFormat)
}

// NewCompiler 返回已配置的编译器（Draft 2020-12）。
func NewCompiler() *jsonschema.Compiler {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	Configure(c)
	return c
}

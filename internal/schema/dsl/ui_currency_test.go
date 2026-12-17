package dsl

import (
	"strings"
	"testing"
)

// 金额字段的币种 x-zeokeel-ui.currency（第 5.5.3 节、ADR-128）：ISO 4217 三位大写代码，只用于 money。
func TestUICurrency(t *testing.T) {
	ok := []string{
		`{type: string, title: x, x-zeokeel-type: money, x-zeokeel-ui: {currency: USD}}`,
		`{type: string, title: x, x-zeokeel-type: money}`,
	}
	for _, def := range ok {
		r := validate(t, withField(def), Options{})
		for _, dg := range r.Diagnostics {
			if dg.Severity == SeverityError && len(dg.Path) >= len(wonPath) && dg.Path[:len(wonPath)] == wonPath && !strings.Contains(dg.Message, "尚未支持") {
				t.Errorf("%s: 意外错误 %+v", def, dg)
			}
		}
	}
	bad := []struct{ def, path, msg string }{
		{`{type: string, title: x, x-zeokeel-type: money, x-zeokeel-ui: {currency: usd}}`, wonPath + "/x-zeokeel-ui/currency", "ISO 4217"},
		{`{type: string, title: x, x-zeokeel-type: money, x-zeokeel-ui: {currency: RMB1}}`, wonPath + "/x-zeokeel-ui/currency", "ISO 4217"},
		{`{type: string, title: x, x-zeokeel-type: decimal, x-zeokeel-ui: {currency: CNY}}`, wonPath + "/x-zeokeel-ui/currency", "money"},
	}
	for _, c := range bad {
		r := validate(t, withField(c.def), Options{})
		expectDiag(t, r, 3, CodeFieldType, c.path, c.msg)
	}
}

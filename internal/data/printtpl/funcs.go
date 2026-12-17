package printtpl

import (
	"fmt"
	"html/template"
	"maps"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"time"
)

// newFuncs 返回模板函数表（ADR-087）。依赖 Options 的函数（日期时区、枚举标题、链接）在这里闭包绑定。
func newFuncs(o Options) template.FuncMap {
	loc := o.TimeZone
	if loc == nil {
		loc = time.UTC
	}
	base := strings.TrimRight(o.BaseURL, "/")
	return template.FuncMap{
		"date":     func(v any, layout ...string) string { return formatTime(v, loc, "2006-01-02", layout) },
		"datetime": func(v any, layout ...string) string { return formatTime(v, loc, "2006-01-02 15:04", layout) },
		"money":    money,
		"number":   number,
		"percent":  percent,
		"rmb":      rmb,
		"label": func(field string, v any) string {
			if isEmptyValue(v) {
				return ""
			}
			s := fmt.Sprint(v)
			if t, ok := o.Labels[field][s]; ok {
				return t
			}
			return s
		},
		"seq":     seq,
		"sum":     sum,
		"default": func(def, v any) any { return dflt(def, v) },
		"link": func(v any) string {
			id := ""
			switch x := v.(type) {
			case string:
				id = x
			case map[string]any:
				id = fmt.Sprint(valueOrEmpty(x["id"]))
			}
			return base + "/a/" + o.App + "/objects/" + o.Object + "/" + id
		},
		"barcode":   barcode,
		"qrcode":    qrcode,
		"pagebreak": func() template.HTML { return pageBreak },
	}
}

const pageBreak template.HTML = `<div class="zk-pagebreak"></div>`

// formatTime 格式化日期或时间：纯日期字符串不换算时区；带时区的时间换算到应用时区。无法解析时原样返回。
func formatTime(v any, loc *time.Location, def string, layout []string) string {
	l := def
	if len(layout) > 0 && layout[0] != "" {
		l = layout[0]
	}
	if isEmptyValue(v) {
		return ""
	}
	switch x := v.(type) {
	case time.Time:
		if x.IsZero() {
			return ""
		}
		return x.In(loc).Format(l)
	case string:
		if x == "" {
			return ""
		}
		if t, err := time.Parse("2006-01-02", x); err == nil {
			return t.Format(l)
		}
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return t.In(loc).Format(l)
		}
		return x
	default:
		return fmt.Sprint(x)
	}
}

// money 金额：千分位、两位小数（四舍五入）。空值返回空串。
func money(v any) string {
	r, _, ok := toRat(v)
	if !ok {
		if s, isStr := v.(string); isStr {
			return s
		}
		return ""
	}
	return group(fixed(r, 2))
}

// number 数值：千分位；给出小数位时固定位数，否则保留原有精度并去掉末尾的 0。
func number(v any, digits ...int) string {
	r, scale, ok := toRat(v)
	if !ok {
		if s, isStr := v.(string); isStr {
			return s
		}
		return ""
	}
	if len(digits) > 0 {
		return group(fixed(r, digits[0]))
	}
	return group(trimZeros(fixed(r, scale)))
}

// percent 百分比：值为比例（0.156 → 15.6%）；给出小数位时固定位数。
func percent(v any, digits ...int) string {
	r, scale, ok := toRat(v)
	if !ok {
		return ""
	}
	p := new(big.Rat).Mul(r, big.NewRat(100, 1))
	if len(digits) > 0 {
		return fixed(p, digits[0]) + "%"
	}
	return trimZeros(fixed(p, max(scale-2, 0))) + "%"
}

// seq 序号：range 的下标从 0 开始，序号从 1 开始。
func seq(i int) int { return i + 1 }

// sum 对明细切片的某个字段求和（精确十进制），小数位取各值中最多的那个。
func sum(items any, field string) string {
	total := new(big.Rat)
	scale := 0
	rv := reflect.ValueOf(items)
	if rv.Kind() == reflect.Slice {
		for i := 0; i < rv.Len(); i++ {
			var m map[string]any
			switch x := rv.Index(i).Interface().(type) {
			case map[string]any:
				m = x
			}
			if r, s, ok := toRat(m[field]); ok {
				total.Add(total, r)
				scale = max(scale, s)
			}
		}
	}
	return fixed(total, scale)
}

// dflt：值为空（nil、空串、空切片 / map、false 以外的零值不算空）时返回 def。
func dflt(def, v any) any {
	if isEmptyValue(v) {
		return def
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.String, reflect.Slice, reflect.Map:
		if rv.Len() == 0 {
			return def
		}
	}
	return v
}

// FuncNames 返回模板函数名（排序），供 DSL 校验核对。
func FuncNames() []string {
	return slices.Sorted(maps.Keys(newFuncs(Options{})))
}

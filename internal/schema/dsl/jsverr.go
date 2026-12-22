package dsl

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	jsv "github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// leafErrors 展开 jsonschema 的错误树，返回叶子错误（去重）。
func leafErrors(err error) []*jsv.ValidationError {
	var ve *jsv.ValidationError
	if !errors.As(err, &ve) {
		var se *jsv.SchemaValidationError
		if errors.As(err, &se) {
			return leafErrors(se.Err)
		}
		return nil
	}
	var out []*jsv.ValidationError
	seen := map[string]bool{}
	var walk func(e *jsv.ValidationError)
	walk = func(e *jsv.ValidationError) {
		switch e.ErrorKind.(type) {
		case *kind.OneOf, *kind.AnyOf:
			// 多个分支都不匹配时，取错误位置最深的分支（最可能是作者想写的写法）；无法区分时报告整体。
			if best := deepestBranch(e.Causes); best != nil {
				walk(best)
				return
			}
			e = &jsv.ValidationError{InstanceLocation: e.InstanceLocation, ErrorKind: e.ErrorKind}
		}
		if len(e.Causes) == 0 {
			k := pointerOf(e.InstanceLocation) + "|" + translate(e)
			if !seen[k] {
				seen[k] = true
				out = append(out, e)
			}
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	return out
}

func maxDepth(e *jsv.ValidationError) int {
	d := len(e.InstanceLocation)
	for _, c := range e.Causes {
		if cd := maxDepth(c); cd > d {
			d = cd
		}
	}
	return d
}

func deepestBranch(causes []*jsv.ValidationError) *jsv.ValidationError {
	var best *jsv.ValidationError
	bestD, tie := -1, false
	for _, c := range causes {
		switch d := maxDepth(c); {
		case d > bestD:
			best, bestD, tie = c, d, false
		case d == bestD:
			tie = true
		}
	}
	if tie {
		return nil
	}
	return best
}

func pointerOf(loc []string) string {
	var b strings.Builder
	for _, s := range loc {
		b.WriteByte('/')
		b.WriteString(escapePtr(s))
	}
	return b.String()
}

var enPrinter = message.NewPrinter(language.English)

func rat(r *big.Rat) string {
	if r == nil {
		return "?"
	}
	if r.IsInt() {
		return r.Num().String()
	}
	return r.FloatString(6)
}

func quoteList(xs []string) string {
	// 排序：jsonschema 给出的键来自 map 遍历，顺序不定；诊断必须确定（ADR-508）
	xs = slices.Sorted(slices.Values(xs))
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = fmt.Sprintf("%q", x)
	}
	return strings.Join(q, "、")
}

// bounded: 只读常量表，初始化后不再写入。
var typeNames = map[string]string{"string": "字符串", "number": "数字", "integer": "整数", "boolean": "布尔值",
	"array": "数组", "object": "映射", "null": "null"}

func typeName(t string) string {
	if n, ok := typeNames[t]; ok {
		return n
	}
	return t
}

// translate 把 jsonschema 的错误转换为中文消息。
func translate(e *jsv.ValidationError) string {
	switch k := e.ErrorKind.(type) {
	case *kind.Required:
		return "缺少必需的键 " + quoteList(k.Missing)
	case *kind.AdditionalProperties:
		return "不允许的键 " + quoteList(k.Properties)
	case *kind.Type:
		want := make([]string, len(k.Want))
		for i, w := range k.Want {
			want[i] = typeName(w)
		}
		return fmt.Sprintf("类型错误：应为%s，实际为%s", strings.Join(want, "或"), typeName(k.Got))
	case *kind.Enum:
		want := make([]string, len(k.Want))
		for i, w := range k.Want {
			want[i] = fmt.Sprint(w)
		}
		return fmt.Sprintf("取值 %v 不在允许范围内，可选：%s", k.Got, strings.Join(want, "、"))
	case *kind.Const:
		return fmt.Sprintf("取值应为 %v", k.Want)
	case *kind.MinLength:
		return fmt.Sprintf("长度 %d 小于最小长度 %d", k.Got, k.Want)
	case *kind.MaxLength:
		return fmt.Sprintf("长度 %d 超过最大长度 %d", k.Got, k.Want)
	case *kind.Pattern:
		return fmt.Sprintf("%q 不匹配模式 %s", k.Got, k.Want)
	case *kind.Minimum:
		return fmt.Sprintf("%s 小于最小值 %s", rat(k.Got), rat(k.Want))
	case *kind.Maximum:
		return fmt.Sprintf("%s 大于最大值 %s", rat(k.Got), rat(k.Want))
	case *kind.ExclusiveMinimum:
		return fmt.Sprintf("%s 应大于 %s", rat(k.Got), rat(k.Want))
	case *kind.ExclusiveMaximum:
		return fmt.Sprintf("%s 应小于 %s", rat(k.Got), rat(k.Want))
	case *kind.MultipleOf:
		return fmt.Sprintf("%s 不是 %s 的倍数", rat(k.Got), rat(k.Want))
	case *kind.MinItems:
		return fmt.Sprintf("至少需要 %d 项，实际 %d 项", k.Want, k.Got)
	case *kind.MaxItems:
		return fmt.Sprintf("最多 %d 项，实际 %d 项", k.Want, k.Got)
	case *kind.MinProperties:
		return fmt.Sprintf("至少需要 %d 个键，实际 %d 个", k.Want, k.Got)
	case *kind.MaxProperties:
		return fmt.Sprintf("最多 %d 个键，实际 %d 个", k.Want, k.Got)
	case *kind.UniqueItems:
		return fmt.Sprintf("第 %d 项与第 %d 项重复", k.Duplicates[0], k.Duplicates[1])
	case *kind.Format:
		return fmt.Sprintf("%v 不是合法的 %s 格式", k.Got, k.Want)
	case *kind.FalseSchema:
		return "此处不允许出现该值"
	case *kind.OneOf:
		if k.Subschemas == nil {
			return "不符合任何一种允许的写法"
		}
		return "同时符合多种写法，存在歧义"
	}
	return e.ErrorKind.LocalizedString(enPrinter)
}

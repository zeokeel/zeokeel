package uimanifest

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// serverOnlyVars 是只在服务端可用的 CEL 变量（第 5.15.1 节，ADR-062）：界面拿不到关联记录、父记录与明细列表。
// bounded: 只读常量表，初始化后不再写入。
var serverOnlyVars = map[string]bool{"ref": true, "parent": true, "children": true}

// ServerOnlyExpr 报告 CEL 表达式是否引用 ref / parent / children（作为变量，而不是字段名或字符串内容），
// 或调用只在服务端求值的工作日函数（ADR-090）。
// 只做词法判断：跳过字符串字面量，标识符前（忽略空白）是 "." 时为字段选择而非变量。
func ServerOnlyExpr(src string) bool {
	if expr.UsesServerOnlyFunction(src) {
		return true
	}
	prevDot := false
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '"' || c == '\'':
			i = skipString(src, i)
			prevDot = false
		case c == '.':
			prevDot = true
			i++
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case isIdentStart(c):
			j := i + 1
			for j < len(src) && (isIdentStart(src[j]) || (src[j] >= '0' && src[j] <= '9')) {
				j++
			}
			if !prevDot && serverOnlyVars[src[i:j]] {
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

func isIdentStart(c byte) bool { return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// skipString 返回从 src[i]（引号）开始的字符串字面量之后的位置；支持三引号与反斜杠转义。
func skipString(src string, i int) int {
	q := src[i]
	if i+2 < len(src) && src[i+1] == q && src[i+2] == q {
		end := string([]byte{q, q, q})
		for j := i + 3; j+2 < len(src)+0; j++ {
			if src[j] == '\\' {
				j++
				continue
			}
			if src[j:j+3] == end {
				return j + 3
			}
		}
		return len(src)
	}
	for j := i + 1; j < len(src); j++ {
		switch src[j] {
		case '\\':
			j++
		case q:
			return j + 1
		}
	}
	return len(src)
}

// ruleOut 是下发给界面的规则：serverOnly 的规则界面不求值（第 12.3.3 节）。
type ruleOut struct {
	dsl.ValidationRule
	ServerOnly bool `json:"serverOnly,omitempty"`
}

// rulesJSON 编码规则并标注 serverOnly；没有规则时返回 nil。
func rulesJSON(rules []dsl.ValidationRule) (json.RawMessage, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	out := make([]ruleOut, len(rules))
	for i, r := range rules {
		out[i] = ruleOut{ValidationRule: r, ServerOnly: ServerOnlyExpr(r.Rule) || (r.MessageExpression != "" && ServerOnlyExpr(r.MessageExpression))}
	}
	return json.Marshal(out)
}

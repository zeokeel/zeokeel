package dsl

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// 结构化诊断的候选与建议（ADR-510）。

const (
	maxAllowed   = 50  // Allowed 最多列出的候选数
	maxActualLen = 200 // Actual 超过此长度时省略
)

// 引用错误的消息格式；refErr 按格式识别引用种类并补充候选。
const (
	fmtNoField  = "对象 %s 没有字段 %q"
	fmtNoRole   = "角色 %q 不存在"
	fmtNoObject = "对象 %q 不存在"
)

// actualJSON 返回标量或较短值的 JSON；nil 或过长时返回空串。
func actualJSON(x any) string {
	if x == nil {
		return ""
	}
	b, err := json.Marshal(x)
	if err != nil || len(b) > maxActualLen {
		return ""
	}
	return string(b)
}

// attachCandidates 给刚追加的引用错误补充规则、候选、建议与修复操作。
func (v *validator) attachCandidates(format string, args []any) {
	if len(v.ds) == 0 || v.app == nil {
		return
	}
	var rule, got string
	var cands []string
	switch format {
	case fmtNoField:
		on, _ := args[0].(string)
		got, _ = args[1].(string)
		rule = "ref.field"
		if o := v.app.Object(on); o != nil && o.Spec.Schema != nil {
			cands = append(cands, o.Spec.Schema.Properties.Names()...)
		}
		for _, c := range naming.SystemColumns {
			if c != "_calc_rev" && !strings.HasPrefix(c, "deleted_") {
				cands = append(cands, c)
			}
		}
	case fmtNoRole:
		got, _ = args[0].(string)
		rule = "ref.role"
		v.allOf("names", KindRole)
		cands = []string{naming.ReservedRoleName}
		for _, r := range v.app.Roles {
			cands = append(cands, r.Metadata.Name)
		}
	case fmtNoObject:
		got, _ = args[0].(string)
		rule = "ref.object"
		v.allOf("names", KindObject)
		for _, o := range v.app.Objects {
			cands = append(cands, o.Metadata.Name)
		}
	default:
		return
	}
	d := &v.ds[len(v.ds)-1]
	d.Rule = rule
	if len(cands) > maxAllowed {
		d.Allowed = cands[:maxAllowed]
	} else {
		d.Allowed = cands
	}
	if s := closest(got, cands); s != "" {
		d.Suggestion = s
		// 只有出错位置的当前值正是这个名字时才给替换操作（有的位置是对象而不是字符串）。
		if d.Actual == actualJSON(got) {
			d.Fix = []FixOp{{Op: "replace", Path: d.Path, Value: s}}
		}
	}
}

// closest 返回与 got 编辑距离足够小的唯一最近候选；没有或并列时返回空串。
func closest(got string, cands []string) string {
	if got == "" {
		return ""
	}
	n := utf8.RuneCountInString(got)
	limit := max(1, n/3)
	best, bestD, tie := "", limit+1, false
	for _, c := range cands {
		if c == got {
			continue
		}
		dist := editDistance(strings.ToLower(got), strings.ToLower(c))
		switch {
		case dist < bestD:
			best, bestD, tie = c, dist, false
		case dist == bestD && c != best:
			tie = true
		}
	}
	if tie || bestD > limit {
		return ""
	}
	return best
}

// editDistance 是 Damerau–Levenshtein（相邻换位算一次）的最优串对齐距离。
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	if len(x) == 0 {
		return len(y)
	}
	if len(y) == 0 {
		return len(x)
	}
	// 用两个滚动行保存 i-1 / i-2 行（j=1..len(y)，不保存 j=0 列，避免 +1 分配在极大输入下溢出）。
	prev := make([]int, len(y))
	for j := range prev {
		prev[j] = j + 1
	}
	var prev2 []int
	for i := 1; i <= len(x); i++ {
		cur := make([]int, len(y))
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			sub := (i - 1) + cost
			if j == 1 {
				sub = (i - 1) + cost
			} else {
				sub = prev[j-2] + cost
			}
			ins := i + 1
			if j > 1 {
				ins = cur[j-2] + 1
			}
			best := min(sub, prev[j-1]+1, ins)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				trans := (i - 2) + 1
				if j > 2 {
					trans = prev2[j-3] + 1
				}
				best = min(best, trans)
			}
			cur[j-1] = best
		}
		prev2, prev = prev, cur
	}
	return prev[len(y)-1]
}

package sample

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 模板常见的 CEL 规则写法（第 14.8.2 节）：用 matches() 约束字符集；数值不超过两个日期之间的天数。
var (
	matchesRe = regexp.MustCompile(`^self(?:\.([a-z][a-z0-9_]*))?\.matches\(\s*(r?'(?:[^'\\]|\\.)*'|r?"(?:[^"\\]|\\.)*")\s*\)$`)
	spanRe    = regexp.MustCompile(`^self\.([a-z][a-z0-9_]*)\s*(<=|<)\s*(?:double\(\s*)?daysBetween\(\s*self\.([a-z][a-z0-9_]*)\s*,\s*self\.([a-z][a-z0-9_]*)\s*\)\s*(?:\*\s*(\d+)\s*)?(?:([+-])\s*(\d+)\s*)?\)?$`)
)

// topLevelAnd 去掉 "!has(self.x) ||" 守卫与外层括号后，按不在括号与字符串内的 && 拆分；仍含顶层 || 或 oldSelf 时返回 nil。
func topLevelAnd(rule string) []string {
	r := trimParens(strings.TrimSpace(hasGuardRe.ReplaceAllString(rule, "")))
	if strings.Contains(r, "oldSelf") {
		return nil
	}
	var parts []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(r); i++ {
		ch := r[i]
		switch {
		case quote != 0:
			if ch == '\\' {
				i++
			} else if ch == quote {
				quote = 0
			}
		case ch == '\'' || ch == '"':
			quote = ch
		case ch == '(':
			depth++
		case ch == ')':
			depth--
		case depth == 0 && i+1 < len(r) && r[i:i+2] == "||":
			return nil
		case depth == 0 && i+1 < len(r) && r[i:i+2] == "&&":
			parts = append(parts, r[start:i])
			start = i + 2
			i++
		}
	}
	parts = append(parts, r[start:])
	for i, p := range parts {
		parts[i] = trimParens(strings.TrimSpace(p))
	}
	return parts
}

// trimParens 去掉包住整个表达式的括号。
func trimParens(s string) string {
	for strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		depth := 0
		whole := true
		for i := 0; i < len(s)-1; i++ {
			switch s[i] {
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth == 0 {
				whole = false
				break
			}
		}
		if !whole {
			return s
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

// celString 解析 CEL 字符串字面量（单 / 双引号，r 前缀为原始字符串）。
func celString(lit string) string {
	raw := strings.HasPrefix(lit, "r")
	lit = strings.TrimPrefix(lit, "r")
	body := lit[1 : len(lit)-1]
	if raw {
		return body
	}
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] == '\\' && i+1 < len(body) {
			switch body[i+1] {
			case '\\', '\'', '"':
				b.WriteByte(body[i+1])
				i++
				continue
			}
		}
		b.WriteByte(body[i])
	}
	return b.String()
}

// rulePatterns 从字段级 "self.matches('re')" 与对象级 "self.<字段>.matches('re')" 提取模式（字段没有 pattern 时）。
// CEL 的 matches 是 RE2 部分匹配，与 JSON Schema pattern 语义相同，可直接交给 jsonfmt.PatternString。
func rulePatterns(o *model.Object, cons map[string]constraint) {
	set := func(field, lit string) {
		c := cons[field]
		if c.Pattern == "" {
			c.Pattern = celString(lit)
			cons[field] = c
		}
	}
	for _, f := range o.Fields {
		for _, v := range f.Validations {
			if v.When == "update" {
				continue
			}
			for _, part := range topLevelAnd(v.Rule) {
				if m := matchesRe.FindStringSubmatch(part); m != nil && m[1] == "" {
					set(f.Name, m[2])
				}
			}
		}
	}
	for _, v := range o.Validations {
		if v.When == "update" {
			continue
		}
		for _, part := range topLevelAnd(v.Rule) {
			if m := matchesRe.FindStringSubmatch(part); m != nil && m[1] != "" {
				set(m[1], m[2])
			}
		}
	}
}

var (
	fieldSizeRe  = regexp.MustCompile(`^\s*size\(\s*self\s*\)\s*(>=|>)\s*(\d+)\s*$`)
	objectSizeRe = regexp.MustCompile(`size\(\s*self\.([a-z][a-z0-9_]*)\s*\)\s*(>=|>)\s*(\d+)`)
)

// ruleSizes 从字段级 "size(self) >= N" 与对象级规则中的 "size(self.<字段>) >= N"（含条件分支中的，作为提示）提取
// 最小长度：文本字段为 MinLength，多值字段为 MinItems。
func ruleSizes(o *model.Object, cons map[string]constraint) {
	set := func(field, op, lit string) {
		f := o.Field(field)
		if f == nil {
			return
		}
		n, err := strconv.Atoi(lit)
		if err != nil {
			return
		}
		if op == ">" {
			n++
		}
		c := cons[field]
		switch f.Type {
		case model.TypeMultienum, model.TypeMultiuser, model.TypeMultiref:
			c.MinItems = max(c.MinItems, n)
		default:
			c.MinLength = max(c.MinLength, n)
		}
		cons[field] = c
	}
	for _, f := range o.Fields {
		for _, v := range f.Validations {
			if v.When == "update" {
				continue
			}
			for _, part := range topLevelAnd(v.Rule) {
				if m := fieldSizeRe.FindStringSubmatch(part); m != nil {
					set(f.Name, m[1], m[2])
				}
			}
		}
	}
	for _, v := range o.Validations {
		if v.When == "update" {
			continue
		}
		for _, m := range objectSizeRe.FindAllStringSubmatch(v.Rule, -1) {
			set(m[1], m[2], m[3])
		}
	}
}

// spanRule 是 "self.<field> <= daysBetween(self.<from>, self.<to>) * factor + offset" 一类规则（strict 为 <）。
type spanRule struct {
	field, from, to string
	offset, factor  int
	strict          bool
}

// spanRules 提取对象级规则中数值字段相对两个日期字段之差的上界。
func spanRules(o *model.Object) []spanRule {
	var out []spanRule
	for _, v := range o.Validations {
		if v.When == "update" {
			continue
		}
		for _, part := range topLevelAnd(v.Rule) {
			m := spanRe.FindStringSubmatch(part)
			if m == nil {
				continue
			}
			sr := spanRule{field: m[1], strict: m[2] == "<", from: m[3], to: m[4], factor: 1}
			if m[5] != "" {
				sr.factor, _ = strconv.Atoi(m[5])
			}
			if m[7] != "" {
				sr.offset, _ = strconv.Atoi(m[7])
				if m[6] == "-" {
					sr.offset = -sr.offset
				}
			}
			out = append(out, sr)
		}
	}
	return out
}

// day 把日期或日期时间字符串换算为应用时区中的日历日。
func (g *gen) day(v any) (time.Time, bool) {
	s, ok := v.(string)
	if !ok {
		return time.Time{}, false
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, g.loc()); err == nil {
		return t, true
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	t = t.In(g.loc())
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, g.loc()), true
}

// applySpans 按 spanRules 重新生成受日期差约束的数值字段（在日期排序之后执行）。
func (g *gen) applySpans(o *model.Object, fields []*model.Field, vals map[string]any, cons map[string]constraint) {
	rules := orderRules(o)
	for _, sr := range spanRules(o) {
		if _, ok := vals[sr.field]; !ok {
			continue
		}
		i := slices.IndexFunc(fields, func(f *model.Field) bool { return f.Name == sr.field })
		a, okA := g.day(vals[sr.from])
		b, okB := g.day(vals[sr.to])
		if i < 0 || !okA || !okB {
			continue
		}
		f := fields[i]
		if !isNumeric(f.Type) {
			continue
		}
		days := int(math.Round(b.Sub(a).Hours() / 24))
		limit := float64(days*sr.factor + sr.offset)
		c := g.orderBounds(rules, sr.field, vals, cons)
		if sr.strict {
			if c.ExMax == nil || limit < *c.ExMax {
				c.ExMax = &limit
			}
		} else if c.Max == nil || limit < *c.Max {
			c.Max = &limit
		}
		if v, ok := g.value(f, c, nil); ok {
			vals[sr.field] = v
		}
	}
}

// orderDates 让 "开始" 类日期不晚于其他日期，"结束 / 截止" 类日期不早于其他日期（规则无法解析时减少重试，第 6.20.5 节）；
// 调整后的取值违反字段相对今天的界限（DateMin / DateMax）时保持原值。参与字段间序关系（orderRules）的字段
// 已在生成时满足规则，不参与按字段名的启发式排序。
func (g *gen) orderDates(o *model.Object, rec map[string]any, cons map[string]constraint) {
	ruled := inOrderRules(orderRules(o))
	for _, t := range []model.LogicalType{model.TypeDate, model.TypeDatetime} {
		type item struct {
			name string
			rank int
		}
		var items []item
		var vals []string
		for _, f := range o.Fields {
			if f.Type != t || ruled[f.Name] {
				continue
			}
			s, ok := rec[f.Name].(string)
			if !ok {
				continue
			}
			items = append(items, item{f.Name, dateRank(f)})
			vals = append(vals, s)
		}
		if len(items) < 2 {
			continue
		}
		slices.SortStableFunc(items, func(a, b item) int { return a.rank - b.rank })
		slices.Sort(vals)
		next := map[string]string{}
		ok := true
		for i, it := range items {
			next[it.name] = vals[i]
			ok = ok && g.withinToday(cons[it.name], vals[i])
		}
		if !ok {
			continue
		}
		for k, v := range next {
			rec[k] = v
		}
	}
}

// withinToday 报告取值是否满足相对今天的天数界限。
func (g *gen) withinToday(c constraint, v string) bool {
	if c.DateMin == nil && c.DateMax == nil {
		return true
	}
	d, ok := g.day(v)
	if !ok {
		return true
	}
	n := g.now().In(g.loc())
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, g.loc())
	diff := int(math.Round(d.Sub(today).Hours() / 24))
	return (c.DateMin == nil || diff >= *c.DateMin) && (c.DateMax == nil || diff <= *c.DateMax)
}

var (
	hasFieldRe = regexp.MustCompile(`^has\(\s*self\.([a-z][a-z0-9_]*)\s*\)$`)
	neConstRe  = regexp.MustCompile(`^self\.([a-z][a-z0-9_]*)\s*!=\s*(r?'(?:[^'\\]|\\.)*'|r?"(?:[^"\\]|\\.)*")$`)
	numCmpRe   = regexp.MustCompile(`^self\.([a-z][a-z0-9_]*)\s*(<=|<|>=|>|==)\s*(-?\d+(?:\.\d+)?)$`)
)

// topLevelOr 去掉外层括号后按不在括号与字符串内的 || 拆分；没有顶层 || 时返回 nil。
func topLevelOr(rule string) []string {
	r := trimParens(strings.TrimSpace(rule))
	var parts []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(r); i++ {
		ch := r[i]
		switch {
		case quote != 0:
			if ch == '\\' {
				i++
			} else if ch == quote {
				quote = 0
			}
		case ch == '\'' || ch == '"':
			quote = ch
		case ch == '(':
			depth++
		case ch == ')':
			depth--
		case depth == 0 && i+1 < len(r) && r[i:i+2] == "||":
			parts = append(parts, trimParens(strings.TrimSpace(r[start:i])))
			start = i + 2
			i++
		}
	}
	if parts == nil {
		return nil
	}
	return append(parts, trimParens(strings.TrimSpace(r[start:])))
}

// numeric 把生成的数值（float64、int64、十进制字符串）转为 float64。
func numeric(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int64:
		return float64(t), true
	case int:
		return float64(t), true
	case string:
		x, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return x, err == nil
	}
	return 0, false
}

// applyConditionals 处理对象级析取规则 A || B || …（第 6.20.5 节：生成的值应一次通过，重试只兜底）：各项都不成立时
// 让其中一项成立。认识的条件：self.f op 数字（op 含 ==）、(has(self.f) && self.f op 数字)、self.f != / == '常量'、
// !self.f（布尔）、has(self.f)、!has(self.f)。优先收紧数值（如 "self.amount == 0.0"：保密协议的金额置 0，保留枚举值），
// 其次布尔取 false、换枚举值，最后去掉可选字段。规则中有不认识的条件时只在 "has(self.<生成器不填的字段>)" 一类
// 条件必填规则上处理（不认识的条件可能已经成立，例如字段间比较），其余保持原值。
func (g *gen) applyConditionals(o *model.Object, fields []*model.Field, vals map[string]any, cons map[string]constraint) {
	field := func(name string) *model.Field {
		i := slices.IndexFunc(fields, func(f *model.Field) bool { return f.Name == name })
		if i < 0 {
			return nil
		}
		return fields[i]
	}
	rules := orderRules(o)
	spanned := map[string]bool{}
	for _, sr := range spanRules(o) {
		spanned[sr.field] = true
	}
	const (
		fixNum = iota
		fixFalse
		fixEnum
		fixDrop
	)
	type fix struct {
		kind     int
		name, op string
		n        float64
		ne, eq   string
	}
	for _, v := range o.Validations {
		if v.When == "update" || strings.Contains(v.Rule, "oldSelf") {
			continue
		}
		parts := topLevelOr(v.Rule)
		if parts == nil {
			continue
		}
		var fixes []fix
		holds, known, missing := false, true, false
		for _, p := range parts {
			present := func(f string) bool { _, ok := vals[f]; return ok }
			if m := hasFieldRe.FindStringSubmatch(p); m != nil {
				if present(m[1]) {
					holds = true
				} else {
					missing = true
				}
			} else if m := notHasRe.FindStringSubmatch(p); m != nil {
				if !present(m[1]) {
					holds = true
				}
				fixes = append(fixes, fix{kind: fixDrop, name: m[1]})
			} else if m := notBoolRe.FindStringSubmatch(p); m != nil {
				if b, ok := vals[m[1]].(bool); ok && !b {
					holds = true
				}
				fixes = append(fixes, fix{kind: fixFalse, name: m[1]})
			} else if name, op, n, ok := numCondition(p); ok {
				if cur, ok := numeric(vals[name]); ok && compare(cur, op, n) {
					holds = true
				}
				fixes = append(fixes, fix{kind: fixNum, name: name, op: op, n: n})
			} else if m := neConstRe.FindStringSubmatch(p); m != nil {
				lit := celString(m[2])
				if cur, ok := vals[m[1]].(string); ok && cur != lit {
					holds = true
				}
				fixes = append(fixes, fix{kind: fixEnum, name: m[1], ne: lit})
			} else if m := eqConstRe.FindStringSubmatch(p); m != nil {
				lit := celString(m[2])
				if cur, ok := vals[m[1]].(string); ok && cur == lit {
					holds = true
				}
				fixes = append(fixes, fix{kind: fixEnum, name: m[1], eq: lit})
			} else {
				known = false
			}
		}
		if holds || !(known || missing) {
			continue
		}
		slices.SortStableFunc(fixes, func(a, b fix) int { return a.kind - b.kind })
	apply:
		for _, fx := range fixes {
			f := field(fx.name)
			if f == nil {
				continue
			}
			switch fx.kind {
			case fixNum:
				cur, had := numeric(vals[fx.name])
				lower := fx.op == ">=" || fx.op == ">" || fx.op == "=="
				if lower && spanned[fx.name] { // 抬高取值可能突破与日期差的上界
					continue
				}
				c := g.orderBounds(rules, fx.name, vals, cons)
				n := fx.n
				switch fx.op {
				case "<=":
					tightenMax(&c, n, false)
				case "<":
					tightenMax(&c, n, true)
				case ">=":
					tightenMin(&c, n, false)
				case ">":
					tightenMin(&c, n, true)
				case "==":
					c.Min, c.Max, c.ExMin, c.ExMax = &n, &n, nil, nil
				}
				nv, ok := g.value(f, c, nil)
				x, okx := numeric(nv)
				// 降低取值不会突破原有的上界（含日期差上界）；新值仍须满足条件
				if ok && okx && compare(x, fx.op, fx.n) && (lower || !had || x <= cur) {
					vals[fx.name] = nv
					break apply
				}
			case fixFalse:
				if f.Type == model.TypeBoolean {
					vals[fx.name] = false
					break apply
				}
			case fixEnum:
				enum := cons[fx.name].Enum
				if len(enum) == 0 {
					enum = f.Enum
				}
				var pick []string
				for _, e := range enum {
					if (fx.eq != "" && e == fx.eq) || (fx.eq == "" && e != fx.ne) {
						pick = append(pick, e)
					}
				}
				if len(pick) > 0 {
					vals[fx.name] = g.pick(pick)
					break apply
				}
			case fixDrop:
				if !required(o, f) {
					delete(vals, fx.name)
					break apply
				}
			}
		}
	}
}

var (
	notHasRe  = regexp.MustCompile(`^!\s*has\(\s*self\.([a-z][a-z0-9_]*)\s*\)$`)
	notBoolRe = regexp.MustCompile(`^!\s*self\.([a-z][a-z0-9_]*)$`)
	eqConstRe = regexp.MustCompile(`^self\.([a-z][a-z0-9_]*)\s*==\s*(r?'(?:[^'\\]|\\.)*'|r?"(?:[^"\\]|\\.)*")$`)
)

// numCondition 识别 "self.f op 数字" 与 "(has(self.f) && self.f op 数字)"（has 守卫与比较是同一字段）。
func numCondition(p string) (name, op string, n float64, ok bool) {
	parts := topLevelAnd(p)
	if len(parts) == 0 || len(parts) > 2 {
		return "", "", 0, false
	}
	for _, q := range parts {
		if m := hasFieldRe.FindStringSubmatch(q); m != nil {
			if name != "" && name != m[1] {
				return "", "", 0, false
			}
			name = m[1]
			continue
		}
		m := numCmpRe.FindStringSubmatch(q)
		if m == nil || op != "" || (name != "" && name != m[1]) {
			return "", "", 0, false
		}
		name, op = m[1], m[2]
		n, _ = strconv.ParseFloat(m[3], 64)
	}
	return name, op, n, op != ""
}

func compare(a float64, op string, b float64) bool {
	switch op {
	case "<=":
		return a <= b
	case "<":
		return a < b
	case ">=":
		return a >= b
	case ">":
		return a > b
	case "==":
		return a == b
	}
	return false
}

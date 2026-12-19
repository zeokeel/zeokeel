package assistant

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// "类型 X 不支持字段访问"（错误码 expr）的修正指引：按诊断消息中的行列定位出错的子表达式（如 self.close_date.year），
// 结合字段的逻辑类型给出替换建议（第 14.3.2 节）。

var fieldAccessHint = &FixHint{
	Key: "cel_field_access", Code: "expr", Pattern: `类型 (\S+) 不支持字段访问`, Guide: "不支持字段访问",
	Hint: "CEL 中只有记录（self、oldSelf、child）可以用 . 取字段，字段的值本身不能再取字段。常见原因：" +
		"① 字段级 x-zeokeel-validations 中 self 是该字段的值，引用其他字段的规则要写到对象级 spec.schema.x-zeokeel-validations；" +
		"② date / datetime 在 CEL 中是 timestamp，没有 .year / .month：取分量用 getFullYear(时区)、getMonth(时区)（从 0 开始）、getDate(时区)，" +
		"比较日期用 today()、addDays、daysBetween；③ enum / text 是字符串，没有 .value / .label，直接比较 self.stage == 'won'；" +
		"④ ref / user / department 的值是 id 字符串，不能跨对象取字段（self.customer.name）：需要时在本对象增加字段（由流程或动作写入）、" +
		"父对象汇总子对象用 x-zeokeel-rollup，或在 Workflow 中先查询关联对象再使用。",
	Bad: "properties:\n  end_date:\n    x-zeokeel-validations:      # 字段级：self 是 end_date 的值\n" +
		"      - rule: 'self.end_date >= self.start_date'\n" +
		"rule: self.close_date.year == 2026\nrule: self.stage.value == 'won'\nrule: self.customer.name != ''",
	Good: "schema:\n  x-zeokeel-validations:        # 对象级：self 是整条记录\n" +
		"    - rule: '!has(self.end_date) || !has(self.start_date) || self.end_date >= self.start_date'\n" +
		"rule: self.close_date.getFullYear('Asia/Shanghai') == 2026\nrule: self.stage == 'won'",
	context: fieldAccessContext,
	suggest: fieldAccessSuggest,
}

var (
	fieldAccessIssueRx = regexp.MustCompile(`第 (\d+) 行第 (\d+) 列：类型 (\S+) 不支持字段访问`)
	fieldLevelRuleRx   = regexp.MustCompile(`^/spec/schema/properties/([^/]+)/x-zeokeel-validations/\d+/`)
	comparedLiteralRx  = regexp.MustCompile(`^\s*(?:==|!=)\s*('[^']*'|"[^"]*")`)
)

// accessSite 是一处出错的字段访问：子表达式（成员链）与被访问值的 CEL 类型。
type accessSite struct {
	chain   string
	celType string
}

// fieldAccessSites 按消息中的行列在出错位置的表达式中找出各处成员链（去重，保持顺序）。
func fieldAccessSites(hc hintContext) []accessSite {
	src, ok := hc.node.(string)
	if !ok {
		return nil
	}
	var out []accessSite
	seen := map[string]bool{}
	for _, m := range fieldAccessIssueRx.FindAllStringSubmatch(hc.d.Message, -1) {
		line, _ := strconv.Atoi(m[1])
		col, _ := strconv.Atoi(m[2])
		c := chainAt(src, line, col)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, accessSite{chain: c, celType: m[3]})
	}
	return out
}

func isIdentRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// chainAt 返回第 line 行第 col 列（从 1 起）处的成员链：列指向 "." 时取该 "." 两侧的链，指向 "(" 时（has 宏）取括号内的链。
func chainAt(src string, line, col int) string {
	lines := strings.Split(src, "\n")
	if line < 1 || line > len(lines) {
		return ""
	}
	rs := []rune(lines[line-1])
	i := col - 1
	if i < 0 || i >= len(rs) {
		return ""
	}
	switch rs[i] {
	case '(':
		j := i + 1
		for j < len(rs) && rs[j] == ' ' {
			j++
		}
		k := j
		for k < len(rs) && (isIdentRune(rs[k]) || rs[k] == '.') {
			k++
		}
		return strings.Trim(string(rs[j:k]), ".")
	case '.':
		s := i
		for s > 0 && (isIdentRune(rs[s-1]) || rs[s-1] == '.') {
			s--
		}
		e := i + 1
		for e < len(rs) && isIdentRune(rs[e]) {
			e++
		}
		if s == i || e == i+1 {
			return ""
		}
		return string(rs[s:e])
	}
	return ""
}

func fieldAccessContext(hc hintContext, _ []string) string {
	sites := fieldAccessSites(hc)
	if len(sites) == 0 {
		return ""
	}
	parts := make([]string, 0, len(sites))
	for _, s := range sites {
		parts = append(parts, fmt.Sprintf("%s（被访问的值类型为 %s）", s.chain, s.celType))
	}
	out := "出错的子表达式：" + strings.Join(parts, "、")
	if fm := fieldLevelRuleRx.FindStringSubmatch(hc.d.Path); fm != nil {
		out += fmt.Sprintf("。这是字段 %s 上的字段级规则，self 就是 %s 的值，不是整条记录", fm[1], fm[1])
	}
	return out
}

func fieldAccessSuggest(hc hintContext, _ []string) string {
	sites := fieldAccessSites(hc)
	if len(sites) == 0 {
		return ""
	}
	if fm := fieldLevelRuleRx.FindStringSubmatch(hc.d.Path); fm != nil {
		return fieldLevelSuggest(fm[1], sites)
	}
	src, _ := hc.node.(string)
	tz, tzNote := appTimezone(hc.res), ""
	if tz == "" {
		tz, tzNote = "Asia/Shanghai", "（时区换成应用的 spec.timezone）"
	}
	var out []string
	for _, s := range sites {
		if x := memberSuggest(hc, src, s, tz, tzNote); x != "" {
			out = append(out, x)
		}
	}
	return strings.Join(out, "；")
}

// fieldLevelSuggest：字段级规则只引用自身时把 self.<字段> 改为 self；引用了其他字段时整条移到对象级。
func fieldLevelSuggest(field string, sites []accessSite) string {
	onlySelf := true
	for _, s := range sites {
		ps := strings.Split(s.chain, ".")
		if len(ps) != 2 || (ps[0] != "self" && ps[0] != "oldSelf") || ps[1] != field {
			onlySelf = false
		}
	}
	if onlySelf {
		var out []string
		for _, s := range sites {
			root := strings.SplitN(s.chain, ".", 2)[0]
			out = append(out, fmt.Sprintf("把 %s 改为 %s（字段级规则中 %s 就是字段 %s 的值）", s.chain, root, root, field))
		}
		return strings.Join(out, "；")
	}
	return fmt.Sprintf("这条规则引用了其他字段，而字段级规则中 self 是字段 %s 的值：把它从 /spec/schema/properties/%s/x-zeokeel-validations "+
		"移到对象级 /spec/schema/x-zeokeel-validations（规则文本不变，self 即整条记录），并从字段 %s 下删除", field, field, field)
}

// dateGetters 把模型常写的日期分量名映射为 timestamp 的取值函数（getMonth 从 0 开始，需要 + 1）。
// bounded: 只读常量表，初始化后不再写入。
var dateGetters = map[string]string{
	"year": "getFullYear", "fullYear": "getFullYear",
	"month": "getMonth", "day": "getDate", "date": "getDate",
	"hour": "getHours", "hours": "getHours", "minute": "getMinutes", "minutes": "getMinutes",
	"weekday": "getDayOfWeek", "dayOfWeek": "getDayOfWeek", "day_of_week": "getDayOfWeek",
}

// memberSuggest 对记录字段上的成员访问（self.<字段>.<成员>）按字段逻辑类型给出写法。
func memberSuggest(hc hintContext, src string, s accessSite, tz, tzNote string) string {
	ps := strings.Split(s.chain, ".")
	if len(ps) < 3 || (ps[0] != "self" && ps[0] != "oldSelf" && ps[0] != "child") {
		return ""
	}
	base := strings.Join(ps[:2], ".")
	field, member := ps[1], ps[2]
	lt, opts := fieldLogicalType(hc, field)
	switch lt {
	case "date", "datetime":
		if g, ok := dateGetters[member]; ok {
			repl := fmt.Sprintf("%s.%s('%s')", base, g, tz)
			if g == "getMonth" {
				repl += " + 1"
			}
			return fmt.Sprintf("把 %s 改为 %s%s", s.chain, repl, tzNote)
		}
		return fmt.Sprintf("%s 是 timestamp，没有 .%s：取分量用 %s.getFullYear('%s')、getMonth('%s') + 1、getDate('%s')%s，比较日期用 today()、addDays、daysBetween",
			base, member, base, tz, tz, tz, tzNote)
	case "enum":
		lit := comparedLiteral(src, s.chain)
		if lit == "" && len(opts) > 0 {
			lit = "'" + opts[0] + "'"
		}
		out := fmt.Sprintf("%s 本身就是选项值（字符串），没有 .%s：直接比较，例如 %s == %s", base, member, base, lit)
		if len(opts) > 0 {
			out += "（可选值：" + strings.Join(opts, "、") + "）"
		}
		return out
	case "ref", "multiref":
		return fmt.Sprintf("%s 是关联记录的 id（字符串），表达式中不能跨对象取 %s：需要关联对象的字段时，在本对象增加该字段（由流程或动作写入），"+
			"父对象汇总子对象用 x-zeokeel-rollup，或在 Workflow 中先 query 关联对象再使用", base, s.chain)
	case "user", "department":
		return fmt.Sprintf("%s 是 id 字符串，没有 .%s：与当前用户比较写 %s == user.id，部门用 inDepartment(%s, '<部门 id>')", base, member, base, base)
	case "":
		return fmt.Sprintf("%s 的值类型为 %s，不能取 .%s", base, s.celType, member)
	}
	return fmt.Sprintf("%s（%s）在 CEL 中是 %s，没有 .%s：直接使用 %s 的值比较（字符串可用 startsWith / contains / size）", base, lt, s.celType, member, base)
}

// comparedLiteral 返回表达式中紧跟 chain 的 "== / != 字面量" 的字面量（没有时为空串）。
func comparedLiteral(src, chain string) string {
	i := strings.Index(src, chain)
	if i < 0 {
		return ""
	}
	m := comparedLiteralRx.FindStringSubmatch(src[i+len(chain):])
	if m == nil {
		return ""
	}
	return m[1]
}

// sysColumnLogical 是系统列的逻辑类型。
// bounded: 只读常量表，初始化后不再写入。
var sysColumnLogical = map[string]string{"id": "text", "owner_id": "user", "created_by": "user", "updated_by": "user",
	"deleted_by": "user", "created_at": "datetime", "updated_at": "datetime", "deleted_at": "datetime"}

// fieldLogicalType 返回相关对象中字段的逻辑类型与 enum 选项（未声明 x-zeokeel-type 时按 JSON Schema 推断，同第 5.5.4 节）。
func fieldLogicalType(hc hintContext, field string) (string, []string) {
	if lt, ok := sysColumnLogical[field]; ok {
		return lt, nil
	}
	for _, o := range relatedObjects(hc) {
		obj := hc.res.Get("Object", o)
		if obj == nil {
			continue
		}
		p, _ := dig(obj, "spec", "schema", "properties", field).(map[string]any)
		if p == nil {
			continue
		}
		var opts []string
		if one, ok := p["oneOf"].([]any); ok {
			for _, x := range one {
				if m, ok := x.(map[string]any); ok {
					if c, ok := m["const"].(string); ok {
						opts = append(opts, c)
					}
				}
			}
		}
		if es, ok := p["enum"].([]any); ok {
			for _, x := range es {
				if s, ok := x.(string); ok {
					opts = append(opts, s)
				}
			}
		}
		if t, ok := p["x-zeokeel-type"].(string); ok && t != "" {
			return t, opts
		}
		typ, _ := p["type"].(string)
		format, _ := p["format"].(string)
		switch {
		case typ == "string" && format == "date":
			return "date", opts
		case typ == "string" && format == "date-time":
			return "datetime", opts
		case typ == "string" && format == "uuid" && p["x-zeokeel-ref"] != nil:
			return "ref", opts
		case typ == "string" && len(opts) > 0:
			return "enum", opts
		case typ == "string":
			return "text", opts
		}
		return typ, opts
	}
	return "", nil
}

// appTimezone 返回候选中 Application 的 spec.timezone（没有时为空串）。
func appTimezone(res Resources) string {
	for k, r := range res {
		if strings.HasPrefix(k, "Application/") {
			if tz, ok := dig(r, "spec", "timezone").(string); ok && tz != "" {
				return tz
			}
		}
	}
	return ""
}

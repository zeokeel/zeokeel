package sample

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// constraint 是字段在 create inputSchema（第 10.4.3 节）中的约束。
type constraint struct {
	Type, Format         string
	Enum                 []string
	Min, Max, ExMin      *float64
	ExMax, MultipleOf    *float64
	MinLength, MaxLength int
	Pattern              string
	MinItems, MaxItems   int
	Unique               bool
	// DateMin / DateMax 是相对今天的天数界限（来自 "self.x >= today()" 一类规则）。
	DateMin, DateMax *int
	// TMin / TMax 是含边界的时刻界限（来自字段间序关系：被比较方的取值或上界，见 pairs.go）。
	TMin, TMax *time.Time
}

type schemaProp struct {
	Type             any         `json:"type"`
	Format           string      `json:"format"`
	Enum             []any       `json:"enum"`
	Minimum          *float64    `json:"minimum"`
	Maximum          *float64    `json:"maximum"`
	ExclusiveMinimum *float64    `json:"exclusiveMinimum"`
	ExclusiveMaximum *float64    `json:"exclusiveMaximum"`
	MultipleOf       *float64    `json:"multipleOf"`
	MinLength        int         `json:"minLength"`
	MaxLength        int         `json:"maxLength"`
	Pattern          string      `json:"pattern"`
	MinItems         int         `json:"minItems"`
	MaxItems         int         `json:"maxItems"`
	UniqueItems      bool        `json:"uniqueItems"`
	Items            *schemaProp `json:"items"`
}

// constraints 解析对象 create inputSchema 的 properties（hasInput = false 表示没有 inputSchema），
// 并以简单的 CEL 比较规则（如 self >= 100.0、self.qty <= 10）收紧数值区间。
func constraints(o *model.Object) (out map[string]constraint, hasInput bool) {
	out = map[string]constraint{}
	defer func() { ruleBounds(o, out) }()
	if len(o.CreateInput) == 0 {
		return out, false
	}
	var doc struct {
		Properties map[string]schemaProp `json:"properties"`
	}
	if err := json.NewDecoder(bytes.NewReader(o.CreateInput)).Decode(&doc); err != nil || doc.Properties == nil {
		return out, false
	}
	for name, p := range doc.Properties {
		c := constraint{Format: p.Format, Min: p.Minimum, Max: p.Maximum, ExMin: p.ExclusiveMinimum, ExMax: p.ExclusiveMaximum,
			MultipleOf: p.MultipleOf, MinLength: p.MinLength, MaxLength: p.MaxLength, Pattern: p.Pattern,
			MinItems: p.MinItems, MaxItems: p.MaxItems, Unique: p.UniqueItems}
		c.Type, _ = p.Type.(string)
		enum := p.Enum
		if p.Items != nil && len(enum) == 0 {
			enum = p.Items.Enum
		}
		for _, e := range enum {
			if s, ok := e.(string); ok {
				c.Enum = append(c.Enum, s)
			}
		}
		out[name] = c
	}
	return out, true
}

// 规则右侧的常量：数字、today()、addDays(today(), N)、now、now + duration('…')。
const ruleConst = `(-?\d+(?:\.\d+)?|today\(\)|addDays\(\s*today\(\)\s*,\s*-?\d+\s*\)|now(?:\s*\+\s*duration\(\s*'[^']*'\s*\))?)`

var (
	fieldRuleRe  = regexp.MustCompile(`^\s*self\s*(<=|<|>=|>)\s*` + ruleConst + `\s*$`)
	objectRuleRe = regexp.MustCompile(`^\s*self\.([a-z][a-z0-9_]*)\s*(<=|<|>=|>)\s*` + ruleConst + `\s*$`)
	addDaysRe    = regexp.MustCompile(`^addDays\(\s*today\(\)\s*,\s*(-?\d+)\s*\)$`)
	hasGuardRe   = regexp.MustCompile(`!\s*has\(\s*self(?:\.[a-z][a-z0-9_]*)?\s*\)\s*\|\|`)
)

// ruleBounds 从字段级规则 "self op 常量" 与对象级规则 "self.<字段> op 常量" 提取取值界限（常量为数字，或 today()、
// addDays(today(), N)、now 一类相对今天的时间），并从 "self.<字段>.matches('正则')" 提取模式，
// 使生成的值尽量一次通过 CEL 校验（第 6.20.5 节第 3 条的重试仍兜底）。
func ruleBounds(o *model.Object, cons map[string]constraint) {
	defer rulePatterns(o, cons)
	defer ruleSizes(o, cons)
	apply := func(field, op, val string) {
		c := cons[field]
		setDays := func(k int) {
			switch op {
			case ">=":
				c.DateMin = &k
			case ">":
				k++
				c.DateMin = &k
			case "<=":
				c.DateMax = &k
			case "<":
				k--
				c.DateMax = &k
			}
			cons[field] = c
		}
		switch {
		case val == "now":
			// 日期在 CEL 中是应用时区当日零点：d <= now 即 d <= 今天；d >= now 只能是明天及以后（日期时间按零点取，同样成立）。
			if op == ">=" {
				op = ">"
			}
			setDays(0)
			return
		case strings.HasPrefix(val, "now"): // now + duration('…')：只用作上界（now 不超过它）
			if op == "<=" || op == "<" {
				op = "<="
				setDays(0)
			}
			return
		case val == "today()":
			setDays(0)
			return
		}
		if m := addDaysRe.FindStringSubmatch(val); m != nil {
			k, _ := strconv.Atoi(m[1])
			setDays(k)
			return
		}
		v, err := strconv.ParseFloat(val, 64)
		if err != nil {
			return
		}
		tighten := func(p **float64, lower bool) {
			if *p == nil || (lower && v > **p) || (!lower && v < **p) {
				x := v
				*p = &x
			}
		}
		switch op {
		case ">=":
			tighten(&c.Min, true)
		case ">":
			tighten(&c.ExMin, true)
		case "<=":
			tighten(&c.Max, false)
		case "<":
			tighten(&c.ExMax, false)
		}
		cons[field] = c
	}
	usable := func(v model.Validation) bool { return v.When != "update" }
	for _, f := range o.Fields {
		for _, v := range f.Validations {
			if !usable(v) {
				continue
			}
			for _, part := range topLevelAnd(v.Rule) {
				if m := fieldRuleRe.FindStringSubmatch(part); m != nil {
					apply(f.Name, m[1], m[2])
				}
			}
		}
	}
	for _, v := range o.Validations {
		if !usable(v) {
			continue
		}
		for _, part := range topLevelAnd(v.Rule) {
			if m := objectRuleRe.FindStringSubmatch(part); m != nil {
				apply(m[1], m[2], m[3])
			}
		}
	}
}

// gen 按字段逻辑类型、约束与字段名启发式生成取值（第 6.20.5 节第 2 条）。
type gen struct {
	r   *rand.Rand
	env Env
	app *model.App
	o   *model.Object
	seq int
	// codeBase、codeN 生成不重复的编码序号（codeNum）。
	codeBase, codeN int
	codeInit        bool
}

func (g *gen) loc() *time.Location {
	if g.app == nil {
		return time.UTC
	}
	return g.app.Location()
}

func (g *gen) now() time.Time {
	if g.env.Now.IsZero() {
		return time.Now()
	}
	return g.env.Now
}

func (g *gen) pick(list []string) string { return list[g.r.IntN(len(list))] }

// value 生成字段 f 的一个合法取值；pool 是 ref / multiref 目标对象的可用记录 ID。ok = false 表示不写该字段。
func (g *gen) value(f *model.Field, c constraint, pool []string) (any, bool) {
	enum := c.Enum
	if len(enum) == 0 {
		enum = f.Enum
	}
	switch f.Type {
	case model.TypeText, model.TypeLongtext, model.TypeRichtext, model.TypeEmail, model.TypePhone, model.TypeURL:
		return g.str(f, c), true
	case model.TypeInteger:
		lo, hi := g.intRange(f, c)
		return lo + g.r.Int64N(hi-lo+1), true
	case model.TypeDecimal, model.TypeMoney:
		return g.decimal(f, c), true
	case model.TypePercent:
		lo, hi := bounds(c, 0, 1, 0.01)
		return round(lo+g.r.Float64()*(hi-lo), 2, lo, hi), true
	case model.TypeBoolean:
		if d, ok := f.Default.(bool); ok {
			return d, true // 有默认值时取默认值（如 "在用" 默认 true），引用它的记录才能通过跨对象校验
		}
		return g.r.IntN(2) == 1, true
	case model.TypeDate:
		return g.date(c), true
	case model.TypeDatetime:
		return g.datetime(c), true
	case model.TypeTime:
		return fmt.Sprintf("%02d:%02d:00", 8+g.r.IntN(10), g.r.IntN(4)*15), true
	case model.TypeEnum:
		if len(enum) == 0 {
			return nil, false
		}
		return g.pick(enum), true
	case model.TypeMultienum:
		return g.subset(enum, c, f.MaxItems)
	case model.TypeUser:
		return g.oneID(uuidStrings(g.env.Users))
	case model.TypeMultiuser:
		return g.subset(uuidStrings(g.env.Users), c, f.MaxItems)
	case model.TypeDepartment:
		return g.oneID(uuidStrings(g.env.Departments))
	case model.TypeRef:
		return g.oneID(pool)
	case model.TypeMultiref:
		return g.subset(pool, c, f.MaxItems)
	case model.TypeJSON:
		return map[string]any{"备注": g.sentence(f)}, true
	}
	return nil, false // file、multifile、autonumber、系统列：不生成
}

func (g *gen) oneID(ids []string) (any, bool) {
	if len(ids) == 0 {
		return nil, false
	}
	return g.pick(ids), true
}

// subset 取 1–3 个不重复的值（满足 minItems / maxItems）。
func (g *gen) subset(list []string, c constraint, fieldMax int) (any, bool) {
	if len(list) == 0 {
		return nil, false
	}
	hi := min(3, len(list))
	for _, m := range []int{c.MaxItems, fieldMax} {
		if m > 0 {
			hi = min(hi, m)
		}
	}
	lo := max(1, c.MinItems)
	if lo > len(list) {
		return nil, false
	}
	hi = max(hi, lo)
	n := lo + g.r.IntN(hi-lo+1)
	idx := g.r.Perm(len(list))[:n]
	out := make([]any, n)
	for i, j := range idx {
		out[i] = list[j]
	}
	return out, true
}

// bounds 合并 minimum / maximum / exclusive* 与默认区间；step 是排除边界时的步长。
// 下界超出默认区间时保持默认宽度向上平移；上界低于下界时在上界以下取默认宽度（不低于显式下界，没有显式下界时不低于 0）。
func bounds(c constraint, lo, hi, step float64) (float64, float64) {
	width := hi - lo
	el, eu := math.Inf(-1), math.Inf(1)
	if c.Min != nil {
		el = *c.Min
	}
	if c.ExMin != nil {
		el = max(el, *c.ExMin+step)
	}
	if c.Max != nil {
		eu = *c.Max
	}
	if c.ExMax != nil {
		eu = min(eu, *c.ExMax-step)
	}
	lo = max(lo, el)
	if lo > hi {
		hi = lo + width
	}
	hi = min(hi, eu)
	if hi < lo {
		floor := el
		if math.IsInf(el, -1) {
			floor = min(0, hi)
		}
		lo = max(floor, hi-width)
		if lo > hi { // 显式界限互相矛盾：取上界
			lo = hi
		}
	}
	return lo, hi
}

// keys 返回字段名按 "_" 切分的小写词与标题，用于启发式匹配。
func keys(f *model.Field) ([]string, string) {
	return strings.Split(strings.ToLower(f.Name), "_"), f.Title
}

func hasAny(f *model.Field, en []string, zh []string) bool {
	toks, title := keys(f)
	for _, t := range toks {
		if slices.Contains(en, t) {
			return true
		}
	}
	for _, z := range zh {
		if strings.Contains(title, z) {
			return true
		}
	}
	return false
}

func (g *gen) intRange(f *model.Field, c constraint) (int64, int64) {
	lo, hi := 1.0, 100.0
	switch {
	case hasAny(f, []string{"age"}, []string{"年龄"}):
		lo, hi = 20, 60
	case hasAny(f, []string{"minutes", "minute", "mins"}, []string{"分钟"}):
		lo, hi = 5, 240
	case hasAny(f, []string{"months", "month"}, []string{"月"}):
		lo, hi = 1, 60
	case hasAny(f, []string{"days", "day"}, []string{"天"}):
		lo, hi = 1, 30
	case hasAny(f, []string{"qty", "quantity", "count", "num"}, []string{"数量", "人数", "个数"}):
		lo, hi = 1, 50
	case hasAny(f, []string{"year", "years"}, []string{"年"}):
		lo, hi = 1, 10
	}
	lo, hi = bounds(c, lo, hi, 1)
	l, h := int64(math.Ceil(lo)), int64(math.Floor(hi))
	if h < l {
		h = l
	}
	if c.MultipleOf != nil && *c.MultipleOf >= 1 {
		m := int64(*c.MultipleOf)
		l = (l + m - 1) / m * m
		if h < l {
			h = l
		}
		v := l + g.r.Int64N((h-l)/m+1)*m
		return v, v
	}
	return l, h
}

func (g *gen) decimal(f *model.Field, c constraint) any {
	scale := max(f.Scale, 0) // 小数位以字段为准（x-zeokeel-scale: 0 的金额为整数）
	lo, hi := 1.0, 1000.0
	switch {
	case hasAny(f, []string{"rate", "ratio", "discount", "probability", "percent", "pct"}, []string{"率", "折扣", "比例", "概率", "占比"}):
		lo, hi = 0, 1
	case hasAny(f, []string{"price"}, []string{"单价", "价格"}):
		lo, hi = 10, 5000
	case f.Type == model.TypeMoney:
		lo, hi = 100, 50000
	}
	step := math.Pow10(-scale)
	lo, hi = bounds(c, lo, hi, step)
	x := lo + g.r.Float64()*(hi-lo)
	if c.Type == "number" || f.JSONNumber { // type: number 推断的 decimal 以数字表示（第 5.5.4 节）
		return round(x, min(scale, 4), lo, hi)
	}
	return strconv.FormatFloat(round(x, scale, lo, hi), 'f', scale, 64)
}

// round 按 scale 位舍入，并保持在 [lo, hi] 内。
func round(x float64, scale int, lo, hi float64) float64 {
	p := math.Pow10(scale)
	v := math.Round(x*p) / p
	if v < lo {
		v = math.Ceil(lo*p) / p
	}
	if v > hi {
		v = math.Floor(hi*p) / p
	}
	return v
}

// 有字段间序关系导出的下界（TMin）时，日期取下界起 30 天内、日期时间取下界起 8 小时内（更接近真实业务）。
const (
	pairDays  = 30
	pairHours = 8
)

// dayOffset 返回应用时区中 t 所在日相对今天的天数。
func (g *gen) dayOffset(t time.Time) int {
	return int(math.Round(g.midnight(t).Sub(g.today()).Hours() / 24))
}

// date 生成最近 90 天到未来 30 天内的日期（应用时区），并满足相对今天的界限与时刻界限（日期按零点比较）。
func (g *gen) date(c constraint) string {
	lo, hi := -90, 30
	if c.DateMin != nil {
		lo = max(lo, *c.DateMin)
	}
	if c.TMin != nil { // 零点不早于 TMin 的第一天
		k := g.dayOffset(*c.TMin)
		if g.today().AddDate(0, 0, k).Before(*c.TMin) {
			k++
		}
		lo = max(lo, k)
		hi = lo + pairDays
	}
	hi = max(hi, lo)
	if c.DateMax != nil {
		hi = min(hi, *c.DateMax)
	}
	if c.TMax != nil { // 零点不晚于 TMax 的最后一天
		hi = min(hi, g.dayOffset(*c.TMax))
	}
	lo = min(lo, hi)
	return g.today().AddDate(0, 0, lo+g.r.IntN(hi-lo+1)).Format(time.DateOnly)
}

// datetime 生成最近 90 天到未来 30 天内的时间（应用时区，精确到分钟）；有相对今天的界限时取
// [今天零点 + DateMin 天, 今天零点 + DateMax 天]（与 today() / now 比较都成立），并与时刻界限求交集。
func (g *gen) datetime(c constraint) string {
	now := g.now().In(g.loc())
	lo, hi := now.AddDate(0, 0, -90), now.AddDate(0, 0, 30)
	today := g.today()
	if c.DateMin != nil {
		if b := today.AddDate(0, 0, *c.DateMin); b.After(lo) {
			lo = b
		}
	}
	if c.TMin != nil {
		if c.TMin.After(lo) {
			lo = c.TMin.In(g.loc())
		}
		hi = lo.Add(pairHours * time.Hour)
	}
	if hi.Before(lo) {
		hi = lo
	}
	if c.DateMax != nil {
		if b := today.AddDate(0, 0, *c.DateMax); b.Before(hi) {
			hi = b
		}
	}
	if c.TMax != nil && c.TMax.Before(hi) {
		hi = c.TMax.In(g.loc())
	}
	// 取整到分钟：下界向上取整、上界向下取整
	l := lo.Truncate(time.Minute)
	if l.Before(lo) {
		l = l.Add(time.Minute)
	}
	h := hi.Truncate(time.Minute)
	if h.Before(l) {
		if c.DateMin == nil && c.TMin == nil { // 上界早于默认区间：取上界前一天内
			l = h.Add(-24 * time.Hour)
		} else { // 界限互相矛盾：取下界
			h = l
		}
	}
	t := l.Add(time.Duration(g.r.Int64N(int64(h.Sub(l)/time.Minute)+1)) * time.Minute)
	return t.Format(time.RFC3339)
}

// str 生成文本类字段：按 format 与字段名启发式词表生成候选值，有 pattern 时取第一个满足模式与长度的候选，
// 都不满足时才按模式生成（编码类字段因此是“前缀 + 数字”，而不是按字符集随机拼出的串）。
func (g *gen) str(f *model.Field, c constraint) string {
	cands := g.candidates(f, c)
	hi := firstPositive(c.MaxLength, f.MaxLength)
	if c.Pattern != "" {
		if re, err := regexp.Compile(c.Pattern); err == nil {
			for _, s := range cands {
				if n := utf8.RuneCountInString(s); re.MatchString(s) && n >= c.MinLength && (hi == 0 || n <= hi) {
					return s
				}
			}
		}
		if s, ok := fromPattern(g.r, c.Pattern, c.MinLength, c.MaxLength); ok {
			return s
		}
	}
	s := cands[0]
	// 说明类文本不足最小长度时再接一句（不足部分才由 fitLength 补位）。
	for range 5 {
		if c.MinLength == 0 || utf8.RuneCountInString(s) >= c.MinLength || !isProse(f) {
			break
		}
		if f.Type == model.TypeRichtext {
			s += "<p>" + g.sentence(f) + "</p>"
		} else {
			s += g.sentence(f)
		}
	}
	return fitLength(s, c.MinLength, hi)
}

// isProse 报告字段是否是说明类文本（长文本、富文本或备注、原因一类字段）。
func isProse(f *model.Field) bool {
	return f.Type == model.TypeLongtext || f.Type == model.TypeRichtext || hasAny(f, longEn, longZh)
}

func firstPositive(vs ...int) int {
	for _, v := range vs {
		if v > 0 {
			return v
		}
	}
	return 0
}

func fitLength(s string, lo, hi int) string {
	if hi > 0 && utf8.RuneCountInString(s) > hi {
		s = string([]rune(s)[:hi])
	}
	for lo > 0 && utf8.RuneCountInString(s) < lo {
		s += "0"
	}
	return s
}

func (g *gen) person() string { return g.pick(surnames) + g.pick(givenNames) }

func (g *gen) company() string {
	return g.pick(cities) + g.pick(companyStems) + g.pick(companyTrade) + g.pick(companyForms)
}

func (g *gen) phone() string { return fmt.Sprintf("1%d%09d", 3+g.r.IntN(7), g.r.IntN(1_000_000_000)) }

// address 生成“城市 + 该城市的区县 + 道路 + 门牌”。
func (g *gen) address() string {
	city := g.pick(cities)
	return city + "市" + g.pick(cityDistricts[city]) + g.pick(roads) + strconv.Itoa(1+g.r.IntN(999)) + "号"
}

// site 生成单位内部的存放 / 所在位置（楼宇、楼层、区域）。
func (g *gen) site() string {
	return fmt.Sprintf("%s %d 层%s", g.pick(buildings), 1+g.r.IntN(12), g.pick(areas))
}

// 行政区划代码（统一社会信用代码、身份证号码的地区码）。
var regionCodes = []string{"110105", "110108", "310115", "310104", "440305", "440106", "330106", "320106", "510107", "420106"}

// creditCode 生成 18 位统一社会信用代码：登记管理部门 9（工商）+ 机构类别 1（企业）+ 行政区划 + 组织机构代码 + 校验位。
func (g *gen) creditCode() string {
	const chars = "0123456789ABCDEFGHJKLMNPQRTUWXY"
	b := []byte("91" + g.pick(regionCodes))
	for range 9 {
		b = append(b, chars[g.r.IntN(len(chars))])
	}
	return string(append(b, byte('0'+g.r.IntN(10))))
}

// idNumber 生成 18 位居民身份证号码（地区码 + 出生日期 + 顺序码 + GB 11643 校验码）。
func (g *gen) idNumber() string {
	birth := time.Date(1970+g.r.IntN(35), time.January, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, g.r.IntN(365))
	s := g.pick(regionCodes) + birth.Format("20060102") + fmt.Sprintf("%03d", g.r.IntN(1000))
	weights := []int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	sum := 0
	for i, w := range weights {
		sum += int(s[i]-'0') * w
	}
	return s + string("10X98765432"[sum%11])
}

func (g *gen) digits(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('0' + g.r.IntN(10))
	}
	if b[0] == '0' {
		b[0] = '6'
	}
	return string(b)
}

var plateProvinces = []string{"京", "沪", "粤", "浙", "苏", "川", "鄂", "陕", "津", "渝"}

// 编码类字段的识别（英文词与中文标题片段）。
var (
	codeEn = []string{"code", "no", "number", "sn", "serial", "barcode", "ref"}
	codeZh = []string{"编号", "编码", "单号", "序列号", "代码", "条码", "批号", "证号", "卡号", "发票号", "流水号", "工号", "凭证号"}
	// 单据号（含日期）：发票、送货单、批次、银行流水等。
	docEn = []string{"invoice", "delivery", "batch", "order", "receipt", "voucher", "bank", "waybill", "express"}
	docZh = []string{"单号", "发票", "批号", "流水号", "凭证"}
	// 常见编码前缀。
	// bounded: 只读常量表，初始化后不再写入。
	codeAbbr = map[string]string{"serial": "SN", "sn": "SN", "invoice": "INV", "delivery": "DN", "batch": "LOT", "bank": "TXN",
		"order": "PO", "receipt": "GR", "badge": "FK", "voucher": "PZ", "waybill": "YD", "express": "YD", "employee": "E", "asset": "ZC"}
)

func isCode(f *model.Field) bool { return hasAny(f, codeEn, codeZh) }

// codePrefix 由字段名（去掉 code / no 一类词）或对象名取大写前缀：常见词用约定缩写，多个词取首字母，一个词取前两个字母。
func (g *gen) codePrefix(f *model.Field) string {
	var toks []string
	for _, t := range strings.Split(strings.ToLower(f.Name), "_") {
		if t != "" && !slices.Contains(codeEn, t) && t != "num" && t != "id" {
			toks = append(toks, t)
		}
	}
	for _, t := range strings.Split(strings.ToLower(f.Name), "_") {
		if a, ok := codeAbbr[t]; ok {
			return a
		}
	}
	if len(toks) == 0 && g.o != nil {
		toks = strings.Split(strings.ToLower(g.o.Name), "_")
	}
	var b strings.Builder
	switch {
	case len(toks) == 0:
		return "NO"
	case len(toks) == 1:
		if len(toks[0]) < 2 {
			return strings.ToUpper(toks[0]) + "X"
		}
		return strings.ToUpper(toks[0][:2])
	default:
		for _, t := range toks[:min(3, len(toks))] {
			if t != "" {
				b.WriteByte(t[0])
			}
		}
	}
	return strings.ToUpper(b.String())
}

// codeNum 返回一个 4 位编号：同一次生成内不重复（步长与 9000 互素），起点随机（多次生成不易与已有记录冲突）。
func (g *gen) codeNum() int {
	if !g.codeInit {
		g.codeBase, g.codeInit = g.r.IntN(9000), true
	}
	g.codeN++
	return (g.codeN*7919+g.codeBase)%9000 + 1000
}

// codeCandidates 生成编码的候选写法（由 str 按 pattern 与长度挑选）：主数据编码为 “AC-1234”，单据号带日期。
func (g *gen) codeCandidates(f *model.Field) []string {
	n := g.codeNum()
	if hasAny(f, []string{"barcode", "ean"}, []string{"条码"}) {
		return []string{"69" + g.digits(11)}
	}
	p := g.codePrefix(f)
	if hasAny(f, docEn, docZh) {
		d := g.now().In(g.loc()).Format("20060102")
		return []string{fmt.Sprintf("%s%s%04d", p, d, n), fmt.Sprintf("%s-%s%04d", p, d, n), fmt.Sprintf("%s%04d", d, n)}
	}
	return []string{fmt.Sprintf("%s-%04d", p, n), fmt.Sprintf("%s-%03d", p, n%1000), fmt.Sprintf("%s%04d", p, n),
		fmt.Sprintf("%s%03d", p, n%1000), fmt.Sprintf("%06d", n), fmt.Sprintf("%04d", n)}
}

// candidates 返回文本字段的候选值（第一个为首选）。
func (g *gen) candidates(f *model.Field, c constraint) []string {
	if isCode(f) && !hasAny(f, []string{"phone", "mobile", "tel", "id", "credit", "account", "plate", "wechat"},
		[]string{"电话", "手机", "身份证", "信用代码", "账号", "车牌", "微信"}) && f.Type != model.TypeEmail && f.Type != model.TypePhone && f.Type != model.TypeURL {
		g.seq++
		return g.codeCandidates(f)
	}
	return []string{g.heuristic(f, c)}
}

// 字段语义的识别词表。
var (
	companyEn = []string{"company", "customer", "supplier", "vendor", "counterparty", "client", "org", "organization", "competitor", "competitors", "employer"}
	companyZh = []string{"公司", "客户", "供应商", "单位", "厂商", "对方", "企业", "竞争对手"}
	personEn  = []string{"person", "contact", "applicant", "candidate", "visitor", "employee", "manager", "username", "fullname", "payee", "rep", "legal", "receiver", "recipient", "driver"}
	personZh  = []string{"姓名", "联系人", "负责人", "申请人", "经办人", "候选人", "访客", "员工", "人员", "收款人", "法定代表人", "法人", "接待人", "收件人", "司机"}
	longEn    = []string{"note", "notes", "remark", "remarks", "description", "desc", "comment", "memo", "content", "summary", "reason", "detail", "details",
		"feedback", "result", "resolution", "measures", "measure", "action", "requirements", "goal", "terms", "cause", "purpose", "fault"}
	longZh = []string{"备注", "说明", "描述", "内容", "原因", "摘要", "意见", "详情", "结果", "情况", "措施", "下一步", "要求", "目标", "条款", "事由", "用途", "故障"}
	// thingEn / thingZh 识别“物品”类对象（资产、物料、商品）：其标题字段取物品名称。
	thingEn = []string{"asset", "item", "product", "goods", "material", "sku", "equipment", "device"}
	thingZh = []string{"资产", "物品", "物料", "商品", "产品", "设备", "货品"}
)

// domainOf 按应用标识、对象与字段的名称和标题识别业务领域：字段权重最高，其次是应用、对象名称与标题、对象描述。
func (g *gen) domainOf(f *model.Field) *domain {
	type src struct {
		name, title string
		w           int
	}
	var srcs []src
	if f != nil {
		srcs = append(srcs, src{f.Name, f.Title, 2})
	}
	if g.app != nil {
		srcs = append(srcs, src{strings.ReplaceAll(g.app.Key, "-", "_"), "", 3})
	}
	if g.o != nil {
		srcs = append(srcs, src{g.o.Name, g.o.Title, 2}, src{"", g.o.Description, 1})
	}
	best, score := generic, 0
	for _, key := range domainOrder {
		d, s := domains[key], 0
		for _, x := range srcs {
			if hasAny(&model.Field{Name: x.name, Title: x.title}, d.en, d.zh) {
				s += x.w
			}
		}
		if s > score {
			best, score = d, s
		}
	}
	return best
}

// pickFrom 从领域词表取值，领域没有该词表时取通用词表。
func (g *gen) pickFrom(d *domain, list func(*domain) []string) string {
	if l := list(d); len(l) > 0 {
		return g.pick(l)
	}
	return g.pick(list(generic))
}

// sentence 取说明类文本：领域内细分词表先按字段、再按对象匹配，都不命中时取领域词表。
func (g *gen) sentence(f *model.Field) string {
	d := g.domainOf(f)
	var targets []*model.Field
	if f != nil {
		targets = append(targets, f)
	}
	if g.o != nil {
		targets = append(targets, &model.Field{Name: g.o.Name, Title: g.o.Title})
	}
	for _, t := range targets {
		for _, sp := range d.subs {
			if len(sp.sentences) > 0 && hasAny(t, sp.en, sp.zh) {
				return g.pick(sp.sentences)
			}
		}
	}
	return g.pickFrom(d, func(d *domain) []string { return d.sentences })
}

func (g *gen) heuristic(f *model.Field, c constraint) string {
	g.seq++
	dom := func() *domain { return g.domainOf(f) }
	switch {
	case f.Type == model.TypeEmail || c.Format == "email" || hasAny(f, []string{"email", "mail"}, []string{"邮箱", "邮件"}):
		return fmt.Sprintf("%s.%s%d@example.com", g.pick(pinyin), g.pick(pinyin), g.r.IntN(1000))
	case f.Type == model.TypePhone || hasAny(f, []string{"phone", "mobile", "tel", "telephone", "cell"}, []string{"电话", "手机"}):
		return g.phone()
	case f.Type == model.TypeURL || c.Format == "uri" || hasAny(f, []string{"url", "website", "link", "homepage"}, []string{"网址", "网站", "链接"}):
		return "https://www." + g.pick(pinyin) + g.pick(pinyin) + ".example.com/"
	case f.Type == model.TypeRichtext:
		return "<p>" + g.sentence(f) + "</p>"
	case hasAny(f, []string{"credit"}, []string{"信用代码"}):
		return g.creditCode()
	case hasAny(f, []string{"idcard"}, []string{"身份证", "证件号"}) || strings.HasPrefix(f.Name, "id_number"):
		return g.idNumber()
	case hasAny(f, []string{"account"}, []string{"账号", "账户"}):
		return "6222" + g.digits(15)
	case hasAny(f, []string{"bank"}, []string{"开户行", "银行"}):
		city := g.pick(cities)
		return g.pick(banks) + city + "分行" + g.pick(cityDistricts[city]) + "支行"
	case hasAny(f, []string{"plate", "vehicle"}, []string{"车牌"}):
		return fmt.Sprintf("%s%c%05d", g.pick(plateProvinces), 'A'+rune(g.r.IntN(8)), g.r.IntN(100000))
	case hasAny(f, []string{"wechat", "weixin"}, []string{"微信"}):
		return fmt.Sprintf("%s_%s%d", g.pick(pinyin), g.pick(pinyin), 10+g.r.IntN(990))
	case hasAny(f, []string{"room"}, []string{"会议室"}):
		return fmt.Sprintf("%d 楼 %d%02d 会议室", 2+g.r.IntN(10), 2+g.r.IntN(10), 1+g.r.IntN(12))
	case hasAny(f, []string{"address", "addr"}, []string{"地址"}):
		return g.address()
	case hasAny(f, []string{"location", "place", "site"}, []string{"地点", "位置", "存放"}):
		switch dom() {
		case domains["asset"], domains["inventory"], domains["itsm"], domains["inspection"]:
			return g.site()
		}
		return g.address()
	case hasAny(f, []string{"unit", "uom"}, []string{"计量单位"}):
		return g.pick(units)
	case hasAny(f, []string{"short", "abbr", "abbreviation"}, []string{"简称"}):
		return g.pick(companyStems) + g.pick(companyTrade)
	case hasAny(f, companyEn, companyZh):
		return g.company()
	case hasAny(f, personEn, personZh):
		return g.person()
	}
	long := f.Type == model.TypeLongtext || hasAny(f, longEn, longZh) || strings.HasSuffix(f.Title, "标准")
	if !long {
		switch {
		case hasAny(f, []string{"city", "region", "province"}, []string{"城市", "地区", "省份"}):
			return g.pick(cities) + "市"
		case hasAny(f, []string{"dept", "department"}, []string{"部门"}):
			return g.pick(departments)
		case hasAny(f, []string{"level", "grade", "rank"}, []string{"职级", "级别"}):
			return fmt.Sprintf("P%d", 3+g.r.IntN(6))
		case hasAny(f, []string{"position", "job", "post"}, []string{"职位", "岗位", "职务"}):
			return g.pick(positions)
		case hasAny(f, []string{"industry"}, []string{"行业"}):
			return g.pick(industries)
		case hasAny(f, []string{"spec", "model"}, []string{"规格", "型号"}):
			return fmt.Sprintf("%c%c-%d", 'A'+rune(g.r.IntN(26)), 'A'+rune(g.r.IntN(26)), 100+g.r.IntN(900))
		case hasAny(f, []string{"product", "item", "goods", "material", "sku"}, []string{"产品", "物品", "商品", "物料", "品名"}):
			return g.pickFrom(dom(), func(d *domain) []string { return d.things })
		case hasAny(f, []string{"category", "type", "kind", "group"}, []string{"类别", "分类", "类型"}):
			return g.pickFrom(dom(), func(d *domain) []string { return d.categories })
		case hasAny(f, []string{"keywords", "keyword", "tags", "tag"}, []string{"关键词", "标签"}):
			d := dom()
			return g.pickFrom(d, func(d *domain) []string { return d.categories }) + "，" + g.pickFrom(d, func(d *domain) []string { return d.categories })
		}
	}
	isTitle := g.o != nil && f.Name == g.o.TitleField
	switch {
	case isTitle && objectLike(g.o, []string{"customer", "company", "supplier", "vendor", "counterparty", "client"}, []string{"客户", "公司", "供应商", "单位"}):
		return g.company()
	case isTitle && objectLike(g.o, []string{"contact", "person", "candidate", "visitor", "employee"}, []string{"联系人", "候选人", "访客", "员工"}):
		return g.person()
	case isTitle && hasAny(f, []string{"name", "title"}, []string{"名称"}) && objectLike(g.o, thingEn, thingZh) &&
		!objectLike(g.o, []string{"category", "stocktake", "assignment", "request", "order", "receipt", "plan", "check"}, []string{"类别", "分类", "盘点", "领用", "申请", "单"}):
		return g.pickFrom(dom(), func(d *domain) []string { return d.things })
	case f.Type != model.TypeLongtext && hasAny(f, []string{"title", "subject", "name", "topic"}, []string{"标题", "主题", "名称"}):
		return g.title(f)
	case long:
		return g.sentence(f)
	}
	title := f.Title
	if title == "" {
		title = f.Name
	}
	return g.pick(words) + title + strconv.Itoa(g.seq)
}

// title 生成标题、主题、名称类字段：类别对象取领域类别；领域内按对象细分的标题优先，其次是领域标题，最后是通用的“动词 + 事项”。
func (g *gen) title(f *model.Field) string {
	d := g.domainOf(f)
	if g.o != nil {
		if objectLike(g.o, []string{"category", "type"}, []string{"类别", "分类"}) {
			return g.pickFrom(d, func(d *domain) []string { return d.categories })
		}
		for _, sp := range d.subs {
			if len(sp.titles) > 0 && objectLike(g.o, sp.en, sp.zh) {
				return g.pick(sp.titles)
			}
		}
	}
	if len(d.titles) > 0 {
		return g.pick(d.titles)
	}
	return g.pick(titleVerbs) + g.pick(titleNouns)
}

func objectLike(o *model.Object, en, zh []string) bool {
	return hasAny(&model.Field{Name: o.Name, Title: o.Title}, en, zh)
}

func dateRank(f *model.Field) int {
	switch {
	case hasAny(f, []string{"start", "begin", "from", "open", "issue", "issued", "sign", "signed", "apply", "applied", "hire", "join", "planned", "created"},
		[]string{"开始", "起始", "发起", "申请", "签订", "签署", "入职", "立项", "下单", "预约"}):
		return 0
	case hasAny(f, []string{"end", "finish", "finished", "due", "deadline", "close", "closed", "expire", "expiry", "until", "to", "return", "returned", "complete", "completed", "leave"},
		[]string{"结束", "截止", "到期", "完成", "归还", "失效", "离开", "终止", "关闭"}):
		return 2
	}
	return 1
}

// decimalJSON 把示例中的 decimal / money 值转换为字段的 JSON 表示：JSONNumber 为数字，否则为按 scale 格式化的
// 十进制字符串（第 5.5.4、10.4.3 节）。无法解析或不是数值类型的字段原样返回。
func decimalJSON(f *model.Field, v any) any {
	if f.Type != model.TypeDecimal && f.Type != model.TypeMoney {
		return v
	}
	var x float64
	switch t := v.(type) {
	case float64:
		x = t
	case int:
		x = float64(t)
	case int64:
		x = float64(t)
	case uint64:
		x = float64(t)
	case json.Number:
		n, err := t.Float64()
		if err != nil {
			return v
		}
		x = n
	case string:
		if !f.JSONNumber { // 已是十进制字符串：原样保留精度
			return v
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return v
		}
		x = n
	default:
		return v
	}
	if f.JSONNumber {
		return x
	}
	return strconv.FormatFloat(x, 'f', max(f.Scale, 0), 64)
}

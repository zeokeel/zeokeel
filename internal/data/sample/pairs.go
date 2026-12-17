package sample

import (
	"math"
	"regexp"
	"strconv"
	"time"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 字段间序关系（第 6.20.5 节：生成的值应一次通过校验，重试只兜底）：对象级规则中 "self.a op self.b" 与
// "daysBetween(self.a, self.b) op N" 一类比较。生成时按拓扑顺序先生成被比较的一方，再在可行区间内生成另一方；
// 被比较方自身有上界时先把上界传给前者（区间不会为空），已知值（示例数据、默认值）同样参与区间计算。

// orderRule 表示 lo ≤ hi（strict 为 lo < hi）；days 为 true 时按应用时区的日历日比较：day(hi) − day(lo) ≥ gap。
type orderRule struct {
	lo, hi string
	strict bool
	days   bool
	gap    int
}

var (
	fieldCmpRe = regexp.MustCompile(`^self\.([a-z][a-z0-9_]*)\s*(<=|<|>=|>)\s*self\.([a-z][a-z0-9_]*)$`)
	daysCmpRe  = regexp.MustCompile(`^daysBetween\(\s*self\.([a-z][a-z0-9_]*)\s*,\s*self\.([a-z][a-z0-9_]*)\s*\)\s*(>=|>)\s*(-?\d+)(?:\.0+)?$`)
)

// orderRules 提取对象级规则中的字段间序关系（新建时执行的规则；守卫 "!has(self.x) ||" 与 && 连接的部分逐个识别）。
func orderRules(o *model.Object) []orderRule {
	var out []orderRule
	for _, v := range o.Validations {
		if v.When == "update" {
			continue
		}
		for _, part := range topLevelAnd(v.Rule) {
			if m := fieldCmpRe.FindStringSubmatch(part); m != nil && m[1] != m[3] {
				r := orderRule{lo: m[1], hi: m[3], strict: m[2] == "<" || m[2] == ">"}
				if m[2] == ">" || m[2] == ">=" {
					r.lo, r.hi = m[3], m[1]
				}
				out = append(out, r)
			} else if m := daysCmpRe.FindStringSubmatch(part); m != nil && m[1] != m[2] {
				gap, _ := strconv.Atoi(m[4])
				if m[3] == ">" {
					gap++
				}
				out = append(out, orderRule{lo: m[1], hi: m[2], days: true, gap: gap})
			}
		}
	}
	return out
}

// inOrderRules 返回参与序关系的字段。
func inOrderRules(rules []orderRule) map[string]bool {
	out := map[string]bool{}
	for _, r := range rules {
		out[r.lo], out[r.hi] = true, true
	}
	return out
}

func isNumeric(t model.LogicalType) bool {
	switch t {
	case model.TypeInteger, model.TypeDecimal, model.TypeMoney, model.TypePercent:
		return true
	}
	return false
}

func isTemporal(t model.LogicalType) bool { return t == model.TypeDate || t == model.TypeDatetime }

// comparable 报告两个字段能否比较：都是数值或都是日期 / 日期时间。
func (g *gen) comparable(r orderRule) (lo, hi *model.Field, ok bool) {
	if g.o == nil {
		return nil, nil, false
	}
	lo, hi = g.o.Field(r.lo), g.o.Field(r.hi)
	if lo == nil || hi == nil {
		return nil, nil, false
	}
	if r.days {
		return lo, hi, isTemporal(lo.Type) && isTemporal(hi.Type)
	}
	return lo, hi, (isNumeric(lo.Type) && isNumeric(hi.Type)) || (isTemporal(lo.Type) && isTemporal(hi.Type))
}

// numStep 是数值字段相邻两个取值之差（排除边界时使用）。
func numStep(f *model.Field) float64 {
	switch f.Type {
	case model.TypeInteger:
		return 1
	case model.TypePercent:
		return 0.01
	}
	return math.Pow10(-max(f.Scale, 0))
}

func tightenMax(c *constraint, v float64, strict bool) {
	p := &c.Max
	if strict {
		p = &c.ExMax
	}
	if *p == nil || v < **p {
		*p = &v
	}
}

func tightenMin(c *constraint, v float64, strict bool) {
	p := &c.Min
	if strict {
		p = &c.ExMin
	}
	if *p == nil || v > **p {
		*p = &v
	}
}

func tightenTMax(c *constraint, t time.Time) {
	if c.TMax == nil || t.Before(*c.TMax) {
		c.TMax = &t
	}
}

func tightenTMin(c *constraint, t time.Time) {
	if c.TMin == nil || t.After(*c.TMin) {
		c.TMin = &t
	}
}

// midnight 返回应用时区中 t 所在日的零点。
func (g *gen) midnight(t time.Time) time.Time {
	t = t.In(g.loc())
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, g.loc())
}

// today 返回应用时区今天零点（日期在 CEL 中按零点比较）。
func (g *gen) today() time.Time { return g.midnight(g.now()) }

// instant 把日期（应用时区零点）或日期时间取值转为时刻。
func (g *gen) instant(v any) (time.Time, bool) {
	s, ok := v.(string)
	if !ok {
		return time.Time{}, false
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, g.loc()); err == nil {
		return t, true
	}
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}

// lowerOf 返回 hi 相对 lo 取值 v 的最早时刻（含）。
func (g *gen) lowerOf(r orderRule, v time.Time) time.Time {
	if r.days {
		return g.midnight(v).AddDate(0, 0, r.gap)
	}
	if r.strict {
		return v.Add(time.Nanosecond)
	}
	return v
}

// upperOf 返回 lo 相对 hi 取值（或上界）v 的最晚时刻（含）。
func (g *gen) upperOf(r orderRule, v time.Time) time.Time {
	if r.days {
		return g.midnight(v).AddDate(0, 0, 1-r.gap).Add(-time.Nanosecond)
	}
	if r.strict {
		return v.Add(-time.Nanosecond)
	}
	return v
}

// staticUpper 返回字段约束中的上界（数值：含边界的最大值；日期：最晚时刻）。
func (g *gen) staticUpper(f *model.Field, c constraint) (num float64, t time.Time, ok bool) {
	if isNumeric(f.Type) {
		num, ok = math.Inf(1), false
		if c.Max != nil {
			num, ok = *c.Max, true
		}
		if c.ExMax != nil && *c.ExMax-numStep(f) < num {
			num, ok = *c.ExMax-numStep(f), true
		}
		return num, t, ok
	}
	if c.DateMax != nil {
		t, ok = g.today().AddDate(0, 0, *c.DateMax), true
	}
	if c.TMax != nil && (!ok || c.TMax.Before(t)) {
		t, ok = *c.TMax, true
	}
	return 0, t, ok
}

// propagate 把被比较方（hi）自身的上界传给前者（lo），沿链反复传递直到不再变化，使先生成的一方不会让后者区间为空。
func (g *gen) propagate(rules []orderRule, cons map[string]constraint) map[string]constraint {
	out := make(map[string]constraint, len(cons))
	for k, v := range cons {
		out[k] = v
	}
	for range len(rules) + 1 {
		changed := false
		for _, r := range rules {
			lo, hi, ok := g.comparable(r)
			if !ok {
				continue
			}
			n, t, has := g.staticUpper(hi, out[r.hi])
			if !has {
				continue
			}
			c := out[r.lo]
			nb, tb, okb := g.staticUpper(lo, c)
			if isNumeric(hi.Type) {
				tightenMax(&c, n, r.strict)
			} else {
				tightenTMax(&c, g.upperOf(r, t))
			}
			if na, ta, oka := g.staticUpper(lo, c); oka != okb || na != nb || !ta.Equal(tb) {
				changed = true
			}
			out[r.lo] = c
		}
		if !changed {
			break
		}
	}
	return out
}

// orderBounds 返回字段 field 的约束与已知取值（known：本条记录已生成或示例给出的值、默认值）导出的界限的交集。
func (g *gen) orderBounds(rules []orderRule, field string, known map[string]any, cons map[string]constraint) constraint {
	c := cons[field]
	for _, r := range rules {
		if r.hi != field && r.lo != field {
			continue
		}
		lo, _, ok := g.comparable(r)
		if !ok {
			continue
		}
		other := r.lo
		if r.lo == field {
			other = r.hi
		}
		v, has := known[other]
		if !has || v == nil {
			continue
		}
		if isNumeric(lo.Type) {
			x, ok := numeric(v)
			if !ok {
				continue
			}
			if r.hi == field {
				tightenMin(&c, x, r.strict)
			} else {
				tightenMax(&c, x, r.strict)
			}
			continue
		}
		t, ok := g.instant(v)
		if !ok {
			continue
		}
		if r.hi == field {
			tightenTMin(&c, g.lowerOf(r, t))
		} else {
			tightenTMax(&c, g.upperOf(r, t))
		}
	}
	return c
}

// within 报告取值 v 是否满足约束中的数值与时间界限。
func (g *gen) within(f *model.Field, c constraint, v any) bool {
	if isNumeric(f.Type) {
		x, ok := numeric(v)
		if !ok {
			return true
		}
		return (c.Min == nil || x >= *c.Min) && (c.ExMin == nil || x > *c.ExMin) &&
			(c.Max == nil || x <= *c.Max) && (c.ExMax == nil || x < *c.ExMax)
	}
	if !isTemporal(f.Type) {
		return true
	}
	t, ok := g.instant(v)
	if !ok {
		return true
	}
	today := g.today()
	return (c.DateMin == nil || !t.Before(today.AddDate(0, 0, *c.DateMin))) &&
		(c.DateMax == nil || !t.After(today.AddDate(0, 0, *c.DateMax))) &&
		(c.TMin == nil || !t.Before(*c.TMin)) && (c.TMax == nil || !t.After(*c.TMax))
}

// defaultOf 返回字段默认值在写入管道中的取值（$today、$now 与字面量）；$me、$my_department 等返回 false。
func (g *gen) defaultOf(f *model.Field) (any, bool) {
	switch d := f.Default.(type) {
	case nil:
		return nil, false
	case string:
		switch d {
		case "$today":
			return g.now().In(g.loc()).Format(time.DateOnly), true
		case "$now":
			return g.now().UTC().Format(time.RFC3339), true
		}
		if len(d) > 0 && d[0] == '$' {
			return nil, false
		}
	}
	return decimalJSON(f, f.Default), true
}

// orderFields 按序关系的拓扑顺序排列字段（lo 在 hi 之前，其余保持原顺序）；有环时环内保持原顺序。
func orderFields(fields []*model.Field, rules []orderRule) []*model.Field {
	idx := map[string]int{}
	for i, f := range fields {
		idx[f.Name] = i
	}
	indeg := make([]int, len(fields))
	next := make([][]int, len(fields))
	for _, r := range rules {
		a, okA := idx[r.lo]
		b, okB := idx[r.hi]
		if !okA || !okB {
			continue
		}
		next[a] = append(next[a], b)
		indeg[b]++
	}
	out := make([]*model.Field, 0, len(fields))
	done := make([]bool, len(fields))
	for len(out) < len(fields) {
		pick := -1
		for i := range fields {
			if !done[i] && indeg[i] == 0 {
				pick = i
				break
			}
		}
		if pick < 0 { // 环：取原顺序中第一个未处理的字段
			for i := range fields {
				if !done[i] {
					pick = i
					break
				}
			}
		}
		done[pick] = true
		out = append(out, fields[pick])
		for _, j := range next[pick] {
			indeg[j]--
		}
	}
	return out
}

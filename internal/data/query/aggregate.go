package query

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// AggRequest 是 <object>.aggregate 的输入（第 7.4 节）。
type AggRequest struct {
	Filter  *Filter    `json:"filter,omitempty"`
	GroupBy []GroupBy  `json:"groupBy,omitempty"`
	Metrics []Metric   `json:"metrics"`
	Having  *Filter    `json:"having,omitempty"`
	Sort    []SortItem `json:"sort,omitempty"`
	Limit   int        `json:"limit,omitempty"`
}

// GroupBy 是分组项：字段名，或日期字段的截断 {"field", "trunc"}。
type GroupBy struct {
	Field string `json:"field"`
	Trunc string `json:"trunc,omitempty"`
}

// UnmarshalJSON 接受字符串或对象。
func (g *GroupBy) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*g = GroupBy{Field: s}
		return nil
	}
	type raw GroupBy
	var r raw
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	*g = GroupBy(r)
	return nil
}

// Metric 是聚合指标。
type Metric struct {
	Fn    string `json:"fn"`
	Field string `json:"field,omitempty"`
	As    string `json:"as"`
}

// AggFns 是聚合函数（第 7.4 节）。
var AggFns = []string{"count", "count_distinct", "sum", "avg", "min", "max"}

// Truncs 是日期截断单位。
var Truncs = []string{"day", "week", "month", "quarter", "year"}

const (
	maxGroupBy      = 3
	maxMetrics      = 10
	defaultAggLimit = 100
	maxAggLimit     = 1000
)

var aliasRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)

type aggColKind int

const (
	aggGroup aggColKind = iota
	aggTitle
	aggOK
	aggMetric
)

type aggCol struct {
	kind  aggColKind
	name  string
	field *model.Field
	// str 为 true 时数值结果输出为十进制字符串。
	str bool
}

// AggPlan 是聚合的编译结果。
type AggPlan struct {
	SQL  string
	Args []any
	cols []aggCol
}

// AggResult 是聚合结果。
type AggResult struct {
	Items []map[string]any `json:"items"`
}

type groupExpr struct {
	name  string
	field *model.Field
	sql   func() string // 每次调用生成一份（参数重新分配）
	typ   model.LogicalType
	pos   int
}

type metricExpr struct {
	m   Metric
	sql string
	typ model.LogicalType // having 值的类型
	str bool
}

// CompileAggregate 编译 <object>.aggregate（第 7.4 节）。
func CompileAggregate(ctx context.Context, env *Env, o *model.Object, req *AggRequest) (*AggPlan, error) {
	if len(req.Metrics) == 0 || len(req.Metrics) > maxMetrics {
		return nil, invalid("metrics 需要 1–%d 项", maxMetrics)
	}
	if len(req.GroupBy) > maxGroupBy {
		return nil, invalid("groupBy 最多 %d 个字段", maxGroupBy)
	}
	limit := req.Limit
	switch {
	case limit == 0:
		limit = defaultAggLimit
	case limit < 1 || limit > maxAggLimit:
		return nil, invalid("limit 必须在 1–%d 之间", maxAggLimit)
	}
	c, err := newCompiler(ctx, env, o, "t")
	if err != nil {
		return nil, err
	}
	p := &AggPlan{}
	var sel, joins []string
	groups := map[string]*groupExpr{}
	pos := 0
	for _, g := range req.GroupBy {
		ge, err := c.groupBy(g)
		if err != nil {
			return nil, err
		}
		if groups[ge.name] != nil {
			return nil, invalid("groupBy 重复：%s", g.Field)
		}
		groups[ge.name] = ge
		pos++
		ge.pos = pos
		sel = append(sel, "to_jsonb("+ge.sql()+") AS "+ident(ge.name))
		p.cols = append(p.cols, aggCol{kind: aggGroup, name: ge.name, field: ge.field})
		if ge.field.Type == model.TypeRef && g.Trunc == "" && !ge.field.Ref.CrossApp() { // 跨应用引用不 JOIN，标题为 null
			tp := &Plan{}
			s, j, err := c.expandRef(tp, ge.field)
			if err != nil {
				return nil, err
			}
			sel = append(sel, s...)
			if j != "" {
				joins = append(joins, j)
			}
			for _, oc := range tp.cols {
				pos++
				k := aggTitle
				if oc.kind == colOK {
					k = aggOK
				}
				p.cols = append(p.cols, aggCol{kind: k, name: ge.name, field: ge.field})
			}
		}
	}
	nGroupCols := pos
	metrics := map[string]*metricExpr{}
	for _, m := range req.Metrics {
		if !aliasRe.MatchString(m.As) {
			return nil, invalid("metrics.as 必须是小写字母开头的标识符：%q", m.As)
		}
		if metrics[m.As] != nil || groups[m.As] != nil {
			return nil, invalid("metrics.as 重名：%s", m.As)
		}
		me, err := c.metric(m)
		if err != nil {
			return nil, err
		}
		metrics[m.As] = me
		sel = append(sel, "to_jsonb("+me.sql+") AS "+ident(m.As))
		p.cols = append(p.cols, aggCol{kind: aggMetric, name: m.As, str: me.str})
	}
	where := []string{`t."deleted_at" IS NULL`, c.rows(c.acc, "t")}
	if req.Filter != nil {
		w, err := c.where(o, "t", c.acc, req.Filter)
		if err != nil {
			return nil, err
		}
		where = append(where, "("+w+")")
	}
	var sb strings.Builder
	sb.WriteString("SELECT " + strings.Join(sel, ", ") + " FROM " + sourceOf(env.App, o, "t"))
	for _, j := range joins {
		sb.WriteString(" " + j)
	}
	sb.WriteString(" WHERE " + strings.Join(where, " AND "))
	ords := make([]string, nGroupCols)
	for i := range ords {
		ords[i] = strconv.Itoa(i + 1)
	}
	if len(ords) > 0 {
		sb.WriteString(" GROUP BY " + strings.Join(ords, ", "))
	}
	if req.Having != nil {
		h, err := c.having(req.Having, groups, metrics, 1)
		if err != nil {
			return nil, err
		}
		sb.WriteString(" HAVING " + h)
	}
	var order []string
	for _, s := range req.Sort {
		if groups[s.Field] == nil && metrics[s.Field] == nil {
			return nil, invalid("sort 只能是 metrics 的别名或 groupBy 字段：%s", s.Field)
		}
		var desc bool
		switch s.Dir {
		case "", "asc":
		case "desc":
			desc = true
		default:
			return nil, invalid("排序方向必须是 asc 或 desc")
		}
		order = append(order, ident(s.Field)+dirSQL(desc)+" NULLS LAST")
	}
	order = append(order, ords...)
	if len(order) > 0 {
		sb.WriteString(" ORDER BY " + strings.Join(order, ", "))
	}
	sb.WriteString(" LIMIT " + strconv.Itoa(limit))
	p.SQL, p.Args = sb.String(), c.b.args
	return p, nil
}

// groupBy 校验分组字段：enum、user、department、ref、boolean，以及日期字段的截断（按应用时区）。
func (c *compiler) groupBy(g GroupBy) (*groupExpr, error) {
	f, err := resolve(c.obj, c.acc, g.Field)
	if err != nil {
		return nil, err
	}
	if err := rejectEncrypted(f, "分组"); err != nil {
		return nil, err
	}
	ge := &groupExpr{name: f.Name, field: f, typ: f.Type}
	cl := col("t", f.Name)
	if g.Trunc != "" {
		if !slices.Contains(Truncs, g.Trunc) {
			return nil, invalid("trunc 必须是 %s 之一", strings.Join(Truncs, "、"))
		}
		trunc := "'" + g.Trunc + "'" // 白名单取值
		switch f.Type {
		case model.TypeDate:
			ge.sql = func() string { return "date_trunc(" + trunc + ", " + cl + "::timestamp)::date" }
		case model.TypeDatetime:
			ge.sql = func() string {
				tz := c.b.param(c.env.App.Location().String())
				return "(date_trunc(" + trunc + ", " + cl + ", " + tz + ") AT TIME ZONE " + tz + ")::date"
			}
		default:
			return nil, invalid("只有日期字段可以截断：%s", g.Field)
		}
		ge.typ = model.TypeDate
		return ge, nil
	}
	switch f.Type {
	case model.TypeEnum, model.TypeUser, model.TypeDepartment, model.TypeRef, model.TypeBoolean:
	default:
		return nil, invalid("不能按字段 %s（%s）分组", g.Field, f.Type)
	}
	ge.sql = func() string { return cl }
	return ge, nil
}

func (c *compiler) metric(m Metric) (*metricExpr, error) {
	if !slices.Contains(AggFns, m.Fn) {
		return nil, invalid("不支持的聚合函数 %s", m.Fn)
	}
	if m.Fn == "count" {
		if m.Field != "" {
			return nil, invalid("count 不需要 field")
		}
		return &metricExpr{m: m, sql: "count(*)", typ: model.TypeInteger}, nil
	}
	if m.Field == "" {
		return nil, invalid("%s 需要 field", m.Fn)
	}
	f, err := resolve(c.obj, c.acc, m.Field)
	if err != nil {
		return nil, err
	}
	if err := rejectEncrypted(f, "聚合"); err != nil {
		return nil, err
	}
	cl := col("t", f.Name)
	t := f.Type
	ok := true
	switch m.Fn {
	case "count_distinct":
		ok = !t.IsArray() && t != model.TypeJSON
		return &metricExpr{m: m, sql: "count(DISTINCT " + cl + ")", typ: model.TypeInteger}, okOr(ok, m)
	case "sum", "avg":
		ok = t.IsNumeric()
	case "min", "max":
		ok = t.IsNumeric() || t == model.TypeDate || t == model.TypeDatetime || t == model.TypeTime
	}
	if !ok {
		return nil, invalid("聚合函数 %s 不适用于字段 %s（%s）", m.Fn, m.Field, t)
	}
	me := &metricExpr{m: m, sql: m.Fn + "(" + cl + ")", typ: t, str: t.DecimalString()}
	if m.Fn == "avg" {
		me.typ, me.str = model.TypeDecimal, true
	}
	return me, nil
}

func okOr(ok bool, m Metric) error {
	if !ok {
		return invalid("聚合函数 %s 不适用于字段 %s", m.Fn, m.Field)
	}
	return nil
}

var havingOps = []string{"eq", "ne", "gt", "gte", "lt", "lte", "between"}

// having 编译 having：字段只能是 metrics 别名或 groupBy 字段；op 只允许比较与 between。
func (c *compiler) having(f *Filter, groups map[string]*groupExpr, metrics map[string]*metricExpr, depth int) (string, error) {
	if depth > maxFilterDepth {
		return "", invalid("having 嵌套深度超过 %d", maxFilterDepth)
	}
	switch {
	case f.Not != nil:
		s, err := c.having(f.Not, groups, metrics, depth+1)
		return "NOT (" + s + ")", err
	case f.And != nil || f.Or != nil:
		items, kw, empty := f.And, " AND ", "true"
		if f.Or != nil {
			items, kw, empty = f.Or, " OR ", "false"
		}
		if len(items) == 0 {
			return empty, nil
		}
		parts := make([]string, 0, len(items))
		for i := range items {
			s, err := c.having(&items[i], groups, metrics, depth+1)
			if err != nil {
				return "", err
			}
			parts = append(parts, s)
		}
		if len(parts) == 1 {
			return parts[0], nil
		}
		return "(" + strings.Join(parts, kw) + ")", nil
	}
	if !slices.Contains(havingOps, f.Op) {
		return "", invalid("having 不支持操作符 %s", f.Op)
	}
	c.conds++
	if c.conds > maxConditions {
		return "", invalid("过滤条件总数超过 %d", maxConditions)
	}
	var expr string
	var typ model.LogicalType
	var fld *model.Field
	if m := metrics[f.Field]; m != nil {
		expr, typ = m.sql, m.typ
		fld = &model.Field{Name: f.Field, Type: typ}
	} else if g := groups[f.Field]; g != nil {
		expr, typ, fld = g.sql(), g.typ, &model.Field{Name: g.name, Type: g.typ, Enum: g.field.Enum}
	} else {
		return "", invalid("having 的字段只能是 metrics 的别名或 groupBy 字段：%s", f.Field)
	}
	v, err := decodeValue(f.Value)
	if err != nil {
		return "", invalid("having 的值不是合法 JSON")
	}
	cast := "::" + typ.CastType()
	if f.Op == "between" {
		arr, ok := v.([]any)
		if !ok || len(arr) != 2 {
			return "", invalid("between 的值必须是 [低, 高]")
		}
		lo, err := c.scalar(fld, typ, arr[0])
		if err != nil {
			return "", err
		}
		hi, err := c.scalar(fld, typ, arr[1])
		if err != nil {
			return "", err
		}
		return expr + " BETWEEN " + c.b.param(lo) + cast + " AND " + c.b.param(hi) + cast, nil
	}
	pv, err := c.scalar(fld, typ, v)
	if err != nil {
		return "", err
	}
	switch f.Op {
	case "eq":
		return expr + " = " + c.b.param(pv) + cast, nil
	case "ne":
		return expr + " IS DISTINCT FROM " + c.b.param(pv) + cast, nil
	}
	return expr + " " + sqlOps[f.Op] + " " + c.b.param(pv) + cast, nil
}

// Collect 读取并解码聚合结果。
func (p *AggPlan) Collect(rows pgx.Rows) (*AggResult, error) {
	defer rows.Close()
	var raw [][]any
	for rows.Next() {
		dest := make([]any, len(p.cols))
		for i, c := range p.cols {
			if c.kind == aggOK {
				dest[i] = new(bool)
			} else {
				dest[i] = new([]byte)
			}
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("读取聚合结果: %w", err)
		}
		vals := make([]any, len(dest))
		for i, d := range dest {
			switch v := d.(type) {
			case *bool:
				vals[i] = *v
			case *[]byte:
				if *v != nil {
					vals[i] = *v
				}
			}
		}
		raw = append(raw, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取聚合结果: %w", err)
	}
	return p.decodeRows(raw)
}

func (p *AggPlan) decodeRows(raw [][]any) (*AggResult, error) {
	out := &AggResult{Items: []map[string]any{}}
	for _, r := range raw {
		item := map[string]any{}
		refs := map[string]map[string]any{}
		for i, c := range p.cols {
			switch c.kind {
			case aggGroup, aggMetric:
				b, _ := r[i].([]byte)
				var v any
				if b != nil {
					var err error
					if v, err = decodeValue(b); err != nil {
						return nil, err
					}
				}
				if n, ok := v.(json.Number); ok && c.str {
					v = n.String()
				}
				if c.kind == aggGroup {
					v = jsonRepr(c.field, v)
					if c.field.Type == model.TypeRef && v != nil {
						if _, isStr := v.(string); isStr {
							refs[c.name] = map[string]any{"id": v, "title": nil}
						}
					}
				}
				item[c.name] = v
			case aggTitle:
				if b, _ := r[i].([]byte); b != nil && refs[c.name] != nil {
					v, err := decodeValue(b)
					if err != nil {
						return nil, err
					}
					refs[c.name]["title"] = v
				}
			case aggOK:
				if ok, _ := r[i].(bool); !ok && refs[c.name] != nil {
					refs[c.name]["title"] = nil
					refs[c.name]["_forbidden"] = true
				}
			}
		}
		for k, v := range refs {
			item[k] = v
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

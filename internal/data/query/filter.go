package query

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Filter 是过滤节点（第 7.2.1 节）：条件 {field, op, value}，或 and / or / not 组合。
type Filter struct {
	Field string          `json:"field,omitempty"`
	Op    string          `json:"op,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
	And   []Filter        `json:"and,omitempty"`
	Or    []Filter        `json:"or,omitempty"`
	Not   *Filter         `json:"not,omitempty"`
}

const (
	maxFilterDepth = 5
	maxConditions  = 50
	maxInItems     = 500
)

// Ops 是全部过滤操作符（第 7.2.1 节）。
var Ops = []string{"eq", "ne", "gt", "gte", "lt", "lte", "between", "in", "nin", "contains", "starts_with",
	"is_null", "has_any", "has_all", "subordinate_of", "in_department", "relative_date"}

// where 编译过滤条件。
func (c *compiler) where(o *model.Object, alias string, acc *access, f *Filter) (string, error) {
	return c.node(o, alias, acc, f, 1)
}

func (c *compiler) node(o *model.Object, alias string, acc *access, f *Filter, depth int) (string, error) {
	if depth > maxFilterDepth {
		return "", invalid("过滤条件嵌套深度超过 %d", maxFilterDepth)
	}
	forms := 0
	if f.Field != "" || f.Op != "" {
		forms++
	}
	for _, set := range []bool{f.And != nil, f.Or != nil, f.Not != nil} {
		if set {
			forms++
		}
	}
	if forms != 1 {
		return "", invalid("过滤节点必须恰好是条件 {field, op, value} 或 and / or / not 之一")
	}
	switch {
	case f.Not != nil:
		s, err := c.node(o, alias, acc, f.Not, depth+1)
		if err != nil {
			return "", err
		}
		return "NOT (" + s + ")", nil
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
			s, err := c.node(o, alias, acc, &items[i], depth+1)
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
	c.conds++
	if c.conds > maxConditions {
		return "", invalid("过滤条件总数超过 %d", maxConditions)
	}
	return c.condition(o, alias, acc, f)
}

// resolve 解析字段名（含别名期旧名）并检查可用于过滤、排序、聚合（第 7.2.1 节字段规则、第 8.8 节读规则第 4 条）。
func resolve(o *model.Object, acc *access, name string) (*model.Field, error) {
	f := o.Field(name)
	if f == nil {
		return nil, invalid("对象 %s 没有字段 %s", o.Name, name)
	}
	if !f.Type.HasColumn() {
		return nil, invalid("字段 %s（%s）不能用于过滤、排序或聚合", name, f.Type)
	}
	if !f.System && !acc.uniform(f.Name) {
		return nil, forbidden("无权按字段 %s 过滤、排序或聚合", name)
	}
	if f.Backfilling {
		return nil, unavailable("字段 %s 正在回填，暂时不能用于过滤、排序或聚合", name)
	}
	return f, nil
}

func (c *compiler) condition(o *model.Object, alias string, acc *access, n *Filter) (string, error) {
	if i := strings.IndexByte(n.Field, '.'); i >= 0 {
		if alias != "t" || o != c.obj {
			return "", invalid("跨对象过滤只允许一层：%s", n.Field)
		}
		return c.crossObject(n, n.Field[:i], n.Field[i+1:])
	}
	f, err := resolve(o, acc, n.Field)
	if err != nil {
		return "", err
	}
	if f.Encrypted {
		v, err := decodeValue(n.Value)
		if err != nil {
			return "", invalid("字段 %s 的值不是合法 JSON", n.Field)
		}
		return c.encryptedPredicate(alias, f, n.Op, v)
	}
	if !opAllowed(n.Op, f.Type) {
		return "", invalid("操作符 %s 不适用于字段 %s（%s）", n.Op, n.Field, f.Type)
	}
	v, err := decodeValue(n.Value)
	if err != nil {
		return "", invalid("字段 %s 的值不是合法 JSON", n.Field)
	}
	return c.predicate(alias, f, n.Op, v)
}

// crossObject 编译 <ref 字段>.<目标字段>（第 7.2.1 节）：目标记录套用目标对象的行级谓词。
func (c *compiler) crossObject(n *Filter, refName, target string) (string, error) {
	if strings.Contains(target, ".") {
		return "", invalid("跨对象过滤只允许一层：%s", n.Field)
	}
	ref, err := resolve(c.obj, c.acc, refName)
	if err != nil {
		return "", err
	}
	if ref.Type != model.TypeRef || ref.Ref == nil {
		return "", invalid("字段 %s 不是关联字段", refName)
	}
	if ref.Ref.CrossApp() {
		return "", invalid("跨应用引用 %s 不支持按目标对象的字段过滤", refName)
	}
	to := c.env.App.Object(ref.Ref.Object)
	if to == nil {
		return "", invalid("关联对象 %s 不存在", ref.Ref.Object)
	}
	x := c.b.newAlias()
	tacc, err := c.access(to, x)
	if err != nil {
		return "", err
	}
	if len(tacc.entries) == 0 {
		return "", forbidden("无权读取关联对象 %s", to.Name)
	}
	rows := c.rows(tacc, x)
	inner := &Filter{Field: target, Op: n.Op, Value: n.Value}
	cond, err := c.condition(to, x, tacc, inner)
	if err != nil {
		return "", err
	}
	return "EXISTS (SELECT 1 FROM " + ident(c.env.App.Schema(), to.Name) + " " + x +
		" WHERE " + x + `."id" = ` + col("t", ref.Name) + " AND " + x + `."deleted_at" IS NULL AND (` + rows + ") AND " + cond + ")", nil
}

func opAllowed(op string, t model.LogicalType) bool {
	scalar := !t.IsArray() && t != model.TypeJSON
	switch op {
	case "eq", "ne", "in", "nin":
		return scalar
	case "gt", "gte", "lt", "lte":
		return t.IsNumeric() || t == model.TypeDate || t == model.TypeDatetime || t == model.TypeTime
	case "between":
		return t.IsNumeric() || t == model.TypeDate || t == model.TypeDatetime
	case "contains":
		return t == model.TypeText || t == model.TypeLongtext
	case "starts_with":
		return t == model.TypeText
	case "is_null":
		return true
	case "has_any", "has_all":
		return t.IsArray()
	case "subordinate_of":
		return t == model.TypeUser
	case "in_department":
		return t == model.TypeUser || t == model.TypeDepartment
	case "relative_date":
		return t == model.TypeDate || t == model.TypeDatetime
	}
	return false
}

// bounded: 只读常量表，初始化后不再写入。
var sqlOps = map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<="}

func (c *compiler) predicate(alias string, f *model.Field, op string, v any) (string, error) {
	cl := col(alias, f.Name)
	cast := "::" + f.Type.CastType()
	switch op {
	case "eq", "ne", "gt", "gte", "lt", "lte":
		p, err := c.scalar(f, f.Type, v)
		if err != nil {
			return "", err
		}
		switch op {
		case "eq":
			return cl + " = " + c.b.param(p) + cast, nil
		case "ne":
			return cl + " IS DISTINCT FROM " + c.b.param(p) + cast, nil
		}
		return cl + " " + sqlOps[op] + " " + c.b.param(p) + cast, nil
	case "between":
		arr, ok := v.([]any)
		if !ok || len(arr) != 2 {
			return "", invalid("between 的值必须是 [低, 高]")
		}
		lo, err := c.scalar(f, f.Type, arr[0])
		if err != nil {
			return "", err
		}
		hi, err := c.scalar(f, f.Type, arr[1])
		if err != nil {
			return "", err
		}
		return cl + " BETWEEN " + c.b.param(lo) + cast + " AND " + c.b.param(hi) + cast, nil
	case "in", "nin":
		vals, err := c.list(f, f.Type, v, maxInItems)
		if err != nil {
			return "", err
		}
		p := c.b.param(vals) + arrayCast(f.Type)
		if op == "in" {
			return cl + " = ANY(" + p + ")", nil
		}
		return "(" + cl + " IS NULL OR " + cl + " <> ALL(" + p + "))", nil
	case "contains", "starts_with":
		s, ok := v.(string)
		if !ok {
			return "", invalid("%s 的值必须是字符串", op)
		}
		if op == "contains" {
			return cl + " ILIKE " + c.b.param("%"+store.EscapeLike(s)+"%"), nil
		}
		return cl + " LIKE " + c.b.param(store.EscapeLike(s)+"%"), nil
	case "is_null":
		bv, ok := v.(bool)
		if !ok {
			return "", invalid("is_null 的值必须是 true 或 false")
		}
		if bv {
			return cl + " IS NULL", nil
		}
		return cl + " IS NOT NULL", nil
	case "has_any", "has_all":
		et := model.TypeEnum
		if f.Type == model.TypeMultiuser {
			et = model.TypeUser
		}
		vals, err := c.list(f, et, v, maxInItems)
		if err != nil {
			return "", err
		}
		sym := " && "
		if op == "has_all" {
			sym = " @> "
		}
		return cl + sym + c.b.param(vals) + arrayCast(et), nil
	case "subordinate_of":
		p, err := c.scalar(f, model.TypeUser, v)
		if err != nil {
			return "", err
		}
		return cl + " IN (SELECT uc.descendant_id FROM platform.user_closure uc WHERE uc.ancestor_id = " + c.b.param(p) + "::uuid AND uc.depth > 0)", nil
	case "in_department":
		p, err := c.scalar(&model.Field{Name: f.Name, Type: model.TypeDepartment}, model.TypeDepartment, v)
		if err != nil {
			return "", err
		}
		if f.Type == model.TypeUser {
			return cl + " IN (SELECT ud.user_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id WHERE dc.ancestor_id = " + c.b.param(p) + "::uuid)", nil
		}
		return cl + " IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = " + c.b.param(p) + "::uuid)", nil
	case "relative_date":
		s, ok := v.(string)
		if !ok {
			return "", invalid("relative_date 的值必须是字符串")
		}
		lo, hi, err := relativeRange(s, c.env.Now.In(c.env.loc()))
		if err != nil {
			return "", err
		}
		var a, b string
		if f.Type == model.TypeDate {
			a, b = lo.Format(dateLayout), hi.Format(dateLayout)
		} else {
			a, b = lo.Format(timeLayout), hi.Format(timeLayout)
		}
		return "(" + cl + " >= " + c.b.param(a) + cast + " AND " + cl + " < " + c.b.param(b) + cast + ")", nil
	}
	return "", invalid("未知操作符 %s", op)
}

// arrayCast 返回数组参数（Go []string 作为 text[] 发送）转换为列元素类型的写法。
func arrayCast(t model.LogicalType) string {
	ct := t.CastType()
	switch t {
	case model.TypeMultienum:
		ct = "text"
	case model.TypeMultiuser:
		ct = "uuid"
	}
	if ct == "text" {
		return "::text[]"
	}
	return "::text[]::" + ct + "[]"
}

// decodeValue 把一列的 jsonb 文本解码为 JSON 值（数字为 json.Number）。查询结果绝大多数是标量：字符串（不含转义、
// 是合法 UTF-8）、数字、布尔与 null 直接从字节得到，不经通用解码器（每个值 7 次分配降到至多 2 次，ADR-540）；
// 其余（对象、数组、带转义的字符串）走通用解码，结果相同。
func decodeValue(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if v, ok := decodeScalar(raw); ok {
		return v, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// decodeScalar 解码不需要通用解码器的标量；不能确定时返回 false（由调用方走通用解码）。
func decodeScalar(raw []byte) (any, bool) {
	switch string(raw) {
	case "null":
		return nil, true
	case "true":
		return true, true
	case "false":
		return false, true
	}
	switch c := raw[0]; {
	case c == '"':
		n := len(raw)
		if n < 2 || raw[n-1] != '"' {
			return nil, false
		}
		body := raw[1 : n-1]
		for _, b := range body {
			if b < 0x20 || b == '"' || b == '\\' {
				return nil, false
			}
		}
		if !utf8.Valid(body) { // 通用解码把非法 UTF-8 换成 U+FFFD
			return nil, false
		}
		return string(body), true
	case c == '-' || (c >= '0' && c <= '9'):
		if !isJSONNumber(raw) {
			return nil, false
		}
		return json.Number(raw), true
	}
	return nil, false
}

// isJSONNumber 按 JSON 数字语法（RFC 8259 第 6 节）检查整个字节串。
func isJSONNumber(b []byte) bool {
	i, n := 0, len(b)
	digits := func() int {
		s := i
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
		return i - s
	}
	if i < n && b[i] == '-' {
		i++
	}
	switch {
	case i < n && b[i] == '0':
		i++
	case digits() == 0:
		return false
	}
	if i < n && b[i] == '.' {
		i++
		if digits() == 0 {
			return false
		}
	}
	if i < n && (b[i] == 'e' || b[i] == 'E') {
		i++
		if i < n && (b[i] == '+' || b[i] == '-') {
			i++
		}
		if digits() == 0 {
			return false
		}
	}
	return i == n
}

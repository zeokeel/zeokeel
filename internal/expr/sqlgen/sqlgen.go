// Package sqlgen 把 CEL 可翻译子集翻译为参数化 SQL 片段（规格第 8.6 节，唯一权威）。
//
// 用于三处：Role 条目 rows 中的 filter（行级条件，RowFilter）、x-zeokeel-rollup.filter
// （汇总过滤，RollupFilter）、有损类型转换的 USING 表达式（Using）。
// 不在子集中的结构返回 *expr.CompileError（中文，带位置），DSL 校验第 6 步据此报错。
package sqlgen

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// Mode 是翻译的使用位置，决定可用的结构（第 8.6 节表格的三列）。
type Mode int

const (
	RowFilter    Mode = iota // 行级条件：self、user、today() 等
	RollupFilter             // 汇总过滤：child；禁止 user 与时间函数
	Using                    // USING 表达式：self；禁止 user 与时间函数
)

func (m Mode) String() string {
	switch m {
	case RowFilter:
		return "行级条件"
	case RollupFilter:
		return "汇总过滤"
	}
	return "USING 表达式"
}

// Column 是字段对应的物理列。Type 为逻辑类型（第 5.5.4 节）。
type Column struct {
	Name string
	Type string
}

// UserValues 把 user.id / user.departments 作为绑定参数（或内联字面量）时的取值。
type UserValues struct {
	ID      string
	DeptIDs []string
}

// Options 控制翻译。
type Options struct {
	Mode Mode
	// Columns 把 self.<字段>（RowFilter、Using）或 child.<字段>（RollupFilter）映射到物理列。
	Columns func(field string) (Column, bool)
	// Alias 是列的表别名，例如 "t"；空串表示直接引用列（USING、RLS 策略）。
	Alias string
	// AppKey 是存储键 <sk>（正式版为应用 key，测试环境为 <key>_test，第 3.9 节），用于 round(x, n) 的翻译目标 app_<sk>_sys.round_half_even。
	AppKey string
	// TimeZone 是应用时区（IANA 名），today() 等日期函数使用，不依赖会话 TimeZone。
	TimeZone string
	// Inline 为 true 时字面量内联为带类型转换的 SQL 字面量（USING、汇总函数、RLS 策略 DDL），
	// 否则为绑定参数。
	Inline bool
	// User 非空时 user.id / user.departments 取其值（绑定参数或内联）；为空时使用第 8.10 节的
	// 会话变量表达式（U、D）。
	User *UserValues
	// ArgOffset 是绑定参数编号的起点：第一个参数为 $(ArgOffset+1)。
	ArgOffset int
}

// Fragment 是翻译结果：SQL 片段与绑定参数。
type Fragment struct {
	SQL  string
	Args []any
}

// 第 8.10 节：RLS 中的会话变量表达式。
var (
	SessionUserID  = "nullif(current_setting('" + brand.SessionVar("user_id") + "', true), '')::uuid"
	SessionDeptIDs = "coalesce(nullif(current_setting('" + brand.SessionVar("dept_ids") + "', true), ''), '{}')::uuid[]"
)

var (
	reAlias  = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
	reAppKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
	reTZ     = regexp.MustCompile(`^[A-Za-z0-9_/+\-]{1,64}$`)
)

// Check 检查表达式属于 mode 的可翻译子集（DSL 校验第 6 步）。字段按声明的记录映射为同名列。
func Check(p *expr.Program, mode Mode) error {
	d := p.Decls()
	rec := d.Self
	if mode == RollupFilter {
		rec = d.Child
	}
	_, err := Translate(p, Options{
		Mode: mode, AppKey: "app", TimeZone: "UTC", Inline: mode != RowFilter,
		Columns: func(f string) (Column, bool) {
			if rec == nil {
				return Column{}, false
			}
			for _, x := range rec.Fields {
				if x.Name == f {
					return Column{Name: f, Type: x.Type}, true
				}
			}
			return Column{}, false
		},
	})
	return err
}

// Translate 把编译后的表达式翻译为 SQL 片段。
func Translate(p *expr.Program, o Options) (Fragment, error) {
	if o.Alias != "" && !reAlias.MatchString(o.Alias) {
		return Fragment{}, fmt.Errorf("非法的表别名 %q", o.Alias)
	}
	if o.TimeZone == "" {
		o.TimeZone = "UTC"
	}
	if !reTZ.MatchString(o.TimeZone) {
		return Fragment{}, fmt.Errorf("非法的时区 %q", o.TimeZone)
	}
	if _, err := time.LoadLocation(o.TimeZone); err != nil {
		return Fragment{}, fmt.Errorf("非法的时区 %q：%w", o.TimeZone, err)
	}
	if o.Columns == nil {
		return Fragment{}, fmt.Errorf("缺少列映射回调")
	}
	a := p.AST().NativeRep()
	tr := &translator{o: o, info: a.SourceInfo()}
	n, err := tr.expr(a.Expr())
	if err != nil {
		return Fragment{}, err
	}
	if o.Mode != Using && n.t != tBool {
		return Fragment{}, tr.errAt(a.Expr(), "%s的结果必须是 bool", o.Mode)
	}
	n = tr.materialize(n)
	return Fragment{SQL: n.sql, Args: tr.args}, nil
}

// sqlType 是翻译过程中跟踪的 SQL 类型。
type sqlType int

const (
	tText sqlType = iota
	tUUID
	tTime
	tInt
	tNum
	tBool
	tTimestamptz
	tDate
	tTextArr
	tUUIDArr
)

// bounded: 只读常量表，初始化后不再写入。
var castName = map[sqlType]string{
	tText: "text", tUUID: "uuid", tTime: "time", tInt: "bigint", tNum: "numeric", tBool: "boolean",
	tTimestamptz: "timestamptz", tDate: "date", tTextArr: "text[]", tUUIDArr: "uuid[]",
}

// node 是一个已翻译的子表达式。lit 非空表示尚未落地的字面量（类型可按对端调整）。
type node struct {
	sql   string
	t     sqlType
	lit   *literal
	today bool // today() 的 date 形式
}

type literal struct {
	v any // string、int64、float64、bool
}

type translator struct {
	o    Options
	info *ast.SourceInfo
	args []any
}

func (tr *translator) errAt(e ast.Expr, format string, a ...any) error {
	loc := tr.info.GetStartLocation(e.ID())
	line, col := loc.Line(), loc.Column()+1
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	return &expr.CompileError{Issues: []expr.Issue{{Line: line, Column: col,
		Message: fmt.Sprintf(format, a...) + "（第 8.6 节可翻译子集）"}}}
}

func (tr *translator) column(c Column) string {
	id := pgx.Identifier{c.Name}.Sanitize()
	if reAlias.MatchString(c.Name) {
		id = c.Name
	}
	if tr.o.Alias == "" {
		return id
	}
	return tr.o.Alias + "." + id
}

func (tr *translator) tz() string { return "'" + tr.o.TimeZone + "'" }

// materialize 把字面量落地为参数或内联字面量。
func (tr *translator) materialize(n node) node {
	if n.lit == nil {
		return n
	}
	t := n.t
	if tr.o.Inline {
		n.sql = inlineLiteral(n.lit.v, t)
	} else {
		v := n.lit.v
		if f, ok := v.(float64); ok {
			v = strconv.FormatFloat(f, 'g', -1, 64)
		}
		tr.args = append(tr.args, v)
		n.sql = fmt.Sprintf("$%d::%s", tr.o.ArgOffset+len(tr.args), castName[t])
	}
	n.lit = nil
	return n
}

func inlineLiteral(v any, t sqlType) string {
	switch x := v.(type) {
	case bool:
		return strconv.FormatBool(x)
	case int64:
		return strconv.FormatInt(x, 10) + "::bigint"
	case float64:
		return "'" + strconv.FormatFloat(x, 'g', -1, 64) + "'::numeric"
	case string:
		return quote(x) + "::" + castName[t]
	}
	return "NULL"
}

// quote 返回 SQL 字符串字面量；含反斜杠时用 E” 形式，不依赖 standard_conforming_strings。
func quote(s string) string {
	s = strings.ReplaceAll(s, "'", "''")
	if strings.Contains(s, `\`) {
		return "E'" + strings.ReplaceAll(s, `\`, `\\`) + "'"
	}
	return "'" + s + "'"
}

// coerce 把 n 调整为可与 peer 比较的形式：字符串字面量可转为 uuid / time；date 与 timestamptz 混用时
// date 按应用时区转换为当日 00:00 的 timestamptz。
func (tr *translator) coerce(n node, peer sqlType) node {
	if n.lit != nil {
		if _, ok := n.lit.v.(string); ok && (peer == tUUID || peer == tTime) {
			n.t = peer
		}
		return n
	}
	if n.t == tDate && peer == tTimestamptz {
		if n.today {
			return node{sql: "(date_trunc('day', now() AT TIME ZONE " + tr.tz() + ") AT TIME ZONE " + tr.tz() + ")", t: tTimestamptz}
		}
		return node{sql: "((" + n.sql + ")::timestamp AT TIME ZONE " + tr.tz() + ")", t: tTimestamptz}
	}
	return n
}

// asLocalDate 返回应用时区中的日期。
func (tr *translator) asLocalDate(n node) string {
	if n.t == tDate {
		return n.sql
	}
	return "(" + n.sql + " AT TIME ZONE " + tr.tz() + ")::date"
}

func fnName(f string) string {
	if strings.HasPrefix(f, "_") || strings.HasPrefix(f, "!") || strings.HasPrefix(f, "-") || strings.HasPrefix(f, "@") {
		if d, ok := operators.FindReverse(f); ok && d != "" {
			return d
		}
		return strings.Trim(f, "_@")
	}
	return f
}

func (tr *translator) expr(e ast.Expr) (node, error) {
	switch e.Kind() {
	case ast.LiteralKind:
		return tr.literal(e)
	case ast.SelectKind:
		return tr.selectExpr(e)
	case ast.IdentKind:
		switch name := e.AsIdent(); name {
		case "now":
			return node{}, tr.errAt(e, "now 不能翻译为 SQL，请使用 today()")
		default:
			return node{}, tr.errAt(e, "不能直接使用变量 %s，只能访问其字段", name)
		}
	case ast.CallKind:
		return tr.call(e)
	case ast.ListKind:
		return node{}, tr.errAt(e, "列表字面量只能用于 x in [a, b]")
	case ast.ComprehensionKind:
		return node{}, tr.errAt(e, "宏（all、exists、exists_one、map、filter）不在可翻译子集中")
	}
	return node{}, tr.errAt(e, "map 与对象字面量不在可翻译子集中")
}

func (tr *translator) literal(e ast.Expr) (node, error) {
	switch v := e.AsLiteral().(type) {
	case types.String:
		if strings.ContainsRune(string(v), 0) {
			return node{}, tr.errAt(e, "字符串里不能含 NUL 字符（\\x00），数据库文本不支持")
		}
		return node{t: tText, lit: &literal{string(v)}}, nil
	case types.Int:
		return node{t: tInt, lit: &literal{int64(v)}}, nil
	case types.Double:
		f := float64(v)
		if f != f || f > 1e300 || f < -1e300 {
			return node{}, tr.errAt(e, "数值字面量超出范围")
		}
		return node{t: tNum, lit: &literal{f}}, nil
	case types.Bool:
		return node{t: tBool, lit: &literal{bool(v)}}, nil
	case types.Null:
		return node{}, tr.errAt(e, "null 不能用于判断空值，请改用 has(self.x) / !has(self.x)")
	}
	return node{}, tr.errAt(e, "不支持的字面量类型")
}

func (tr *translator) colType(e ast.Expr, c Column) (sqlType, error) {
	switch c.Type {
	case "text", "longtext", "richtext", "enum", "email", "phone", "url", "autonumber":
		return tText, nil
	case "integer":
		return tInt, nil
	case "decimal", "money", "percent":
		return tNum, nil
	case "boolean":
		return tBool, nil
	case "date":
		return tDate, nil
	case "datetime":
		return tTimestamptz, nil
	case "time":
		return tTime, nil
	case "user", "department", "ref", "file":
		return tUUID, nil
	case "multienum":
		return tTextArr, nil
	case "multiuser":
		return tUUIDArr, nil
	}
	return 0, tr.errAt(e, "%s 类型的字段不能用于 SQL 翻译", c.Type)
}

func (tr *translator) selectExpr(e ast.Expr) (node, error) {
	s := e.AsSelect()
	op := s.Operand()
	if op.Kind() != ast.IdentKind {
		return node{}, tr.errAt(e, "不支持嵌套字段访问（跨对象访问、json 字段）")
	}
	switch v := op.AsIdent(); v {
	case "self", "child":
		if (v == "self") != (tr.o.Mode != RollupFilter) {
			return node{}, tr.errAt(e, "%s不能使用 %s", tr.o.Mode, v)
		}
		c, ok := tr.o.Columns(s.FieldName())
		if !ok {
			return node{}, tr.errAt(e, "字段 %s 没有对应的列", s.FieldName())
		}
		t, err := tr.colType(e, c)
		if err != nil {
			return node{}, err
		}
		col := tr.column(c)
		if s.IsTestOnly() {
			return node{sql: "(" + col + " IS NOT NULL)", t: tBool}, nil
		}
		return node{sql: col, t: t}, nil
	case "user":
		if tr.o.Mode != RowFilter {
			return node{}, tr.errAt(e, "%s不能使用 user", tr.o.Mode)
		}
		switch s.FieldName() {
		case "id":
			if tr.o.User != nil {
				return node{t: tUUID, lit: &literal{tr.o.User.ID}}, nil
			}
			return node{sql: SessionUserID, t: tUUID}, nil
		case "departments":
			if u := tr.o.User; u != nil {
				return tr.userDepts(u), nil
			}
			return node{sql: SessionDeptIDs, t: tUUIDArr}, nil
		}
		return node{}, tr.errAt(e, "user.%s 不在可翻译子集中（只支持 user.id、user.departments）", s.FieldName())
	}
	return node{}, tr.errAt(e, "变量 %s 不在可翻译子集中", op.AsIdent())
}

func (tr *translator) userDepts(u *UserValues) node {
	ids := u.DeptIDs
	if ids == nil {
		ids = []string{}
	}
	if tr.o.Inline {
		q := make([]string, len(ids))
		for i, d := range ids {
			q[i] = quote(d)
		}
		return node{sql: "ARRAY[" + strings.Join(q, ", ") + "]::uuid[]", t: tUUIDArr}
	}
	tr.args = append(tr.args, ids)
	return node{sql: fmt.Sprintf("$%d::uuid[]", tr.o.ArgOffset+len(tr.args)), t: tUUIDArr}
}

// bounded: 只读常量表，初始化后不再写入。
var cmpOps = map[string]string{
	operators.Equals: "=", operators.NotEquals: "<>", operators.Less: "<", operators.LessEquals: "<=",
	operators.Greater: ">", operators.GreaterEquals: ">=",
}

// bounded: 只读常量表，初始化后不再写入。
var arithOps = map[string]string{
	operators.Add: "+", operators.Subtract: "-", operators.Multiply: "*", operators.Divide: "/",
}

func (tr *translator) call(e ast.Expr) (node, error) {
	c := e.AsCall()
	fn := c.FunctionName()
	args := c.Args()
	if c.IsMemberFunction() {
		args = append([]ast.Expr{c.Target()}, args...)
	}
	switch fn {
	case operators.LogicalAnd, operators.LogicalOr:
		l, err := tr.boolArg(args[0])
		if err != nil {
			return node{}, err
		}
		r, err := tr.boolArg(args[1])
		if err != nil {
			return node{}, err
		}
		op := " AND "
		if fn == operators.LogicalOr {
			op = " OR "
		}
		return node{sql: "(" + l.sql + op + r.sql + ")", t: tBool}, nil
	case operators.LogicalNot:
		if a := args[0]; a.Kind() == ast.SelectKind && a.AsSelect().IsTestOnly() {
			n, err := tr.selectExpr(a)
			if err != nil {
				return node{}, err
			}
			return node{sql: strings.TrimSuffix(n.sql, " IS NOT NULL)") + " IS NULL)", t: tBool}, nil
		}
		x, err := tr.boolArg(args[0])
		if err != nil {
			return node{}, err
		}
		return node{sql: "(NOT " + x.sql + ")", t: tBool}, nil
	case operators.Negate:
		x, err := tr.expr(args[0])
		if err != nil {
			return node{}, err
		}
		if x.t != tInt && x.t != tNum {
			return node{}, tr.errAt(e, "取负只支持数值")
		}
		if x.lit != nil {
			switch v := x.lit.v.(type) {
			case int64:
				if v == math.MinInt64 {
					return node{}, tr.errAt(e, "整数常量取负溢出")
				}
				x.lit.v = -v
			case float64:
				x.lit.v = -v
			}
			return x, nil
		}
		if x.t == tInt {
			return node{sql: intChecked("- (" + x.sql + ")::numeric"), t: tInt}, nil
		}
		return node{sql: "(- " + x.sql + ")", t: x.t}, nil
	case operators.In:
		return tr.in(e, args[0], args[1])
	case overloads.StartsWith, overloads.EndsWith, overloads.Contains:
		return tr.like(e, fn, args[0], args[1])
	case overloads.Size:
		return tr.size(e, args[0])
	case "round":
		return tr.round(e, args)
	case "today", "addDays", "daysBetween", "isSubordinateOf", "inDepartment", "deptUnder":
		if tr.o.Mode != RowFilter {
			return node{}, tr.errAt(e, "%s不能使用 %s()", tr.o.Mode, fn)
		}
		return tr.rowFunc(e, fn, args)
	}
	if op, ok := cmpOps[fn]; ok {
		return tr.compare(e, op, args[0], args[1])
	}
	if op, ok := arithOps[fn]; ok {
		return tr.arith(e, op, args[0], args[1])
	}
	return node{}, tr.errAt(e, "函数或运算符 %s 不在可翻译子集中", fnName(fn))
}

func (tr *translator) boolArg(e ast.Expr) (node, error) {
	n, err := tr.expr(e)
	if err != nil {
		return node{}, err
	}
	if n.t != tBool {
		return node{}, tr.errAt(e, "逻辑运算的操作数必须是 bool")
	}
	return tr.materialize(n), nil
}

func isNullLit(e ast.Expr) bool {
	if e.Kind() != ast.LiteralKind {
		return false
	}
	_, ok := e.AsLiteral().(types.Null)
	return ok
}

// operands 翻译二元运算的两侧并统一类型。
func (tr *translator) operands(a, b ast.Expr) (node, node, error) {
	l, err := tr.expr(a)
	if err != nil {
		return node{}, node{}, err
	}
	r, err := tr.expr(b)
	if err != nil {
		return node{}, node{}, err
	}
	l, r = tr.coerce(l, r.t), tr.coerce(r, l.t)
	return tr.materialize(l), tr.materialize(r), nil
}

func (tr *translator) compare(e ast.Expr, op string, a, b ast.Expr) (node, error) {
	if isNullLit(a) || isNullLit(b) {
		return node{}, tr.errAt(e, "不能与 null 比较：值为 NULL 的字段不出现在 self 中，请改用 has(self.x) / !has(self.x)")
	}
	if a.Kind() == ast.ListKind || b.Kind() == ast.ListKind {
		return node{}, tr.errAt(e, "列表不能直接比较")
	}
	l, r, err := tr.operands(a, b)
	if err != nil {
		return node{}, err
	}
	if l.t == tTextArr || l.t == tUUIDArr || r.t == tTextArr || r.t == tUUIDArr {
		return node{}, tr.errAt(e, "多值字段（列表）不能直接比较")
	}
	ls := l.sql
	if l.t == tText && op != "=" && op != "<>" {
		// CEL 按 Unicode 码点比较字符串，与排序规则无关
		ls += ` COLLATE "C"`
	}
	return node{sql: "(" + ls + " " + op + " " + r.sql + ")", t: tBool}, nil
}

func (tr *translator) arith(e ast.Expr, op string, a, b ast.Expr) (node, error) {
	l, r, err := tr.operands(a, b)
	if err != nil {
		return node{}, err
	}
	if (l.t != tInt && l.t != tNum) || (r.t != tInt && r.t != tNum) {
		return node{}, tr.errAt(e, "%s 只支持数值运算", op)
	}
	if l.t == tInt && r.t == tInt {
		// 整数运算在 numeric 中计算，结果超出 bigint 范围时为 NULL：CEL 中整数溢出是求值错误，
		// 而 bigint 溢出会让整条语句报错。除以零同样为 NULL。div 向零截断，与 CEL 一致。
		if op == "/" {
			return node{sql: intChecked("div((" + l.sql + ")::numeric, nullif(" + r.sql + ", 0))"), t: tInt}, nil
		}
		return node{sql: intChecked("(" + l.sql + ")::numeric " + op + " " + r.sql), t: tInt}, nil
	}
	if op == "/" {
		// CEL 中 double 除以零得到 ±Inf / NaN；SQL 中以 NULL 表示，避免语句报错（第 8.6 节）
		return node{sql: "(" + l.sql + " / nullif(" + r.sql + ", 0))", t: tNum}, nil
	}
	return node{sql: "(" + l.sql + " " + op + " " + r.sql + ")", t: tNum}, nil
}

// intChecked 把 numeric 形式的整数运算结果转换为 bigint，超出 bigint 范围时为 NULL。
// greatest / least 忽略 NULL，两层 nullif 再把夹到边界外的值与 NULL 输入都还原为 NULL。
func intChecked(numeric string) string {
	return "(nullif(nullif(least(greatest(" + numeric + ", -9223372036854775809), 9223372036854775808), 9223372036854775808), -9223372036854775809)::bigint)"
}

func (tr *translator) in(e ast.Expr, a, b ast.Expr) (node, error) {
	x, err := tr.expr(a)
	if err != nil {
		return node{}, err
	}
	if b.Kind() == ast.ListKind {
		elems := b.AsList().Elements()
		if len(elems) == 0 {
			return node{sql: "false", t: tBool}, nil
		}
		var items []string
		var et sqlType = x.t
		var ns []node
		for _, el := range elems {
			n, err := tr.expr(el)
			if err != nil {
				return node{}, err
			}
			ns = append(ns, n)
			if n.lit == nil {
				et = n.t
			}
		}
		x = tr.materialize(tr.coerce(x, et))
		for _, n := range ns {
			n = tr.materialize(tr.coerce(n, x.t))
			items = append(items, n.sql)
		}
		return node{sql: "(" + x.sql + " = ANY(ARRAY[" + strings.Join(items, ", ") + "]))", t: tBool}, nil
	}
	r, err := tr.expr(b)
	if err != nil {
		return node{}, err
	}
	if r.t != tTextArr && r.t != tUUIDArr {
		return node{}, tr.errAt(e, "in 的右侧只能是列表字面量、多值字段或 user.departments")
	}
	if tr.o.Mode == RollupFilter {
		return node{}, tr.errAt(e, "x in <多值字段> 不能用于汇总过滤")
	}
	et := tText
	if r.t == tUUIDArr {
		et = tUUID
	}
	x = tr.materialize(tr.coerce(x, et))
	return node{sql: "(" + x.sql + " = ANY(" + r.sql + "))", t: tBool}, nil
}

const likeEscape = ` ESCAPE E'\\'`

func (tr *translator) textOperand(e ast.Expr) (node, error) {
	n, err := tr.expr(e)
	if err != nil {
		return node{}, err
	}
	switch n.t {
	case tText:
	case tUUID, tTime:
		if n.lit == nil {
			n.sql = "(" + n.sql + ")::text"
		}
		n.t = tText
	default:
		return node{}, tr.errAt(e, "字符串函数只支持文本字段")
	}
	return n, nil
}

func (tr *translator) like(e ast.Expr, fn string, a, b ast.Expr) (node, error) {
	s, err := tr.textOperand(a)
	if err != nil {
		return node{}, err
	}
	s = tr.materialize(s)
	p, err := tr.textOperand(b)
	if err != nil {
		return node{}, err
	}
	var pat string
	if p.lit != nil {
		v := store.EscapeLike(p.lit.v.(string))
		switch fn {
		case overloads.StartsWith:
			v += "%"
		case overloads.EndsWith:
			v = "%" + v
		default:
			v = "%" + v + "%"
		}
		pat = tr.materialize(node{t: tText, lit: &literal{v}}).sql
	} else {
		esc := "replace(replace(replace(" + p.sql + `, E'\\', E'\\\\'), '%', E'\\%'), '_', E'\\_')`
		switch fn {
		case overloads.StartsWith:
			pat = "(" + esc + " || '%')"
		case overloads.EndsWith:
			pat = "('%' || " + esc + ")"
		default:
			pat = "('%' || " + esc + " || '%')"
		}
	}
	return node{sql: "(" + s.sql + " LIKE " + pat + likeEscape + ")", t: tBool}, nil
}

func (tr *translator) size(e ast.Expr, a ast.Expr) (node, error) {
	x, err := tr.expr(a)
	if err != nil {
		return node{}, err
	}
	if x.lit != nil {
		return node{}, tr.errAt(e, "size() 只支持字段")
	}
	switch x.t {
	case tText:
		return node{sql: "char_length(" + x.sql + ")", t: tInt}, nil
	case tTextArr, tUUIDArr:
		return node{sql: "cardinality(" + x.sql + ")", t: tInt}, nil
	}
	return node{}, tr.errAt(e, "size() 只支持文本字段与多值字段")
}

func (tr *translator) round(e ast.Expr, args []ast.Expr) (node, error) {
	if !reAppKey.MatchString(tr.o.AppKey) {
		return node{}, fmt.Errorf("非法的应用 key %q", tr.o.AppKey)
	}
	x, err := tr.expr(args[0])
	if err != nil {
		return node{}, err
	}
	x = tr.materialize(x)
	n := args[1]
	if n.Kind() != ast.LiteralKind {
		return node{}, tr.errAt(e, "round(x, n) 的 n 必须是整数常量")
	}
	digits, ok := n.AsLiteral().(types.Int)
	if !ok {
		return node{}, tr.errAt(e, "round(x, n) 的 n 必须是整数常量")
	}
	return node{sql: fmt.Sprintf("app_%s_sys.round_half_even((%s)::numeric, %d)", tr.o.AppKey, x.sql, int64(digits)), t: tNum}, nil
}

func (tr *translator) rowFunc(e ast.Expr, fn string, args []ast.Expr) (node, error) {
	if fn == "today" {
		return node{sql: "(now() AT TIME ZONE " + tr.tz() + ")::date", t: tDate, today: true}, nil
	}
	a, err := tr.expr(args[0])
	if err != nil {
		return node{}, err
	}
	b, err := tr.expr(args[1])
	if err != nil {
		return node{}, err
	}
	switch fn {
	case "addDays":
		b = tr.materialize(b)
		// 天数超出 ±1000000 时 CEL 求值出错（与 Go 实现一致），SQL 中为 NULL
		n := "(nullif(nullif(least(greatest(" + b.sql + ", -1000001), 1000001), 1000001), -1000001)::int)"
		if a.t == tDate {
			return node{sql: "(" + a.sql + " + " + n + ")", t: tDate}, nil
		}
		return node{sql: "(((" + a.sql + " AT TIME ZONE " + tr.tz() + ") + " + n + " * interval '1 day') AT TIME ZONE " + tr.tz() + ")", t: tTimestamptz}, nil
	case "daysBetween":
		return node{sql: "((" + tr.asLocalDate(b) + " - " + tr.asLocalDate(a) + "))::bigint", t: tInt}, nil
	}
	a = tr.materialize(tr.coerce(a, tUUID))
	b = tr.materialize(tr.coerce(b, tUUID))
	if a.t != tUUID || b.t != tUUID {
		return node{}, tr.errAt(e, "%s() 的参数必须是用户或部门 ID", fn)
	}
	if fn == "deptUnder" { // 部门本身或其下级（ADR-077）：闭包表含 depth = 0 的自身行
		return node{sql: "((" + a.sql + ", " + b.sql + ") IN (SELECT dc.descendant_id, dc.ancestor_id FROM platform.department_closure dc))", t: tBool}, nil
	}
	if fn == "isSubordinateOf" {
		return node{sql: "((" + a.sql + ", " + b.sql + ") IN (SELECT uc.descendant_id, uc.ancestor_id FROM platform.user_closure uc WHERE uc.depth > 0))", t: tBool}, nil
	}
	return node{sql: "((" + a.sql + ", " + b.sql + ") IN (SELECT ud.user_id, dc.ancestor_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id))", t: tBool}, nil
}

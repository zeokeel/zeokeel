package sqlgen

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr"
)

var shanghai, _ = time.LoadLocation("Asia/Shanghai")

var testRecord = &expr.Record{Name: "deal", Fields: append(expr.SystemFields(),
	expr.Field{Name: "name", Type: "text", MaxLength: 50},
	expr.Field{Name: "amount", Type: "money"},
	expr.Field{Name: "qty", Type: "integer"},
	expr.Field{Name: "stage", Type: "enum", MaxLength: 50},
	expr.Field{Name: "ok", Type: "boolean"},
	expr.Field{Name: "tags", Type: "multienum"},
	expr.Field{Name: "members", Type: "multiuser"},
	expr.Field{Name: "close_date", Type: "date"},
	expr.Field{Name: "dt", Type: "datetime"},
	expr.Field{Name: "at", Type: "time"},
	expr.Field{Name: "dept", Type: "department"},
	expr.Field{Name: "meta", Type: "json"},
	expr.Field{Name: "files", Type: "multifile"},
)}

// Columns 按字段名映射物理列（测试中加前缀，验证确实使用了回调）。
func columns(f string) (Column, bool) {
	for _, x := range testRecord.Fields {
		if x.Name == f {
			return Column{Name: "c_" + f, Type: x.Type}, true
		}
	}
	return Column{}, false
}

var engine = expr.NewEngine(expr.EngineOptions{})

func compile(t *testing.T, mode Mode, src string) *expr.Program {
	t.Helper()
	d := expr.FormulaDecls(testRecord)
	if mode == RollupFilter {
		d = expr.RollupFilterDecls(testRecord)
	}
	env, err := engine.Env(d, shanghai)
	if err != nil {
		t.Fatal(err)
	}
	p, err := env.Compile(src, expr.AnyResult)
	if err != nil {
		t.Fatalf("%q：%v", src, err)
	}
	return p
}

// chk 是整数运算的溢出检查形式：在 numeric 中计算，超出 bigint 范围时为 NULL。
func chk(x string) string {
	return "(nullif(nullif(least(greatest(" + x + ", -9223372036854775809), 9223372036854775808), 9223372036854775808), -9223372036854775809)::bigint)"
}

// days 是 addDays 天数的范围检查形式：超出 ±1000000 时为 NULL。
func days(x string) string {
	return "(nullif(nullif(least(greatest(" + x + ", -1000001), 1000001), 1000001), -1000001)::int)"
}

func opts(mode Mode) Options {
	o := Options{Mode: mode, Columns: columns, AppKey: "crm", TimeZone: "Asia/Shanghai"}
	switch mode {
	case RowFilter:
		o.Alias = "t"
	case RollupFilter:
		o.Alias = "c"
		o.Inline = true
	case Using:
		o.Inline = true
	}
	return o
}

func TestTranslateRowFilterBind(t *testing.T) {
	cases := []struct {
		src  string
		sql  string
		args []any
	}{
		{"self.amount > 100.5", "(t.c_amount > $1::numeric)", []any{"100.5"}},
		{"self.qty <= 3", "(t.c_qty <= $1::bigint)", []any{int64(3)}},
		{"self.name == 'a' && self.ok == true", "((t.c_name = $1::text) AND (t.c_ok = $2::boolean))", []any{"a", true}},
		{"self.name < 'b'", `(t.c_name COLLATE "C" < $1::text)`, []any{"b"}},
		{"self.name != 'a' || !self.ok", "((t.c_name <> $1::text) OR (NOT t.c_ok))", []any{"a"}},
		{"has(self.owner_id)", "(t.c_owner_id IS NOT NULL)", nil},
		{"!has(self.owner_id)", "(t.c_owner_id IS NULL)", nil},
		{"self.owner_id == user.id", "(t.c_owner_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid)", nil},
		{"self.owner_id == '0193b2c4-0000-7000-8000-000000000001'", "(t.c_owner_id = $1::uuid)", []any{"0193b2c4-0000-7000-8000-000000000001"}},
		{"self.dept in user.departments", "(t.c_dept = ANY(coalesce(nullif(current_setting('zeokeel.dept_ids', true), ''), '{}')::uuid[]))", nil},
		{"self.stage in ['a', 'b']", "(t.c_stage = ANY(ARRAY[$1::text, $2::text]))", []any{"a", "b"}},
		{"self.stage in []", "false", nil},
		{"'x' in self.tags", "($1::text = ANY(t.c_tags))", []any{"x"}},
		{"user.id in self.members", "(nullif(current_setting('zeokeel.user_id', true), '')::uuid = ANY(t.c_members))", nil},
		{"self.name.startsWith('a%_\\\\')", `(t.c_name LIKE $1::text ESCAPE E'\\')`, []any{`a\%\_\\%`}},
		{"self.name.endsWith('z')", `(t.c_name LIKE $1::text ESCAPE E'\\')`, []any{`%z`}},
		{"self.name.contains(self.stage)", `(t.c_name LIKE ('%' || replace(replace(replace(t.c_stage, E'\\', E'\\\\'), '%', E'\\%'), '_', E'\\_') || '%') ESCAPE E'\\')`, nil},
		{"size(self.name) > 3", "(char_length(t.c_name) > $1::bigint)", []any{int64(3)}},
		{"self.tags.size() == 0", "(cardinality(t.c_tags) = $1::bigint)", []any{int64(0)}},
		{"self.qty + 1 > self.qty * 2 - 3", "(" + chk("(t.c_qty)::numeric + $1::bigint") + " > " + chk("("+chk("(t.c_qty)::numeric * $2::bigint")+")::numeric - $3::bigint") + ")", []any{int64(1), int64(2), int64(3)}},
		{"self.qty / 2 == -self.qty", "(" + chk("div((t.c_qty)::numeric, nullif($1::bigint, 0))") + " = " + chk("- (t.c_qty)::numeric") + ")", []any{int64(2)}},
		{"self.amount / 2.0 > -self.amount", "((t.c_amount / nullif($1::numeric, 0)) > (- t.c_amount))", []any{"2"}},
		{"round(self.amount, 2) >= 1.0", "(app_crm_sys.round_half_even((t.c_amount)::numeric, 2) >= $1::numeric)", []any{"1"}},
		{"self.close_date < today()", "(t.c_close_date < (now() AT TIME ZONE 'Asia/Shanghai')::date)", nil},
		{"self.dt >= today()", "(t.c_dt >= (date_trunc('day', now() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai'))", nil},
		{"self.close_date <= addDays(today(), 7)", "(t.c_close_date <= ((now() AT TIME ZONE 'Asia/Shanghai')::date + " + days("$1::bigint") + "))", []any{int64(7)}},
		{"self.dt < addDays(self.dt, 1)", "(t.c_dt < (((t.c_dt AT TIME ZONE 'Asia/Shanghai') + " + days("$1::bigint") + " * interval '1 day') AT TIME ZONE 'Asia/Shanghai'))", []any{int64(1)}},
		{"daysBetween(self.close_date, today()) > 30", "((((now() AT TIME ZONE 'Asia/Shanghai')::date - t.c_close_date))::bigint > $1::bigint)", []any{int64(30)}},
		{"daysBetween(self.dt, self.close_date) == 0", "(((t.c_close_date - (t.c_dt AT TIME ZONE 'Asia/Shanghai')::date))::bigint = $1::bigint)", []any{int64(0)}},
		{"self.close_date == self.dt", "(((t.c_close_date)::timestamp AT TIME ZONE 'Asia/Shanghai') = t.c_dt)", nil},
		{"isSubordinateOf(self.owner_id, user.id)", "((t.c_owner_id, nullif(current_setting('zeokeel.user_id', true), '')::uuid) IN (SELECT uc.descendant_id, uc.ancestor_id FROM platform.user_closure uc WHERE uc.depth > 0))", nil},
		{"inDepartment(self.owner_id, self.dept)", "((t.c_owner_id, t.c_dept) IN (SELECT ud.user_id, dc.ancestor_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id))", nil},
		{"deptUnder(self.dept, self.dept)", "((t.c_dept, t.c_dept) IN (SELECT dc.descendant_id, dc.ancestor_id FROM platform.department_closure dc))", nil},
		{"self.at > '09:00:00'", "(t.c_at > $1::time)", []any{"09:00:00"}},
		{"self.owner_id.startsWith('0')", `((t.c_owner_id)::text LIKE $1::text ESCAPE E'\\')`, []any{"0%"}},
	}
	for _, c := range cases {
		f, err := Translate(compile(t, RowFilter, c.src), opts(RowFilter))
		if err != nil {
			t.Errorf("%q：%v", c.src, err)
			continue
		}
		if f.SQL != c.sql {
			t.Errorf("%q\n得到 %s\n期望 %s", c.src, f.SQL, c.sql)
		}
		if !reflect.DeepEqual(f.Args, c.args) {
			t.Errorf("%q：参数 %#v，期望 %#v", c.src, f.Args, c.args)
		}
	}
}

func TestTranslateInlineAndModes(t *testing.T) {
	cases := []struct {
		mode Mode
		src  string
		sql  string
	}{
		{Using, "self.amount * 100.0", "(c_amount * '100'::numeric)"},
		{Using, `has(self.name) && self.name != "it's"`, "((c_name IS NOT NULL) AND (c_name <> 'it''s'::text))"},
		{Using, `self.name == 'a\\b'`, `(c_name = E'a\\b'::text)`},
		{Using, "self.qty > -5 && self.ok == false", "((c_qty > -5::bigint) AND (c_ok = false))"},
		{Using, "round(self.amount, 0)", "app_crm_sys.round_half_even((c_amount)::numeric, 0)"},
		{Using, "'a' in self.tags", "('a'::text = ANY(c_tags))"},
		{RollupFilter, "child.amount > 0.0 && size(child.tags) > 0", "((c.c_amount > '0'::numeric) AND (cardinality(c.c_tags) > 0::bigint))"},
		{RollupFilter, "!has(child.owner_id) || child.stage in ['won']", "((c.c_owner_id IS NULL) OR (c.c_stage = ANY(ARRAY['won'::text])))"},
	}
	for _, c := range cases {
		f, err := Translate(compile(t, c.mode, c.src), opts(c.mode))
		if err != nil {
			t.Errorf("%q：%v", c.src, err)
			continue
		}
		if f.SQL != c.sql {
			t.Errorf("%q\n得到 %s\n期望 %s", c.src, f.SQL, c.sql)
		}
		if len(f.Args) != 0 {
			t.Errorf("%q：内联模式不应有参数 %v", c.src, f.Args)
		}
	}
}

func TestTranslateUserBinding(t *testing.T) {
	o := opts(RowFilter)
	o.User = &UserValues{ID: "u-1", DeptIDs: []string{"d-1"}}
	o.ArgOffset = 2
	f, err := Translate(compile(t, RowFilter, "self.owner_id == user.id || self.dept in user.departments || self.qty > 1"), o)
	if err != nil {
		t.Fatal(err)
	}
	want := "(((t.c_owner_id = $3::uuid) OR (t.c_dept = ANY($4::uuid[]))) OR (t.c_qty > $5::bigint))"
	if f.SQL != want || !reflect.DeepEqual(f.Args, []any{"u-1", []string{"d-1"}, int64(1)}) {
		t.Fatalf("%s %#v", f.SQL, f.Args)
	}
}

func TestTranslateRejects(t *testing.T) {
	cases := []struct {
		mode Mode
		src  string
		msg  string
	}{
		{RowFilter, "self.tags.exists(x, x == 'a')", "宏"},
		{RowFilter, "self.name.matches('a')", "matches"},
		{RowFilter, "user.hasRole('admin')", "hasRole"},
		{RowFilter, "self.meta.k == 1", "json"},
		{RowFilter, "size(self.files) > 0", "multifile"},
		{RowFilter, "self.dt < now", "now"},
		{RowFilter, "self.name + 'x' == 'ax'", "数值"},
		{RowFilter, "self.qty % 2 == 0", "%"},
		{RowFilter, "self.tags == ['a']", "列表"},
		{RowFilter, "user.roles.size() > 0", "user.roles"},
		{RowFilter, "dyn(self.meta) == null", "has("},
		{RowFilter, "round(self.amount, self.qty) > 1.0", "常量"},
		{RowFilter, "self.dt > timestamp('2026-01-01T00:00:00Z')", "timestamp"},
		{RowFilter, "self.name", "bool"},
		{RowFilter, "self.qty > -(-9223372036854775808)", "溢出"},
		{Using, "self.owner_id == user.id", "user"},
		{Using, "self.close_date < today()", "today"},
		{RollupFilter, "child.owner_id == user.id", "user"},
		{RollupFilter, "'a' in child.tags", "汇总过滤"},
		{RollupFilter, "isSubordinateOf(child.owner_id, 'x')", "isSubordinateOf"},
		// 工作日函数只在服务端内存求值，不能用于行级条件（ADR-090）
		{RowFilter, "isWorkday(self.close_date)", "isWorkday"},
		{RowFilter, "workdaysBetween(self.close_date, self.close_date) > 1", "workdaysBetween"},
		// PostgreSQL 文本不能含 NUL（夜间模糊测试 FuzzCELToSQL 发现）
		{RowFilter, "self.name != '\\x00'", "NUL"},
		{Using, "self.name != '\\x00'", "NUL"},
	}
	for _, c := range cases {
		_, err := Translate(compile(t, c.mode, c.src), opts(c.mode))
		var ce *expr.CompileError
		if !errors.As(err, &ce) {
			t.Errorf("%q：期望翻译错误，得到 %v", c.src, err)
			continue
		}
		if !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%q：错误 %q 不含 %q", c.src, err, c.msg)
		}
		if ce.Issues[0].Line < 1 || ce.Issues[0].Column < 1 {
			t.Errorf("%q：位置 %+v", c.src, ce.Issues[0])
		}
	}
}

func TestTranslateOptionsValidation(t *testing.T) {
	p := compile(t, RowFilter, "self.close_date < today()")
	o := opts(RowFilter)
	o.TimeZone = "Asia/Shanghai'; DROP TABLE x; --"
	if _, err := Translate(p, o); err == nil {
		t.Fatal("非法时区应报错")
	}
	o = opts(RowFilter)
	o.AppKey = "bad key"
	if _, err := Translate(compile(t, RowFilter, "round(self.amount, 1) > 1.0"), o); err == nil {
		t.Fatal("非法应用 key 应报错")
	}
	o = opts(RowFilter)
	o.Alias = "t; --"
	if _, err := Translate(p, o); err == nil {
		t.Fatal("非法别名应报错")
	}
	o = opts(RowFilter)
	o.Columns = func(string) (Column, bool) { return Column{}, false }
	if _, err := Translate(compile(t, RowFilter, "self.qty > 1"), o); err == nil {
		t.Fatal("列不存在应报错")
	}
	o = opts(RowFilter)
	o.Columns = func(f string) (Column, bool) { return Column{Name: `x"y`, Type: "integer"}, true }
	f, err := Translate(compile(t, RowFilter, "self.qty > 1"), o)
	if err != nil || !strings.Contains(f.SQL, `t."x""y"`) {
		t.Fatalf("列名应按标识符引用：%v %v", f.SQL, err)
	}
}

func TestCheck(t *testing.T) {
	if err := Check(compile(t, RowFilter, "self.qty > 1"), RowFilter); err != nil {
		t.Fatal(err)
	}
	if err := Check(compile(t, RowFilter, "self.tags.all(x, x != '')"), RowFilter); err == nil {
		t.Fatal("宏应拒绝")
	}
}

func exprFormulaDecls() expr.Decls { return expr.FormulaDecls(testRecord) }
func boolResult() expr.Result      { return expr.BoolResult }

func TestModeString(t *testing.T) {
	if RowFilter.String() != "行级条件" || RollupFilter.String() != "汇总过滤" || Using.String() != "USING 表达式" {
		t.Fatal("Mode.String")
	}
}

// 跨对象变量 ref / parent / children 不可翻译为 SQL（ADR-062、第 8.6 节）。
func TestCheckRejectsCrossObject(t *testing.T) {
	d := expr.RecordRuleDecls(testRecord, expr.OldSelfNone, expr.WithRefs(map[string]*expr.Record{"customer": testRecord}),
		expr.WithParent(testRecord), expr.WithChildren(map[string]*expr.Record{"lines": testRecord}))
	env, err := engine.Env(d, shanghai)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"ref.customer.qty > 1", "parent.qty > 1", "children.lines.size() > 0", "self.qty > 1 && has(ref.customer)"} {
		p, err := env.Compile(src, expr.BoolResult)
		if err != nil {
			t.Fatalf("%q：%v", src, err)
		}
		err = Check(p, RowFilter)
		if err == nil || !strings.Contains(err.Error(), "可翻译子集") {
			t.Errorf("%q：%v", src, err)
		}
	}
}

package conformance

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
	"github.com/zeokeel/zeokeel/test/pgtest"
)

// pgType 是逻辑类型的 PG 列类型（第 5.5.4 节）。
func pgType(logical string) string {
	switch logical {
	case "integer":
		return "bigint"
	case "decimal", "percent":
		return "numeric(18,6)"
	case "money":
		return "numeric(18,2)"
	case "boolean":
		return "boolean"
	case "date":
		return "date"
	case "datetime":
		return "timestamptz"
	case "time":
		return "time"
	case "user", "department", "ref", "file":
		return "uuid"
	case "multienum":
		return "text[]"
	case "multiuser":
		return "uuid[]"
	case "json":
		return "jsonb"
	}
	return "text"
}

// roundHalfEvenSQL 与第 6 章迁移引擎生成的函数相同。
const roundHalfEvenSQL = `
CREATE FUNCTION app_conf_sys.round_half_even(x numeric, n int) RETURNS numeric
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path = pg_catalog, pg_temp AS $$
  SELECT CASE
           WHEN abs(x * power(10::numeric, n) - trunc(x * power(10::numeric, n))) = 0.5
             THEN round((trunc(x * power(10::numeric, n))
                         + CASE WHEN trunc(x * power(10::numeric, n)) % 2 = 0 THEN 0 ELSE sign(x) END)
                        / power(10::numeric, n), greatest(n, 0))
           ELSE round(x, n)
         END
$$;`

func setupPG(t *testing.T, f *fixtures, o *org) *pgx.Conn {
	t.Helper()
	dsn := pgtest.NewDatabase(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	stmts := []string{
		"CREATE SCHEMA platform",
		"CREATE SCHEMA app_conf_sys",
		roundHalfEvenSQL,
		// 测试用：以会话变量固定 now()，使 today() 与 Go 端使用同一时刻
		"CREATE SCHEMA conf_clock",
		"CREATE FUNCTION conf_clock.now() RETURNS timestamptz LANGUAGE sql STABLE AS $$ SELECT current_setting('conf.now')::timestamptz $$",
		"CREATE TABLE platform.user_closure (ancestor_id uuid NOT NULL, descendant_id uuid NOT NULL, depth int NOT NULL, PRIMARY KEY (ancestor_id, descendant_id))",
		"CREATE TABLE platform.department_closure (ancestor_id uuid NOT NULL, descendant_id uuid NOT NULL, depth int NOT NULL, PRIMARY KEY (ancestor_id, descendant_id))",
		"CREATE TABLE platform.user_department (user_id uuid NOT NULL, dept_id uuid NOT NULL, is_primary boolean NOT NULL DEFAULT false, PRIMARY KEY (user_id, dept_id))",
	}
	for name, rec := range f.records {
		var cols []string
		for _, x := range rec.Fields {
			if x.Name == "id" {
				cols = append(cols, "id uuid PRIMARY KEY")
				continue
			}
			if x.Type == "multiref" || x.Type == "multifile" {
				continue // 不建列（中间表 / file_link，第 5.5.4 节）
			}
			cols = append(cols, pgx.Identifier{x.Name}.Sanitize()+" "+pgType(x.Type))
		}
		stmts = append(stmts, "CREATE TABLE "+pgx.Identifier{name}.Sanitize()+" ("+strings.Join(cols, ", ")+")")
	}
	for _, s := range stmts {
		if _, err := conn.Exec(ctx, s); err != nil {
			t.Fatalf("%s：%v", s, err)
		}
	}
	for k, d := range o.userClosure {
		if _, err := conn.Exec(ctx, "INSERT INTO platform.user_closure VALUES ($1, $2, $3)", k[0], k[1], d); err != nil {
			t.Fatal(err)
		}
	}
	for k, d := range o.deptClosure {
		if _, err := conn.Exec(ctx, "INSERT INTO platform.department_closure VALUES ($1, $2, $3)", k[0], k[1], d); err != nil {
			t.Fatal(err)
		}
	}
	for u, ds := range o.members {
		for _, d := range ds {
			if _, err := conn.Exec(ctx, "INSERT INTO platform.user_department VALUES ($1, $2, false)", u, d); err != nil {
				t.Fatal(err)
			}
		}
	}
	return conn
}

const rowID = "00000000-0000-0000-0000-00000000f001"

// insertRow 插入记录（JSON 表示，第 5.5.4 节）。
func insertRow(ctx context.Context, tx pgx.Tx, p *prepared, raw map[string]any) error {
	cols := []string{"id"}
	vals := []string{"$1::uuid"}
	args := []any{rowID}
	for _, k := range sortedKeys(raw) {
		v := raw[k]
		if v == nil || k == "id" {
			continue
		}
		var typ string
		for _, x := range p.rec.Fields {
			if x.Name == k {
				typ = x.Type
			}
		}
		switch x := v.(type) {
		case []any:
			ss := make([]string, len(x))
			for i, e := range x {
				ss[i] = fmt.Sprint(e)
			}
			v = ss
		case map[string]any:
			// json 字段不参与 SQL 用例
			continue
		default:
			v = fmt.Sprint(x)
		}
		args = append(args, v)
		cols = append(cols, pgx.Identifier{k}.Sanitize())
		cast := pgType(typ)
		if _, ok := v.([]string); !ok {
			vals = append(vals, fmt.Sprintf("$%d::text::%s", len(args), cast))
		} else {
			vals = append(vals, fmt.Sprintf("$%d::%s", len(args), cast))
		}
	}
	q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", pgx.Identifier{p.rec.Name}.Sanitize(), strings.Join(cols, ", "), strings.Join(vals, ", "))
	_, err := tx.Exec(ctx, q, args...)
	return err
}

func TestCELSQLConformance(t *testing.T) {
	f := loadFixtures(t)
	o := newOrg(f)
	cases := loadCases(t)
	conn := setupPG(t, f, o)
	ctx := context.Background()
	n := 0
	for _, c := range cases {
		if c.SQL == "" || c.SQLReject {
			continue
		}
		n++
		t.Run(c.file+"/"+c.Name, func(t *testing.T) {
			p := prepare(t, f, o, c)
			if p.cerr != nil {
				t.Fatalf("编译：%v", p.cerr)
			}
			goVal, goErr := p.eval()
			variants := []bool{false}
			if c.SQL == "row" {
				variants = []bool{false, true} // 查询编译器（绑定参数）与 RLS（内联 + 会话变量）
			}
			for _, rls := range variants {
				frag, err := sqlgen.Translate(p.prog, sqlOptions(c.SQL, p, rls))
				if err != nil {
					t.Fatalf("翻译：%v", err)
				}
				sqlVal, isNull, err := runSQL(ctx, conn, p, frag, rls)
				if err != nil {
					t.Fatalf("执行 SQL（rls=%t）%s：%v", rls, frag.SQL, err)
				}
				if err := compareSQL(p, goVal, goErr, sqlVal, isNull); err != nil {
					t.Fatalf("rls=%t SQL %s 参数 %v：%v", rls, frag.SQL, frag.Args, err)
				}
			}
		})
	}
	t.Logf("CEL → SQL 一致性用例 %d 条", n)
}

func runSQL(ctx context.Context, conn *pgx.Conn, p *prepared, frag sqlgen.Fragment, rls bool) (string, bool, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	u := p.act.User
	setup := []struct {
		q    string
		args []any
	}{
		{"SET LOCAL TimeZone = 'UTC'", nil},
		{"SET LOCAL search_path = conf_clock, pg_catalog, public", nil},
		{"SELECT set_config('conf.now', $1, true)", []any{p.now.Format(time.RFC3339Nano)}},
	}
	if rls {
		setup = append(setup,
			struct {
				q    string
				args []any
			}{"SELECT set_config('zeokeel.user_id', $1, true), set_config('zeokeel.dept_ids', $2, true)",
				[]any{u.ID, "{" + strings.Join(u.Departments, ",") + "}"}})
	}
	for _, s := range setup {
		if _, err := tx.Exec(ctx, s.q, s.args...); err != nil {
			return "", false, fmt.Errorf("%s：%w", s.q, err)
		}
	}
	raw := p.c.Self
	if p.c.SQL == "rollup" {
		raw = p.c.Child
	}
	m, _ := normalizeYAML(raw).(map[string]any)
	if err := insertRow(ctx, tx, p, m); err != nil {
		return "", false, fmt.Errorf("插入记录：%w", err)
	}
	table := pgx.Identifier{p.rec.Name}.Sanitize()
	var q string
	switch {
	case p.c.SQL == "using":
		q = fmt.Sprintf("SELECT (%s)::text FROM %s WHERE id = '%s'", frag.SQL, table, rowID)
	case p.c.SQL == "rollup":
		q = fmt.Sprintf("SELECT coalesce((%s), false)::text FROM %s c WHERE c.id = '%s'", frag.SQL, table, rowID)
	case rls:
		q = fmt.Sprintf("SELECT coalesce((%s), false)::text FROM %s WHERE id = '%s'", frag.SQL, table, rowID)
	default:
		q = fmt.Sprintf("SELECT coalesce((%s), false)::text FROM %s t WHERE t.id = '%s'", frag.SQL, table, rowID)
	}
	var s *string
	if err := tx.QueryRow(ctx, q, frag.Args...).Scan(&s); err != nil {
		return "", false, err
	}
	if s == nil {
		return "", true, nil
	}
	return *s, false, nil
}

// compareSQL 比对 SQL 结果与 Go 求值结果。行级条件、汇总过滤中求值出错视为 false；
// USING 中求值出错对应 NULL。
func compareSQL(p *prepared, goVal any, goErr error, sqlVal string, isNull bool) error {
	if p.c.SQL != "using" {
		want := false
		if goErr == nil {
			b, ok := goVal.(bool)
			if !ok {
				return fmt.Errorf("Go 结果不是 bool：%#v", goVal)
			}
			want = b
		}
		if sqlVal != strconv.FormatBool(want) {
			return fmt.Errorf("SQL 结果 %s，Go 结果 %v（错误 %v）", sqlVal, goVal, goErr)
		}
		return nil
	}
	if goErr != nil || goVal == nil {
		var ee *expr.EvalError
		if goErr != nil && !errors.As(goErr, &ee) {
			return goErr
		}
		if !isNull {
			return fmt.Errorf("Go 求值出错（%v），SQL 结果 %s 不是 NULL", goErr, sqlVal)
		}
		return nil
	}
	if isNull {
		return fmt.Errorf("SQL 结果为 NULL，Go 结果 %#v", goVal)
	}
	switch v := goVal.(type) {
	case bool:
		if sqlVal != strconv.FormatBool(v) {
			return fmt.Errorf("SQL %s，Go %v", sqlVal, v)
		}
	case int64:
		if sqlVal != strconv.FormatInt(v, 10) {
			return fmt.Errorf("SQL %s，Go %v", sqlVal, v)
		}
	case float64:
		sf, err := strconv.ParseFloat(sqlVal, 64)
		if err != nil || sf != v {
			return fmt.Errorf("SQL %s，Go %v", sqlVal, v)
		}
	case string:
		if sqlVal != v {
			return fmt.Errorf("SQL %q，Go %q", sqlVal, v)
		}
	case time.Time:
		if len(sqlVal) == len(time.DateOnly) {
			if sqlVal != v.In(p.loc).Format(time.DateOnly) {
				return fmt.Errorf("SQL %s，Go %v", sqlVal, v)
			}
			return nil
		}
		ts, err := time.Parse("2006-01-02 15:04:05.999999-07", sqlVal)
		if err != nil || !ts.Equal(v) {
			return fmt.Errorf("SQL %s，Go %v（%v）", sqlVal, v, err)
		}
	case []any:
		// 多值字段：PG 数组文本形式
		parts := make([]string, len(v))
		for i, e := range v {
			parts[i] = fmt.Sprint(e)
		}
		if sqlVal != "{"+strings.Join(parts, ",")+"}" {
			return fmt.Errorf("SQL %s，Go %v", sqlVal, v)
		}
	default:
		return fmt.Errorf("无法比对的 Go 结果类型 %T", goVal)
	}
	return nil
}

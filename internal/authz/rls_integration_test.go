package authz

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// itEnv 是 PG 19 上的一个测试应用：fixture DSL 的两张业务表（含 RLS 策略）、role_binding、record_share
// 以及组织数据。
type itEnv struct {
	env   *storetest.Env
	key   string
	names store.AppNames
	pol   *Policy
	subs  *Subjects
	users map[string]uuid.UUID // A M V N D X
	depts map[string]uuid.UUID // d1 d2(d1 的下级) d3
	recs  map[string]uuid.UUID // o1… c1…
}

func newITEnv(t *testing.T) *itEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, err := store.AppNamesFor(key)
	if err != nil {
		t.Fatal(err)
	}
	pol, err := Compile(CompileInput{App: crmApp(key), Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	e := &itEnv{env: env, key: key, names: names, pol: pol, subs: NewSubjects(env.Runtime, SubjectsOptions{}),
		users: map[string]uuid.UUID{}, depts: map[string]uuid.UUID{}, recs: map[string]uuid.UUID{}}
	e.seedOrg(t)
	sys := pgx.Identifier{names.SysSchema}.Sanitize()
	rw := pgx.Identifier{names.RWRole}.Sanitize()
	app := pgx.Identifier{names.Schema}.Sanitize()
	sysCols := `id uuid PRIMARY KEY, created_at timestamptz NOT NULL DEFAULT now(), created_by uuid NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(), updated_by uuid NOT NULL, owner_id uuid, row_version bigint NOT NULL DEFAULT 1,
  deleted_at timestamptz, deleted_by uuid, _calc_rev int NOT NULL DEFAULT 0`
	stmts := []string{
		`CREATE TABLE ` + sys + `.role_binding (
  role_id text NOT NULL, subject_type text NOT NULL, subject_id uuid NOT NULL,
  include_sub_departments boolean NOT NULL DEFAULT false, created_by uuid NOT NULL, created_at timestamptz NOT NULL,
  scope_dept_id uuid, scope_include_children boolean NOT NULL DEFAULT false)`,
		`CREATE UNIQUE INDEX ux_role_binding ON ` + sys + `.role_binding (role_id, subject_type, subject_id,
  (coalesce(scope_dept_id, '00000000-0000-0000-0000-000000000000'::uuid)))`,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ` + sys + `.role_binding TO ` + rw,
		`CREATE TABLE ` + sys + `.record_share (
  object_id text NOT NULL, record_id uuid NOT NULL, subject_type text NOT NULL, subject_id uuid NOT NULL, level text NOT NULL,
  shared_by uuid NOT NULL, expires_at timestamptz, created_at timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, subject_type, subject_id))`,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ` + sys + `.record_share TO ` + rw,
		`CREATE TABLE ` + app + `.customer (` + sysCols + `, name text, level text, phone text)`,
		`CREATE TABLE ` + app + `.opportunity (` + sysCols + `, name text, amount numeric(18,2), discount numeric(18,6),
  sales uuid, members uuid[], stage text, code text)`,
	}
	tps, err := pol.TablePolicies()
	if err != nil {
		t.Fatal(err)
	}
	for _, tp := range tps {
		stmts = append(stmts, tp.CreateSQL()...)
	}
	e.owner(t, stmts...)
	e.seedData(t)
	return e
}

// owner 以应用属主执行 DDL / 数据准备（BYPASSRLS）。
func (e *itEnv) owner(t *testing.T, stmts ...string) {
	t.Helper()
	err := store.MigratorTx(context.Background(), e.env.Migrator, store.MigratorTxOptions{Role: e.names.OwnerRole},
		func(ctx context.Context, tx pgx.Tx) error {
			for _, s := range stmts {
				if _, err := tx.Exec(ctx, s); err != nil {
					return errors.Join(err, errors.New(s))
				}
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
}

func (e *itEnv) superuser(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.env.SuperuserDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return fn(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
}

func (e *itEnv) seedOrg(t *testing.T) {
	for _, n := range []string{"A", "M", "V", "N", "D", "X"} {
		e.users[n] = uuid.Must(uuid.NewV7())
	}
	for _, n := range []string{"d1", "d2", "d3"} {
		e.depts[n] = uuid.Must(uuid.NewV7())
	}
	group := uuid.Must(uuid.NewV7())
	e.depts["g"] = group
	u, d := e.users, e.depts
	e.superuser(t, func(ctx context.Context, tx pgx.Tx) error {
		for n, id := range u {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at)
VALUES ($1, $2, $2, 'active', now(), now())`, id, "authz_"+n+"_"+id.String()[24:]); err != nil {
				return err
			}
		}
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO platform.department (id, parent_id, name, status) VALUES ($1, NULL, 'd1', 'active')`, []any{d["d1"]}},
			{`INSERT INTO platform.department (id, parent_id, name, status) VALUES ($1, $2, 'd2', 'active')`, []any{d["d2"], d["d1"]}},
			{`INSERT INTO platform.department (id, parent_id, name, status) VALUES ($1, NULL, 'd3', 'active')`, []any{d["d3"]}},
			{`INSERT INTO platform.department_closure VALUES ($1, $1, 0), ($2, $2, 0), ($3, $3, 0), ($1, $2, 1)`, []any{d["d1"], d["d2"], d["d3"]}},
			{`INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true), ($3, $4, true), ($5, $6, true)`,
				[]any{u["A"], d["d2"], u["M"], d["d1"], u["V"], d["d3"]}},
			{`INSERT INTO platform.user_closure VALUES ($1, $1, 0), ($2, $2, 0), ($1, $2, 1)`, []any{u["M"], u["A"]}},
			{`INSERT INTO platform.groups (id, name) VALUES ($1, 'sales-managers')`, []any{group}},
			{`INSERT INTO platform.group_member (group_id, user_id) VALUES ($1, $2)`, []any{group, u["M"]}},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				return errors.Join(err, errors.New(q.sql))
			}
		}
		return nil
	})
}

func (e *itEnv) seedData(t *testing.T) {
	ctx := context.Background()
	u, d := e.users, e.depts
	for _, n := range []string{"o1", "o2", "o3", "o4", "o5", "o6", "o7", "o8", "o9", "o10", "c1", "c2", "c3", "c4"} {
		e.recs[n] = uuid.Must(uuid.NewV7())
	}
	r := e.recs
	type opp struct {
		id, owner, creator any
		amount             any
		members            any
		sales              any
	}
	none := any(nil)
	opps := []opp{
		{r["o1"], u["A"], u["A"], none, none, none},
		{r["o2"], u["M"], u["M"], none, none, none},
		{r["o3"], u["X"], u["M"], none, none, none},
		{r["o4"], u["X"], u["X"], none, []uuid.UUID{u["M"]}, none},
		{r["o5"], u["X"], u["X"], "200000", []uuid.UUID{u["A"]}, none},
		{r["o6"], none, u["X"], none, none, u["M"]},
		{r["o7"], u["X"], u["X"], none, none, none},
		{r["o8"], u["X"], u["X"], none, none, none},
		{r["o9"], u["X"], u["X"], none, none, none},
		{r["o10"], u["X"], u["X"], "50000", []uuid.UUID{u["A"]}, none},
	}
	custs := [][3]any{{r["c1"], u["A"], "p1"}, {r["c2"], none, "p2"}, {r["c3"], u["M"], "p3"}, {r["c4"], u["X"], "p4"}}
	oppID, custID := e.pol.objects["opportunity"].ID, e.pol.objects["customer"].ID
	err := store.MigratorTx(ctx, e.env.Migrator, store.MigratorTxOptions{Role: e.names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		for _, o := range opps {
			if _, err := tx.Exec(ctx, `INSERT INTO `+e.pol.objects["opportunity"].Table+`
(id, created_by, updated_by, owner_id, name, amount, members, sales) VALUES ($1, $2, $2, $3, 'opp', $4, $5, $6)`,
				o.id, o.creator, o.owner, o.amount, o.members, o.sales); err != nil {
				return err
			}
		}
		for _, c := range custs {
			if _, err := tx.Exec(ctx, `INSERT INTO `+e.pol.objects["customer"].Table+`
(id, created_by, updated_by, owner_id, name, phone) VALUES ($1, $4, $4, $2, 'cust', $3)`, c[0], c[1], c[2], u["X"]); err != nil {
				return err
			}
		}
		sys := pgx.Identifier{e.names.SysSchema}.Sanitize()
		for _, s := range [][]any{
			{oppID, r["o7"], "user", u["A"], "read", nil},
			{oppID, r["o8"], "group", d["g"], "edit", "2000-01-01T00:00:00Z"},
			{oppID, r["o9"], "department", d["d2"], "edit", nil},
			{custID, r["c4"], "user", u["N"], "read", nil}, // N 没有 read 条目
		} {
			if _, err := tx.Exec(ctx, `INSERT INTO `+sys+`.record_share
(object_id, record_id, subject_type, subject_id, level, shared_by, expires_at, created_at) VALUES ($1, $2, $3, $4, $5, $4, $6, now())`, s...); err != nil {
				return err
			}
		}
		for _, b := range []struct {
			role, typ string
			subject   uuid.UUID
			sub       bool
		}{
			{roleSales, "user", u["A"], false},
			{roleManager, "group", d["g"], false},
			{roleViewer, "department", d["d3"], false},
			{roleBig, "department", d["d1"], true},
			{AdminRoleID, "user", u["D"], false},
		} {
			if _, err := tx.Exec(ctx, `INSERT INTO `+sys+`.role_binding
(role_id, subject_type, subject_id, include_sub_departments, created_by, created_at) VALUES ($1, $2, $3, $4, $5, now())`,
				b.role, b.typ, b.subject, b.sub, contract.SystemUserID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (e *itEnv) subject(t *testing.T, who string) Subject {
	t.Helper()
	id := contract.SystemUserID
	if who != "system" {
		id = e.users[who]
	}
	s, err := e.subs.Subject(context.Background(), e.key, id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// names 把记录 ID 转为测试中的名字并排序。
func (e *itEnv) nameOf(ids []uuid.UUID) []string {
	var out []string
	for _, id := range ids {
		for n, r := range e.recs {
			if r == id {
				out = append(out, n)
			}
		}
	}
	slices.Sort(out)
	return out
}

func (e *itEnv) rwTx(t *testing.T, sess store.Session, fn func(ctx context.Context, tx pgx.Tx) error) error {
	t.Helper()
	return store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: e.names.RWRole, Session: sess}, fn)
}

func collectIDs(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// viaCompiler 用查询编译器的读行谓词查询（以系统上下文执行，使 RLS 放行全部行，只看谓词本身）。
func (e *itEnv) viaCompiler(t *testing.T, s Subject, object string) []string {
	t.Helper()
	f, err := e.pol.ReadPredicate(s, object, "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	var ids []uuid.UUID
	err = e.rwTx(t, store.SystemSession("it"), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ids, err = collectIDs(ctx, tx, `SELECT t.id FROM `+e.pol.objects[object].Table+` t WHERE `+f.SQL, f.Args...)
		return err
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, f.SQL)
	}
	return e.nameOf(ids)
}

// viaRLS 不带谓词查询，只靠 RLS 策略（会话变量为 Subject）。
func (e *itEnv) viaRLS(t *testing.T, s Subject, object string) []string {
	t.Helper()
	var ids []uuid.UUID
	err := e.rwTx(t, SessionFor(s, "it"), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ids, err = collectIDs(ctx, tx, `SELECT id FROM `+e.pol.objects[object].Table)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return e.nameOf(ids)
}

func TestIntegrationSubjects(t *testing.T) {
	e := newITEnv(t)
	cases := []struct {
		who   string
		roles []string
		depts []string
	}{
		{"A", []string{roleSales, roleBig}, []string{"d2"}},   // 直接绑定 + 上级部门含下级的绑定
		{"M", []string{roleManager, roleBig}, []string{"d1"}}, // 用户组绑定 + 部门绑定
		{"V", []string{roleViewer}, []string{"d3"}},           // 部门绑定（不含下级）
		{"D", []string{AdminRoleID}, nil},
		{"N", nil, nil},
		{"system", []string{AdminRoleID}, nil},
	}
	for _, c := range cases {
		s := e.subject(t, c.who)
		roles := slices.Clone(c.roles)
		slices.Sort(roles)
		var depts []string
		for _, d := range c.depts {
			depts = append(depts, e.depts[d].String())
		}
		if !slices.Equal(s.RoleIDs, roles) || !slices.Equal(s.DeptIDs, depts) {
			t.Errorf("%s：roles=%v depts=%v", c.who, s.RoleIDs, s.DeptIDs)
		}
		if len(c.depts) == 1 && s.PrimaryDept != depts[0] {
			t.Errorf("%s：主部门 %q", c.who, s.PrimaryDept)
		}
	}
}

// 查询编译器谓词与 RLS 策略对同一数据给出相同的可见行集合（第 8.10 节）。
func TestIntegrationCompilerMatchesRLS(t *testing.T) {
	e := newITEnv(t)
	allOpp := []string{"o1", "o10", "o2", "o3", "o4", "o5", "o6", "o7", "o8", "o9"}
	allCust := []string{"c1", "c2", "c3", "c4"}
	cases := []struct {
		who    string
		object string
		want   []string
	}{
		// 销售只见自己的（owner）+ 大单（filter，经部门含下级绑定）+ 共享给本人 / 所在部门的；过期共享无效
		{"A", "opportunity", []string{"o1", "o5", "o7", "o9"}},
		// 经理：下属（subordinates）、本人创建、members、sales 字段
		{"M", "opportunity", []string{"o1", "o2", "o3", "o4", "o6"}},
		{"V", "opportunity", allOpp},
		{"D", "opportunity", allOpp}, // 应用 admin 见全部
		{"system", "opportunity", allOpp},
		{"N", "opportunity", nil},
		// 公海 filter（!has(owner_id)）与 owner
		{"A", "customer", []string{"c1", "c2"}},
		// department：负责人属于本部门及下级部门
		{"M", "customer", []string{"c1", "c3"}},
		{"D", "customer", allCust},
		{"system", "customer", allCust},
	}
	for _, c := range cases {
		t.Run(c.who+"/"+c.object, func(t *testing.T) {
			s := e.subject(t, c.who)
			comp := e.viaCompiler(t, s, c.object)
			rls := e.viaRLS(t, s, c.object)
			if !reflect.DeepEqual(comp, c.want) {
				t.Errorf("查询编译器：%v，期望 %v", comp, c.want)
			}
			if !reflect.DeepEqual(rls, c.want) {
				t.Errorf("RLS：%v，期望 %v", rls, c.want)
			}
		})
	}
	// 没有 read 条目的用户：共享给他的记录（c4）在查询编译器与 RLS 中都不可见（第 8.9 节、第 8.10 节）
	n := e.subject(t, "N")
	if got := e.viaCompiler(t, n, "customer"); got != nil {
		t.Fatalf("查询编译器：%v", got)
	}
	if got := e.viaRLS(t, n, "customer"); got != nil {
		t.Fatalf("RLS：%v", got)
	}
}

// 会话变量未设置时策略拒绝而不报错（第 8.10 节）。
func TestIntegrationRLSWithoutSession(t *testing.T) {
	e := newITEnv(t)
	ctx := context.Background()
	tx, err := e.env.Runtime.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+pgx.Identifier{e.names.RWRole}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+e.pol.objects["opportunity"].Table).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// 写入：USING 约束 UPDATE 能触及的行；"本事务中由当前用户写入的行" 使 RETURNING 可返回不在读范围内的新行。
func TestIntegrationRLSWrites(t *testing.T) {
	e := newITEnv(t)
	a := e.subject(t, "A")
	table := e.pol.objects["opportunity"].Table
	err := e.rwTx(t, SessionFor(a, "it"), func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE `+table+` SET name = 'x', updated_by = $1, updated_at = now() WHERE id = $2`, a.UserID, e.recs["o2"])
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 0 {
			t.Error("不可读的记录不应被更新")
		}
		// 转移负责人（assign）后新行不在 A 的读范围内，RETURNING 仍可返回
		var id uuid.UUID
		err = tx.QueryRow(ctx, `UPDATE `+table+` SET owner_id = $1, updated_by = $2, updated_at = now() WHERE id = $3
RETURNING old.id`, e.users["X"], a.UserID, e.recs["o1"]).Scan(&id)
		if err != nil || id != e.recs["o1"] {
			t.Errorf("assign RETURNING：%v", err)
		}
		// 新建他人负责的记录
		err = tx.QueryRow(ctx, `INSERT INTO `+table+` (id, created_by, updated_by, owner_id, name) VALUES ($1, $2, $2, $3, 'n') RETURNING id`,
			uuid.Must(uuid.NewV7()), a.UserID, e.users["X"]).Scan(&id)
		if err != nil {
			t.Errorf("INSERT RETURNING：%v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 不满足 "本事务由当前用户写入"（updated_by 不是当前用户）时 RETURNING 被策略拒绝
	err = e.rwTx(t, SessionFor(a, "it"), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+table+` (id, created_by, updated_by, owner_id, name) VALUES ($1, $2, $2, $2, 'n') RETURNING id`,
			uuid.Must(uuid.NewV7()), e.users["X"])
		return err
	})
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "42501" {
		t.Fatalf("期望 RLS 拒绝：%v", err)
	}
}

// 字段读规则、rows(e) 列与 edit 共享谓词在 PG 上执行（第 8.8 节、第 8.9 节）。
func TestIntegrationReadPlanAndActionCheck(t *testing.T) {
	e := newITEnv(t)
	a := e.subject(t, "A")
	rp, err := e.pol.ReadPlan(a, "customer", "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	ph := rp.Fields["phone"]
	if ph.Mode != FieldConditional {
		t.Fatal(ph)
	}
	got := map[string]*string{}
	err = e.rwTx(t, SessionFor(a, "it"), func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id, CASE WHEN `+ph.Cond+` THEN t.phone END FROM `+e.pol.objects["customer"].Table+
			` t WHERE `+rp.Where, rp.Args...)
		if err != nil {
			return err
		}
		var id uuid.UUID
		var phone *string
		_, err = pgx.ForEachRow(rows, []any{&id, &phone}, func() error {
			got[e.nameOf([]uuid.UUID{id})[0]] = phone
			return nil
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// c1 只经 deny phone 的 owner 条目可见 → 隐藏；c2 经公海条目可见 → 可读
	if len(got) != 2 || got["c1"] != nil || got["c2"] == nil || *got["c2"] != "p2" {
		t.Fatalf("%v", got)
	}

	chk, err := e.pol.ActionCheck(a, "opportunity", "update", "t", 1)
	if err != nil {
		t.Fatal(err)
	}
	share, err := e.pol.EditSharePredicate(a, "opportunity", "t", 1+len(chk.Args))
	if err != nil {
		t.Fatal(err)
	}
	flags := map[string][]bool{}
	err = e.rwTx(t, SessionFor(a, "it"), func(ctx context.Context, tx pgx.Tx) error {
		for _, n := range []string{"o1", "o5", "o9"} {
			var f0, f1, sh bool
			args := append(append([]any{e.recs[n]}, chk.Args...), share.Args...)
			err := tx.QueryRow(ctx, `SELECT `+chk.Columns[0]+`, `+chk.Columns[1]+`, `+share.SQL+` FROM `+
				e.pol.objects["opportunity"].Table+` t WHERE t.id = $1`, args...).Scan(&f0, &f1, &sh)
			if err != nil {
				return err
			}
			flags[n] = []bool{f0, f1, sh}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]bool{"o1": {true, false, false}, "o5": {false, true, false}, "o9": {false, false, true}}
	if !reflect.DeepEqual(flags, want) {
		t.Fatalf("%v", flags)
	}
}

// 成员变更通知：roles_changed 随提交送达（第 8.3 节）。
func TestIntegrationNotifyRolesChanged(t *testing.T) {
	e := newITEnv(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.env.SuperuserDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "LISTEN "+store.ChannelEvents); err != nil {
		t.Fatal(err)
	}
	err = e.rwTx(t, store.SystemSession("it"), func(ctx context.Context, tx pgx.Tx) error {
		return NotifyRolesChanged(ctx, tx, e.key)
	})
	if err != nil {
		t.Fatal(err)
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ev, err := store.DecodeEvent(n.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if ev.Type == store.EventRolesChanged && ev.App == e.key {
			return
		}
	}
}

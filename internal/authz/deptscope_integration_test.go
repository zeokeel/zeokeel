package authz

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// M3 集成（ADR-071、077）：按部门授予的角色与 departmentField。Subjects 读出 RoleDepts 与职级；
// 查询编译器谓词与 RLS 策略给出相同的可见记录：子部门可见、兄弟部门不可见；同一角色绑定两个部门取并集。
//
// 组织：d1 ⊃ d2，d3 独立。M 以 dept_mgr 绑定 d1（含下级）；N 属 d2，以 dept_mgr 绑定 d3（不含下级）且另有普通绑定；
// V 属 d3，cost_viewer（普通角色，departmentField 不含下级）；W 以 dept_mgr 绑定 d1（不含下级）与 d3（两个部门取并集）。
// 记录：e1 费用部门 d1，e2 d2，e3 d3，e0 无部门。
func TestDepartmentScopeIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	a := deptApp()
	a.Key = key
	pol, err := Compile(CompileInput{App: a, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	e := &itEnv{env: env, key: key, names: names, pol: pol, subs: NewSubjects(env.Runtime, SubjectsOptions{}),
		users: map[string]uuid.UUID{}, depts: map[string]uuid.UUID{}, recs: map[string]uuid.UUID{}}
	u, d, r := e.users, e.depts, e.recs
	for _, n := range []string{"M", "N", "V", "W"} {
		u[n] = uuid.Must(uuid.NewV7())
	}
	for _, n := range []string{"d1", "d2", "d3"} {
		d[n] = uuid.Must(uuid.NewV7())
	}
	for _, n := range []string{"e0", "e1", "e2", "e3"} {
		r[n] = uuid.Must(uuid.NewV7())
	}
	e.superuser(t, func(ctx context.Context, tx pgx.Tx) error {
		for n, id := range u {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at, level)
VALUES ($1, $2, $2, 'active', now(), now(), $3)`, id, "dept_"+n+"_"+id.String()[24:], len(n)*3); err != nil {
				return err
			}
		}
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO platform.department (id, parent_id, name, status) VALUES ($1, NULL, 'd1', 'active'), ($2, $1, 'd2', 'active'), ($3, NULL, 'd3', 'active')`,
				[]any{d["d1"], d["d2"], d["d3"]}},
			{`INSERT INTO platform.department_closure VALUES ($1, $1, 0), ($2, $2, 0), ($3, $3, 0), ($1, $2, 1)`, []any{d["d1"], d["d2"], d["d3"]}},
			{`INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true), ($3, $4, true)`,
				[]any{u["N"], d["d2"], u["V"], d["d3"]}},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				return err
			}
		}
		return nil
	})
	sys := pgx.Identifier{names.SysSchema}.Sanitize()
	rw := pgx.Identifier{names.RWRole}.Sanitize()
	exp := pol.objects["expense"].Table
	stmts := []string{
		`CREATE TABLE ` + sys + `.role_binding (
  role_id text NOT NULL, subject_type text NOT NULL, subject_id uuid NOT NULL,
  include_sub_departments boolean NOT NULL DEFAULT false, created_by uuid NOT NULL, created_at timestamptz NOT NULL,
  scope_dept_id uuid, scope_include_children boolean NOT NULL DEFAULT false)`,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ` + sys + `.role_binding TO ` + rw,
		`CREATE TABLE ` + sys + `.record_share (
  object_id text NOT NULL, record_id uuid NOT NULL, subject_type text NOT NULL, subject_id uuid NOT NULL, level text NOT NULL,
  shared_by uuid NOT NULL, expires_at timestamptz, created_at timestamptz NOT NULL)`,
		`GRANT SELECT ON ` + sys + `.record_share TO ` + rw,
		`CREATE TABLE ` + exp + ` (id uuid PRIMARY KEY, created_at timestamptz NOT NULL DEFAULT now(), created_by uuid NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(), updated_by uuid NOT NULL, owner_id uuid, row_version bigint NOT NULL DEFAULT 1,
  deleted_at timestamptz, deleted_by uuid, title text, cost_department uuid, applicant uuid)`,
	}
	tp, err := pol.TablePolicy("expense")
	if err != nil {
		t.Fatal(err)
	}
	stmts = append(stmts, tp.CreateSQL()...)
	ins := func(role string, subj uuid.UUID, scope any, children bool) string {
		return `INSERT INTO ` + sys + `.role_binding (role_id, subject_type, subject_id, scope_dept_id, scope_include_children, created_by, created_at)
VALUES ('` + role + `', 'user', '` + subj.String() + `', ` + scopeLit(scope) + `, ` + map[bool]string{true: "true", false: "false"}[children] + `, '` +
			contract.SystemUserID.String() + `', now())`
	}
	stmts = append(stmts,
		ins(roleDeptMgr, u["M"], d["d1"], true),
		ins(roleDeptMgr, u["N"], d["d3"], false),
		ins(roleDeptMgr, u["N"], nil, false),
		ins(roleCostVw, u["V"], nil, false),
		ins(roleDeptMgr, u["W"], d["d1"], false),
		ins(roleDeptMgr, u["W"], d["d3"], false),
	)
	for _, rec := range [][2]any{{r["e0"], nil}, {r["e1"], d["d1"]}, {r["e2"], d["d2"]}, {r["e3"], d["d3"]}} {
		stmts = append(stmts, `INSERT INTO `+exp+` (id, created_by, updated_by, title, cost_department) VALUES ('`+rec[0].(uuid.UUID).String()+
			`', '`+contract.SystemUserID.String()+`', '`+contract.SystemUserID.String()+`', 'x', `+scopeLit(rec[1])+`)`)
	}
	e.owner(t, stmts...)

	ctx := context.Background()
	sorted := func(ids ...uuid.UUID) []string {
		var out []string
		for _, id := range ids {
			out = append(out, id.String())
		}
		slices.Sort(out)
		return out
	}
	cases := []struct {
		who       string
		roleDepts []string // RoleDepts[dept_mgr]；nil 表示没有该项
		visible   []string
	}{
		{"M", sorted(d["d1"], d["d2"]), []string{"e1", "e2"}},
		{"N", sorted(d["d2"], d["d3"]), []string{"e2", "e3"}},
		{"V", nil, []string{"e3"}},
		{"W", sorted(d["d1"], d["d3"]), []string{"e1", "e2", "e3"}}, // 绑定不含下级，但该条目的 includeChildren 仍按闭包展开
	}
	for _, c := range cases {
		t.Run(c.who, func(t *testing.T) {
			sub, err := e.subs.Subject(ctx, key, u[c.who])
			if err != nil {
				t.Fatal(err)
			}
			got, ok := sub.RoleDepts[roleDeptMgr]
			slices.Sort(got)
			if (c.roleDepts == nil) == ok || !slices.Equal(got, c.roleDepts) {
				t.Fatalf("RoleDepts = %v，应为 %v", sub.RoleDepts, c.roleDepts)
			}
			if sub.Level != len(c.who)*3 {
				t.Fatalf("Level = %d", sub.Level)
			}
			want := make([]string, len(c.visible))
			for i, n := range c.visible {
				want[i] = r[n].String()
			}
			slices.Sort(want)
			f, err := pol.ReadPredicate(sub, "expense", "t", 0)
			if err != nil {
				t.Fatal(err)
			}
			var viaPred, viaRLS []string
			err = store.InTx(ctx, env.Runtime, store.TxOptions{Role: names.RWRole, ReadOnly: true, Session: SessionFor(sub, "t")},
				func(ctx context.Context, tx pgx.Tx) error {
					rows, err := tx.Query(ctx, `SELECT t.id::text FROM `+exp+` t WHERE `+f.SQL+` ORDER BY 1`, f.Args...)
					if err != nil {
						return err
					}
					if viaPred, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
						return err
					}
					rows, err = tx.Query(ctx, `SELECT id::text FROM `+exp+` ORDER BY 1`)
					if err != nil {
						return err
					}
					viaRLS, err = pgx.CollectRows(rows, pgx.RowTo[string])
					return err
				})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(viaPred, want) {
				t.Errorf("查询编译器可见 %v，应为 %v", viaPred, want)
			}
			if !slices.Equal(viaRLS, want) {
				t.Errorf("RLS 可见 %v，应为 %v", viaRLS, want)
			}
		})
	}
}

func scopeLit(v any) string {
	if v == nil {
		return "NULL"
	}
	return "'" + v.(uuid.UUID).String() + "'"
}

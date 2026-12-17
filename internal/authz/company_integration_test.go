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

// 组织内多公司集成（ADR-095）：Subjects 读出所属公司与主公司；rows.scope: company 的查询编译器谓词与 RLS 给出相同的可见记录。
//
// 组织：集团 G（公司）⊃ A（公司）⊃ A1（公司）⊃ A1 销售部；A ⊃ A 人事部；B（公司）独立；自由部门 F 不在任何公司下。
// 用户：EA 属 A 人事部（主）且兼职 A1 销售部 → 公司 {A, A1}、主公司 A；EA1 属 A1 销售部；EB 属 B；NF 属 F（没有公司）。
// 记录：cG 归属 G，cA 归属 A，cA1 归属 A1，cB 归属 B，c0 无归属。
// 角色：staff 读本公司及下属公司；strict 只读本公司（includeSubsidiaries: false）。
func TestCompanyScopeIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	const roleStrict = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E451"
	a := companyApp()
	a.Key = key
	a.Roles = append(a.Roles, RoleInput{Name: "strict", ID: roleStrict, Permissions: []PermissionInput{
		{Objects: []string{"contract"}, Actions: []string{"read"}, Rows: []RowInput{{Scope: "company", IncludeSubsidiaries: boolp(false)}}},
	}})
	pol, err := Compile(CompileInput{App: a, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	e := &itEnv{env: env, key: key, names: names, pol: pol, subs: NewSubjects(env.Runtime, SubjectsOptions{}),
		users: map[string]uuid.UUID{}, depts: map[string]uuid.UUID{}, recs: map[string]uuid.UUID{}}
	u, d, r := e.users, e.depts, e.recs
	for _, n := range []string{"EA", "EA1", "EB", "NF"} {
		u[n] = uuid.Must(uuid.NewV7())
	}
	for _, n := range []string{"G", "A", "A1", "A1s", "Ah", "B", "F"} {
		d[n] = uuid.Must(uuid.NewV7())
	}
	for _, n := range []string{"cG", "cA", "cA1", "cB", "c0"} {
		r[n] = uuid.Must(uuid.NewV7())
	}
	// 部门树：parent → children
	tree := [][2]string{{"G", ""}, {"A", "G"}, {"A1", "A"}, {"A1s", "A1"}, {"Ah", "A"}, {"B", ""}, {"F", ""}}
	company := map[string]bool{"G": true, "A": true, "A1": true, "B": true}
	e.superuser(t, func(ctx context.Context, tx pgx.Tx) error {
		for n, id := range u {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at)
VALUES ($1, $2, $2, 'active', now(), now())`, id, "co_"+n+"_"+id.String()[24:]); err != nil {
				return err
			}
		}
		parent := map[string]string{}
		for _, x := range tree {
			parent[x[0]] = x[1]
			var p any
			if x[1] != "" {
				p = d[x[1]]
			}
			if _, err := tx.Exec(ctx, `INSERT INTO platform.department (id, parent_id, name, status, is_company) VALUES ($1, $2, $3, 'active', $4)`,
				d[x[0]], p, x[0], company[x[0]]); err != nil {
				return err
			}
		}
		for _, x := range tree {
			depth := 0
			for anc := x[0]; anc != ""; anc = parent[anc] {
				if _, err := tx.Exec(ctx, `INSERT INTO platform.department_closure VALUES ($1, $2, $3)`, d[anc], d[x[0]], depth); err != nil {
					return err
				}
				depth++
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES
($1, $2, true), ($1, $3, false), ($4, $3, true), ($5, $6, true), ($7, $8, true)`,
			u["EA"], d["Ah"], d["A1s"], u["EA1"], u["EB"], d["B"], u["NF"], d["F"])
		return err
	})
	sys := pgx.Identifier{names.SysSchema}.Sanitize()
	rw := pgx.Identifier{names.RWRole}.Sanitize()
	tbl := pol.objects["contract"].Table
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
		`CREATE TABLE ` + tbl + ` (id uuid PRIMARY KEY, created_at timestamptz NOT NULL DEFAULT now(), created_by uuid NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(), updated_by uuid NOT NULL, owner_id uuid, row_version bigint NOT NULL DEFAULT 1,
  deleted_at timestamptz, deleted_by uuid, title text, corp uuid)`,
	}
	tp, err := pol.TablePolicy("contract")
	if err != nil {
		t.Fatal(err)
	}
	stmts = append(stmts, tp.CreateSQL()...)
	bind := func(role string, subj uuid.UUID) string {
		return `INSERT INTO ` + sys + `.role_binding (role_id, subject_type, subject_id, created_by, created_at)
VALUES ('` + role + `', 'user', '` + subj.String() + `', '` + contract.SystemUserID.String() + `', now())`
	}
	stmts = append(stmts, bind(roleStaff, u["EA"]), bind(roleStaff, u["EA1"]), bind(roleStaff, u["EB"]), bind(roleStaff, u["NF"]))
	for _, rec := range [][2]any{{r["cG"], d["G"]}, {r["cA"], d["A"]}, {r["cA1"], d["A1"]}, {r["cB"], d["B"]}, {r["c0"], nil}} {
		stmts = append(stmts, `INSERT INTO `+tbl+` (id, created_by, updated_by, title, corp) VALUES ('`+rec[0].(uuid.UUID).String()+
			`', '`+contract.SystemUserID.String()+`', '`+contract.SystemUserID.String()+`', 'x', `+scopeLit(rec[1])+`)`)
	}
	e.owner(t, stmts...)

	ctx := context.Background()
	ids := func(ns ...string) []string {
		out := []string{}
		for _, n := range ns {
			out = append(out, d[n].String())
		}
		slices.Sort(out)
		return out
	}
	visible := func(t *testing.T, sub Subject) (viaPred, viaRLS []string) {
		t.Helper()
		f, err := pol.ReadPredicate(sub, "contract", "t", 0)
		if err != nil {
			t.Fatal(err)
		}
		err = store.InTx(ctx, env.Runtime, store.TxOptions{Role: names.RWRole, ReadOnly: true, Session: SessionFor(sub, "t")},
			func(ctx context.Context, tx pgx.Tx) error {
				rows, err := tx.Query(ctx, `SELECT t.id::text FROM `+tbl+` t WHERE `+f.SQL+` ORDER BY 1`, f.Args...)
				if err != nil {
					return err
				}
				if viaPred, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
					return err
				}
				rows, err = tx.Query(ctx, `SELECT id::text FROM `+tbl+` ORDER BY 1`)
				if err != nil {
					return err
				}
				viaRLS, err = pgx.CollectRows(rows, pgx.RowTo[string])
				return err
			})
		if err != nil {
			t.Fatal(err)
		}
		return viaPred, viaRLS
	}
	cases := []struct {
		who       string
		companies []string
		primary   string
		visible   []string
	}{
		{"EA", ids("A", "A1"), d["A"].String(), []string{"cA", "cA1"}},
		{"EA1", ids("A1"), d["A1"].String(), []string{"cA1"}},
		{"EB", ids("B"), d["B"].String(), []string{"cB"}},
		{"NF", ids(), "", nil},
	}
	for _, c := range cases {
		t.Run(c.who, func(t *testing.T) {
			sub, err := e.subs.Subject(ctx, key, u[c.who])
			if err != nil {
				t.Fatal(err)
			}
			got := slices.Clone(sub.CompanyIDs)
			slices.Sort(got)
			if !slices.Equal(got, c.companies) && !(len(got) == 0 && len(c.companies) == 0) || sub.PrimaryCompany != c.primary {
				t.Fatalf("CompanyIDs = %v PrimaryCompany = %q，应为 %v %q", sub.CompanyIDs, sub.PrimaryCompany, c.companies, c.primary)
			}
			want := []string{}
			for _, n := range c.visible {
				want = append(want, r[n].String())
			}
			slices.Sort(want)
			viaPred, viaRLS := visible(t, sub)
			if !slices.Equal(viaPred, want) && !(len(viaPred) == 0 && len(want) == 0) {
				t.Errorf("查询编译器可见 %v，应为 %v", viaPred, want)
			}
			if !slices.Equal(viaRLS, want) && !(len(viaRLS) == 0 && len(want) == 0) {
				t.Errorf("RLS 可见 %v，应为 %v", viaRLS, want)
			}
		})
	}
	// 只读本公司（不含下属公司）：EA 只看到 A 的合同
	t.Run("strict", func(t *testing.T) {
		sub, err := e.subs.Subject(ctx, key, u["EA"])
		if err != nil {
			t.Fatal(err)
		}
		sub.RoleIDs = []string{roleStrict}
		e.owner(t, `DELETE FROM `+sys+`.role_binding WHERE subject_id = '`+u["EA"].String()+`'`, bind(roleStrict, u["EA"]))
		want := []string{r["cA"].String(), r["cA1"].String()} // EA 也属于 A1（兼职）：A1 是其所属公司
		slices.Sort(want)
		viaPred, viaRLS := visible(t, sub)
		if !slices.Equal(viaPred, want) || !slices.Equal(viaRLS, want) {
			t.Fatalf("strict：查询编译器 %v RLS %v，应为 %v", viaPred, viaRLS, want)
		}
		// EA1 只属 A1：严格范围下看不到上级公司 A 的合同
		sub1, err := e.subs.Subject(ctx, key, u["EA1"])
		if err != nil {
			t.Fatal(err)
		}
		sub1.RoleIDs = []string{roleStrict}
		e.owner(t, `DELETE FROM `+sys+`.role_binding WHERE subject_id = '`+u["EA1"].String()+`'`, bind(roleStrict, u["EA1"]))
		viaPred, viaRLS = visible(t, sub1)
		if !slices.Equal(viaPred, []string{r["cA1"].String()}) || !slices.Equal(viaRLS, []string{r["cA1"].String()}) {
			t.Fatalf("strict EA1：查询编译器 %v RLS %v", viaPred, viaRLS)
		}
	})
}

package introspect_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/ddl"
	"github.com/zeokeel/zeokeel/internal/schema/introspect"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// authzLikePolicies 生成与 authz.TablePolicy 形状相同的 USING（第 8.10 节）：角色数组、子查询、数值字面量、
// 共享项（ARRAY 交集 + EXISTS）、transaction_timestamp()。PostgreSQL 反解析后的文本与之差异很大。
type authzLikePolicies struct{ sys string }

const (
	sessU = `nullif(current_setting('zeokeel.user_id', true), '')::uuid`
	sessR = `coalesce(nullif(current_setting('zeokeel.role_ids', true), ''), '{}')::text[]`
	sessD = `coalesce(nullif(current_setting('zeokeel.dept_ids', true), ''), '{}')::uuid[]`
)

func (p authzLikePolicies) RowPolicyUsing(_ string, _ json.RawMessage, object string) (string, error) {
	extra := ""
	if object == "opportunity" {
		extra = "\n   OR ('rol_01JF8Z6X3T8ZK4MNT9Q2W7E433' = ANY (" + sessR + ") AND (((amount >= '100000'::numeric) AND (quantity > 1))))"
	}
	return strings.Join([]string{
		"'rol_admin' = ANY (" + sessR + ")",
		"('rol_01JF8Z6X3T8ZK4MNT9Q2W7E430' = ANY (" + sessR + `) AND ("owner_id" = ` + sessU + "))",
		"('rol_01JF8Z6X3T8ZK4MNT9Q2W7E431' = ANY (" + sessR + `) AND ("owner_id" IN (SELECT uc.descendant_id FROM platform.user_closure uc WHERE uc.ancestor_id = ` +
			sessU + ` AND uc.depth > 0) OR "created_by" = ` + sessU + "))" + extra,
		"(" + sessR + " && ARRAY['rol_01JF8Z6X3T8ZK4MNT9Q2W7E430', 'rol_01JF8Z6X3T8ZK4MNT9Q2W7E431']::text[] AND EXISTS (SELECT 1 FROM " + p.sys +
			`.record_share s WHERE s.object_id = 'obj_x' AND s.record_id = "id" AND (s.expires_at IS NULL OR s.expires_at > now())` +
			` AND ((s.subject_type = 'user' AND s.subject_id = ` + sessU + `)` +
			` OR (s.subject_type = 'group' AND s.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = ` + sessU + `))` +
			` OR (s.subject_type = 'department' AND s.subject_id = ANY(` + sessD + `)))))`,
		`("updated_by" = ` + sessU + ` AND "updated_at" = transaction_timestamp())`,
	}, "\n   OR "), nil
}

// 发布后再次检查漂移：authz 生成的策略经 PostgreSQL 规范化后与期望模型比较不应有差异（第 6.14 节）。
func TestPolicyDriftAfterPublish(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	sys := pgx.Identifier{names.SysSchema}.Sanitize()
	src := strings.ReplaceAll(st.Join(st.Application, st.Customer, st.Opportunity, st.RoleSales), "name: crm\n", "name: "+key+"\n")
	m, err := physical.Compile(st.AppKey(t, src, key), physical.Options{Key: key, Content: st.Content(t, src), Policies: authzLikePolicies{sys: sys}})
	if err != nil {
		t.Fatal(err)
	}
	g, _ := ddl.New(key)
	ctx := context.Background()
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		stmts := []string{`CREATE TABLE ` + sys + `.record_share (object_id text NOT NULL, record_id uuid NOT NULL, subject_type text NOT NULL,
  subject_id uuid NOT NULL, level text NOT NULL, shared_by uuid NOT NULL, expires_at timestamptz, created_at timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, subject_type, subject_id))`,
			`GRANT SELECT ON ` + sys + `.record_share TO ` + pgx.Identifier{names.RWRole}.Sanitize()}
		for _, id := range []string{st.CustomerID, st.OppID} {
			stmts = append(stmts, g.CreateTable(m.Tables[id])...)
		}
		stmts = append(stmts, g.AddForeignKey(m.Tables[st.OppID], m.Tables[st.OppID].ForeignKeys[0]))
		for _, s := range stmts {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 与发布前漂移检查相同：以 zeokeel_app_<key>_rw 读取并比较
	err = store.InTx(ctx, env.Runtime, store.TxOptions{Role: names.RWRole, Session: store.SystemSession("t")}, func(ctx context.Context, tx pgx.Tx) error {
		actual, err := introspect.Read(ctx, tx, key)
		if err != nil {
			return err
		}
		exp, err := introspect.CanonicalizePolicies(ctx, tx, m, names.Schema)
		if err != nil {
			return err
		}
		if d := introspect.Compare(exp, actual); len(d) != 0 {
			t.Errorf("不应有漂移:\n%s", introspect.Differences(d))
		}
		// 不修改传入的模型
		if m.Tables[st.OppID].Policies[0].Using == exp.Tables[st.OppID].Policies[0].Using {
			t.Error("期望模型应为副本")
		}
		// 真正不同的谓词仍报告漂移
		changed := clone(t, m)
		changed.Tables[st.OppID].Policies[0].Using = "owner_id IS NULL"
		exp2, err := introspect.CanonicalizePolicies(ctx, tx, changed, names.Schema)
		if err != nil {
			return err
		}
		if d := introspect.Differences(introspect.Compare(exp2, actual)); !d.Blocking() || !strings.Contains(d.String(), "rls_t9q2w7e410") {
			t.Errorf("应报告策略漂移: %s", d)
		}
		// 期望谓词引用不存在的列：保留原文，仍报告漂移（不报错）
		bad := clone(t, m)
		bad.Tables[st.OppID].Policies[0].Using = "no_such_col = 1"
		exp3, err := introspect.CanonicalizePolicies(ctx, tx, bad, names.Schema)
		if err != nil {
			return err
		}
		if !introspect.Differences(introspect.Compare(exp3, actual)).Blocking() {
			t.Error("无效谓词应报告漂移")
		}
		// 事务仍可用，且没有留下临时表
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relpersistence = 't' AND relname IN ('customer', 'opportunity')`).Scan(&n); err != nil || n != 0 {
			t.Errorf("临时表残留 %d %v", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

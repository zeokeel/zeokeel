package plan_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/introspect"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// pgApp 是在真实 PG 上执行计划的测试应用（只建业务 schema 与角色，不建系统表：用例不含回收站、备份与发布写入）。
type pgApp struct {
	t     *testing.T
	env   *storetest.Env
	key   string
	names store.AppNames
}

func newPGApp(t *testing.T) *pgApp {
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
	return &pgApp{t: t, env: env, key: key, names: names}
}

// run 按执行器的方式执行计划（第 6.8 节）：预检以 migrator 只读执行，有结果即失败；同一事务组的步骤在一个
// owner 事务中执行；online 的 CIC 在独占连接上执行，VALIDATE 在 owner 事务中执行。发布步骤没有语句。
func (a *pgApp) run(p *plan.Plan) error {
	ctx := context.Background()
	if len(p.Blocked) > 0 {
		return fmt.Errorf("计划被阻止：%s", strings.Join(p.Blocked, "；"))
	}
	for i := 0; i < len(p.Steps); {
		s := p.Steps[i]
		switch {
		case s.Phase == plan.PhasePreflight:
			var n int
			err := store.MigratorTx(ctx, a.env.Migrator, store.MigratorTxOptions{Role: a.names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SET TRANSACTION READ ONLY"); err != nil {
					return err
				}
				rows, err := tx.Query(ctx, s.Statements[0])
				if err != nil {
					return err
				}
				defer rows.Close()
				for rows.Next() {
					n++
				}
				return rows.Err()
			})
			if err != nil {
				return fmt.Errorf("预检 #%d %s: %w", s.Seq, s.Kind, err)
			}
			if n > 0 {
				return fmt.Errorf("预检失败：%s（%d 行）", s.Message, n)
			}
			i++
		case s.TxnGroup != nil:
			j := i
			for j < len(p.Steps) && p.Steps[j].TxnGroup != nil && *p.Steps[j].TxnGroup == *s.TxnGroup {
				j++
			}
			group := p.Steps[i:j]
			err := store.MigratorTx(ctx, a.env.Migrator, store.MigratorTxOptions{Role: a.names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
				for _, gs := range group {
					for _, stmt := range gs.Statements {
						if _, err := tx.Exec(ctx, stmt); err != nil {
							return fmt.Errorf("步骤 #%d %s: %w", gs.Seq, gs.Kind, err)
						}
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			i = j
		default:
			var err error
			switch s.Kind {
			case plan.StepCIC, plan.StepDropIndex:
				err = store.WithExclusiveConn(ctx, a.env.Migrator, store.ExclusiveConnOptions{Role: a.names.OwnerRole}, func(ctx context.Context, conn *pgx.Conn) error {
					for _, stmt := range s.Statements {
						if _, err := conn.Exec(ctx, stmt); err != nil {
							return err
						}
					}
					return nil
				})
			case plan.StepValidate:
				err = a.owner(func(ctx context.Context, tx pgx.Tx) error {
					_, err := tx.Exec(ctx, s.Statements[0])
					return err
				})
			default:
				err = errors.New("测试执行器不支持该步骤")
			}
			if err != nil {
				return fmt.Errorf("步骤 #%d %s: %w", s.Seq, s.Kind, err)
			}
			i++
		}
	}
	return nil
}

func (a *pgApp) owner(fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.OwnerRole}, fn)
}

// exec 以应用 owner 执行一条语句（准备数据）；{s} 替换为业务 schema。
func (a *pgApp) exec(sql string, args ...any) {
	a.t.Helper()
	sql = strings.ReplaceAll(sql, "{s}", a.names.Schema)
	if err := a.owner(func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	}); err != nil {
		a.t.Fatal(err)
	}
}

// create 按 "空模型 → src" 的计划建出当前结构。
func (a *pgApp) create(src string, pol mapPolicies) {
	a.t.Helper()
	m, app := compileFor(a.t, a.key, src, pol, nil)
	p, err := plan.Build(diff.Diff(diff.Input{Cur: physical.Empty(a.key), Target: m, TargetApp: app}), m,
		plan.Options{Key: a.key, Timezone: "Asia/Shanghai", MigrationID: "mig_01JG2K8M4N6P8R0T2V4X6Z8B1C", NoPublish: true})
	if err != nil {
		a.t.Fatal(err)
	}
	if err := a.run(p); err != nil {
		a.t.Fatalf("建出当前结构: %v\n%s", err, p.Text())
	}
}

// assertMatches：实际结构与目标模型没有阻止性差异。
func (a *pgApp) assertMatches(want *physical.Model) {
	a.t.Helper()
	var actual *physical.Model
	err := store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.MigratorRole},
		func(ctx context.Context, tx pgx.Tx) (err error) {
			actual, err = introspect.Read(ctx, tx, a.key)
			return err
		})
	if err != nil {
		a.t.Fatal(err)
	}
	var blocking []introspect.Difference
	for _, d := range introspect.Compare(want, actual) {
		if d.Blocking {
			blocking = append(blocking, d)
		}
	}
	if len(blocking) > 0 {
		a.t.Fatalf("实际结构与目标模型不一致:\n%s", introspect.Differences(blocking))
	}
}

// migrate 建出用例的当前结构、执行 prepare 准备数据，再生成并执行到目标的计划。
func (a *pgApp) migrate(c orderCase, prepare func()) (*plan.Plan, error) {
	a.t.Helper()
	a.create(c.old, c.oldPol)
	if prepare != nil {
		prepare()
	}
	p := buildOrder(a.t, a.key, c)
	return p, a.run(p)
}

const sysCols = "created_at, created_by, updated_at, updated_by"
const sysVals = "now(), '00000000-0000-0000-0000-000000000001', now(), '00000000-0000-0000-0000-000000000001'"

// 缺陷 1（ADR-466）：已有对象 customer 改名为 sales_order，同时新建明细 b_line（策略引用 sales_order）：计划可执行。
func TestOrderIntegrationNewChildOfRenamedParent(t *testing.T) {
	a := newPGApp(t)
	c := orderCases["new_child_of_renamed"]
	p, err := a.migrate(c, func() {
		a.exec(`INSERT INTO {s}.customer (id, ` + sysCols + `, name) VALUES ('00000000-0000-0000-0000-0000000000c1', ` + sysVals + `, 'c')`)
		a.exec(`INSERT INTO {s}.opportunity (` + sysCols + `, name, customer) VALUES (` + sysVals + `, 'o', '00000000-0000-0000-0000-0000000000c1')`)
	})
	if err != nil {
		t.Fatalf("执行计划: %v\n%s", err, p.Text())
	}
	a.assertMatches(p.Target)
	a.exec(`INSERT INTO {s}.b_line (` + sysCols + `, name, parent) VALUES (` + sysVals + `, 'l', '00000000-0000-0000-0000-0000000000c1')`)
}

// 缺陷 2（ADR-466）：已有明细 opportunity 的策略随父表 customer → sales_order 改名而变化：计划可执行。
func TestOrderIntegrationChildPolicyAfterParentRename(t *testing.T) {
	a := newPGApp(t)
	p, err := a.migrate(orderCases["child_policy_parent_renamed"], nil)
	if err != nil {
		t.Fatalf("执行计划: %v\n%s", err, p.Text())
	}
	a.assertMatches(p.Target)
}

// 缺陷 3（ADR-466）：已有引用字段改为指向本次新建的对象：有非空值时预检以可读原因阻止，没有时加上外键。
func TestOrderIntegrationRefToNewObject(t *testing.T) {
	a := newPGApp(t)
	c := orderCases["ref_to_new_object"]
	id := "00000000-0000-0000-0000-0000000000c1"
	p, err := a.migrate(c, func() {
		a.exec(`INSERT INTO {s}.customer (id, `+sysCols+`, name, buddy) VALUES ($1, `+sysVals+`, 'c', $1)`, id)
	})
	if err == nil || !strings.Contains(err.Error(), "customer.buddy 改为引用本次新建的对象 project") {
		t.Fatalf("有非空值时应被预检阻止，得到 %v\n%s", err, p.Text())
	}
	a.exec(`UPDATE {s}.customer SET buddy = NULL`)
	p = buildOrder(t, a.key, c)
	if err := a.run(p); err != nil {
		t.Fatalf("清空后应可执行: %v\n%s", err, p.Text())
	}
	a.assertMatches(p.Target)
}

// 缺陷 4（ADR-466）：改类型的列 amount 被 RLS 行策略引用：同一 switch 事务内先删策略、改类型、再重建。
func TestOrderIntegrationAlterTypeColumnInPolicy(t *testing.T) {
	a := newPGApp(t)
	p, err := a.migrate(orderCases["alter_type_policy_column"], func() {
		a.exec(`INSERT INTO {s}.customer (id, ` + sysCols + `, name) VALUES ('00000000-0000-0000-0000-0000000000c1', ` + sysVals + `, 'c')`)
		a.exec(`INSERT INTO {s}.opportunity (` + sysCols + `, name, customer, amount) VALUES (` + sysVals + `, 'o', '00000000-0000-0000-0000-0000000000c1', 12.5)`)
	})
	if err != nil {
		t.Fatalf("执行计划: %v\n%s", err, p.Text())
	}
	a.assertMatches(p.Target)
}

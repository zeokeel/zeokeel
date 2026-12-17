//go:build chaos

package chaos

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/introspect"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// v1 是初始 DSL：客户（名称、等级）与商机（引用客户、金额、数量、阶段、两个索引）。
var v1 = st.Join(st.Application, st.Customer, st.Opportunity)

// v2 覆盖迁移引擎的主要步骤种类：已有字段新增 NOT NULL（过渡触发器、NOT VALID 约束、分批回填默认值、VALIDATE，
// 第 6.9 节；种子中 1/3 的 level 为空）、新增带默认值的必填字段（加列）、新增索引（CIC）、字段改名（rename + 别名）。
var v2 = st.Join(st.Application,
	st.Replace(st.Customer,
		"        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E403\n",
		"        default: B\n        x-zeokeel-db: {notNull: true}\n        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E403\n"+
			"      region: {type: string, title: 地区, maxLength: 50, default: east, x-zeokeel-db: {notNull: true}}\n")+
		"  indexes:\n    - {fields: [level]}\n",
	st.Replace(st.Opportunity, "      amount: {type: string, title: 预计金额", "      budget: {type: string, title: 预算"))

// digestSQL 是 v2 结构下业务数据的规范化摘要（按 ID 排序），用于比较中断与不中断的结果。
const digestSQL = `SELECT
 (SELECT count(*) || ':' || coalesce(md5(string_agg(concat_ws('|', id, name, level, region, row_version, deleted_at IS NULL), ';' ORDER BY id)), '')
    FROM %[1]s.customer) || '/' ||
 (SELECT count(*) || ':' || coalesce(md5(string_agg(concat_ws('|', id, name, customer, budget, quantity, stage, row_version, deleted_at IS NULL), ';' ORDER BY id)), '')
    FROM %[1]s.opportunity)`

func newService(runtime, migrator *pgxpool.Pool, migratorDSN string) *schema.Service {
	return schema.New(schema.Deps{
		Runtime:  runtime,
		Migrator: migrator,
		LockConn: func(ctx context.Context) (*pgx.Conn, error) { return pgx.Connect(ctx, migratorDSN) },
		APIGroup: dsl.ExampleAPIGroup,
		Features: dsl.FeaturesAll,
		Policies: st.RolePolicies{},
	})
}

type chaosApp struct {
	t     *testing.T
	env   *storetest.Env
	svc   *schema.Service
	key   string
	appID string
	names store.AppNames
	actor uuid.UUID
}

// newChaosApp 创建应用（第 6.19.1 节）并发布 v1，写入 n 个客户与 2n 个商机。
func newChaosApp(t *testing.T, n int) *chaosApp {
	t.Helper()
	if testing.Short() {
		t.Skip("混沌测试：-short 时跳过")
	}
	env := storetest.New(t)
	a := &chaosApp{t: t, env: env, svc: newService(env.Runtime, env.Migrator, env.MigratorDSN), actor: uuid.Must(uuid.NewV7())}
	a.key = "c" + strings.ReplaceAll(uuid.Must(uuid.NewV7()).String()[24:], "-", "")
	a.names, _ = store.AppNamesFor(a.key)
	retry(t, 30*time.Second, func() error {
		return store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, $2, 'provisioning', $3, now())
 ON CONFLICT (key) DO NOTHING`, uuid.Must(uuid.NewV7()), a.key, a.actor)
			return err
		})
	})
	retry(t, 60*time.Second, func() error { return a.svc.Provision(context.Background(), a.key, a.actor, "") })
	cur, err := a.svc.GetDSL(context.Background(), a.key, 0)
	if err != nil {
		t.Fatal(err)
	}
	if a.appID = regexp.MustCompile(`app_[0-9A-Z]{26}`).FindString(cur.Source); a.appID == "" {
		t.Fatalf("首次发布的 DSL 中没有 Application ID：\n%s", cur.Source)
	}
	a.runToCompletion(a.publish(v1), 2*time.Minute)
	a.seed(n)
	return a
}

// source 把夹具中的应用 key 与 ID 换成本应用的。
func (a *chaosApp) source(src string) string {
	return strings.ReplaceAll(st.ForKey(src, a.key), st.AppID, a.appID)
}

// publish 保存草稿并发布（不执行），返回迁移 ID。
func (a *chaosApp) publish(src string) string {
	a.t.Helper()
	ctx := context.Background()
	saved, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(a.source(src)))
	if err != nil || !saved.Valid {
		a.t.Fatalf("保存草稿：%v %v", err, saved)
	}
	pub, err := a.svc.PublishWith(ctx, a.key, a.actor, saved.ContentHash, schema.PublishOptions{})
	if err != nil {
		a.t.Fatal(err)
	}
	return pub.MigrationID
}

// runToCompletion 执行（续跑）迁移直到完成：数据库或网络故障导致的失败重试，直到超时。
func (a *chaosApp) runToCompletion(id string, timeout time.Duration) {
	a.t.Helper()
	retry(a.t, timeout, func() error {
		if err := a.svc.RunMigration(context.Background(), a.key, id); err != nil {
			return err
		}
		m, err := a.svc.GetMigration(context.Background(), a.key, id)
		if err != nil {
			return err
		}
		if m.Status != "completed" {
			return fmt.Errorf("迁移状态 %s", m.Status)
		}
		return nil
	})
}

func (a *chaosApp) migration(id string) *schema.Migration {
	a.t.Helper()
	var m *schema.Migration
	retry(a.t, 30*time.Second, func() (err error) {
		m, err = a.svc.GetMigration(context.Background(), a.key, id)
		return err
	})
	return m
}

// owner 以应用 owner 执行 fn（种子数据、检查）。
func (a *chaosApp) owner(fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.OwnerRole}, fn)
}

// rw 以运行时读写角色（系统会话）执行 fn，与写入管道使用同一角色（第 4.2.3 节）。
func (a *chaosApp) rw(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, a.env.Runtime, store.TxOptions{Role: a.names.RWRole, Session: store.SystemSession("chaos")}, fn)
}

// seed 写入 n 个客户与 2n 个商机（ID 确定，不同应用中相同，便于比较摘要）。
func (a *chaosApp) seed(n int) {
	a.t.Helper()
	retry(a.t, 30*time.Second, func() error {
		return a.owner(func(ctx context.Context, tx pgx.Tx) error {
			s := a.names.Schema
			if _, err := tx.Exec(ctx, `INSERT INTO `+s+`.customer (id, created_at, created_by, updated_at, updated_by, owner_id, name, level)
 SELECT ('00000000-0000-7000-8000-' || lpad(to_hex(g), 12, '0'))::uuid, now(), $1, now(), $1, $1, 'c' || lpad(g::text, 7, '0'),
        CASE WHEN g % 3 = 0 THEN NULL WHEN g % 2 = 0 THEN 'A' ELSE 'B' END
   FROM generate_series(1, $2) g ON CONFLICT (id) DO NOTHING`, a.actor, n); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO `+s+`.opportunity (id, created_at, created_by, updated_at, updated_by, owner_id, name, customer, amount, quantity, stage)
 SELECT ('00000000-0000-7000-9000-' || lpad(to_hex(g), 12, '0'))::uuid, now(), $1, now(), $1, $1, 'o' || lpad(g::text, 7, '0'),
        ('00000000-0000-7000-8000-' || lpad(to_hex(g % $2 + 1), 12, '0'))::uuid, (g * 10.5)::numeric, g % 7, (ARRAY['lead','won','lost'])[g % 3 + 1]
   FROM generate_series(1, 2 * $2) g ON CONFLICT (id) DO NOTHING`, a.actor, n)
			return err
		})
	})
}

// digest 返回 v2 结构下的数据摘要。
func (a *chaosApp) digest() string {
	a.t.Helper()
	var d string
	retry(a.t, 30*time.Second, func() error {
		return a.owner(func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, fmt.Sprintf(digestSQL, a.names.Schema)).Scan(&d)
		})
	})
	return d
}

// assertConsistent：迁移已完成、迁移权已释放，数据库实际结构与当前快照的物理模型完全一致（第 17.2 节第 2 条），
// 数据摘要等于 want（未中断时的结果）。
func (a *chaosApp) assertConsistent(id, want string) {
	a.t.Helper()
	m := a.migration(id)
	if m.Status != "completed" {
		a.t.Fatalf("迁移状态 = %s（错误 %v）", m.Status, m.Error)
	}
	for _, s := range m.Steps {
		if s.Status != "done" && s.Status != "skipped" {
			a.t.Fatalf("步骤 %d %s 状态 = %s", s.Seq, s.Kind, s.Status)
		}
	}
	var expected, actual *physical.Model
	var state *sysdb.State
	retry(a.t, 30*time.Second, func() error {
		return a.owner(func(ctx context.Context, tx pgx.Tx) (err error) {
			if state, err = sysdb.GetState(ctx, tx, a.names); err != nil {
				return err
			}
			snap, err := sysdb.GetSnapshot(ctx, tx, a.names, state.SnapshotNo)
			if err != nil {
				return err
			}
			if expected, err = physical.Unmarshal(snap.Model); err != nil {
				return err
			}
			actual, err = introspect.Read(ctx, tx, a.key)
			return err
		})
	})
	if state.OpenMigrationID != nil {
		a.t.Fatalf("迁移完成后仍持有迁移权：%s", *state.OpenMigrationID)
	}
	if d := introspect.Compare(expected, actual); len(d) != 0 {
		a.t.Fatalf("实际结构与快照不一致：\n%s", introspect.Differences(d))
	}
	if got := a.digest(); got != want {
		a.t.Fatalf("数据摘要 = %s，期望 %s", got, want)
	}
}

// reference 在一个新应用中不中断地执行 v1 → v2，返回数据摘要与步骤列表（缓存，同一进程只做一次）。
var refCache struct {
	digest string
	steps  []schema.Step
}

func reference(t *testing.T, n int) (string, []schema.Step) {
	t.Helper()
	if refCache.digest != "" {
		return refCache.digest, refCache.steps
	}
	a := newChaosApp(t, n)
	id := a.publish(v2)
	a.runToCompletion(id, 2*time.Minute)
	m := a.migration(id)
	a.assertConsistent(id, a.digest())
	refCache.digest, refCache.steps = a.digest(), m.Steps
	return refCache.digest, refCache.steps
}

// retry 重试 fn 直到成功或超时（数据库重启、连接被切断期间的操作）。
func retry(t testing.TB, timeout time.Duration, fn func() error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		err := fn()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%v 内未成功：%v", timeout, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

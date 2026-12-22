package exec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/introspect"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// testApp 是一个已建好系统表的测试应用。
type testApp struct {
	t     *testing.T
	env   *storetest.Env
	key   string
	names store.AppNames
	ex    *Executor
	actor uuid.UUID
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	ctx := context.Background()
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		return sysdb.CreateSystemTables(ctx, tx, key, time.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	ex := &Executor{
		Pool:        env.Migrator,
		LockConn:    func(ctx context.Context) (*pgx.Conn, error) { return pgx.Connect(ctx, env.MigratorDSN) },
		LockBackoff: 5 * time.Millisecond,
	}
	return &testApp{t: t, env: env, key: key, names: names, ex: ex, actor: uuid.Must(uuid.NewV7())}
}

// src 把夹具中的应用名换成本应用的 key。
func (a *testApp) src(s string) string { return st.ForKey(s, a.key) }

func (a *testApp) rw(fn func(ctx context.Context, tx pgx.Tx) error) {
	a.t.Helper()
	err := store.InTx(context.Background(), a.env.Runtime, store.TxOptions{Role: a.names.RWRole, Session: store.SystemSession("t")}, fn)
	if err != nil {
		a.t.Fatal(err)
	}
}

func (a *testApp) state() *sysdb.State {
	var s *sysdb.State
	a.rw(func(ctx context.Context, tx pgx.Tx) (err error) {
		s, err = sysdb.GetState(ctx, tx, a.names)
		return err
	})
	return s
}

// currentModel 读取当前快照的物理模型与已发布的 DSL。
func (a *testApp) current() (*physical.Model, *dsl.App) {
	a.t.Helper()
	var m *physical.Model
	var app *dsl.App
	a.rw(func(ctx context.Context, tx pgx.Tx) error {
		s, err := sysdb.GetState(ctx, tx, a.names)
		if err != nil {
			return err
		}
		snap, err := sysdb.GetSnapshot(ctx, tx, a.names, s.SnapshotNo)
		if err != nil {
			return err
		}
		if m, err = physical.Unmarshal(snap.Model); err != nil {
			return err
		}
		if s.PublishedVersionNo != nil {
			v, err := sysdb.GetVersion(ctx, tx, a.names, *s.PublishedVersionNo)
			if err != nil {
				return err
			}
			app = st.AppKey(a.t, joinSources(v), a.key)
			// 发布写出的版本，逐资源行与 sources 一致（ADR-511）。
			var fresh bool
			if err := tx.QueryRow(ctx, `SELECT coalesce(resources_hash = md5(sources::text), false) FROM `+a.names.SysSchema+`.dsl_version WHERE id = $1`,
				v.ID).Scan(&fresh); err != nil {
				return err
			}
			if !fresh {
				a.t.Errorf("版本 %d 的逐资源行未同步", *v.VersionNo)
			}
		}
		return nil
	})
	return m, app
}

// joinSources 按 content 中的资源顺序拼接 sources（测试只关心内容）。
func joinSources(v *sysdb.Version) string {
	var c struct {
		Resources []struct {
			Metadata struct{ ID string } `json:"metadata"`
		} `json:"resources"`
	}
	_ = json.Unmarshal(v.Content, &c)
	var parts []string
	for _, r := range c.Resources {
		parts = append(parts, v.Sources[r.Metadata.ID])
	}
	return st.Join(parts...)
}

// prepare 保存草稿 src，生成计划并写入一条已批准的迁移（等同 <app>.dsl.publish 的写入部分），返回迁移 ID 与计划。
func (a *testApp) prepare(src string, opts plan.Options) (string, *plan.Plan) {
	a.t.Helper()
	src = a.src(src)
	cur, curApp := a.current()
	target := st.AppKey(a.t, src, a.key)
	docs, _ := dsl.Parse([]byte(src))
	content := dsl.Content(docs)
	sources, err := dsl.Sources(docs)
	if err != nil {
		a.t.Fatal(err)
	}
	tm, err := physical.Compile(target, physical.Options{Key: a.key, Content: content, Policies: st.RolePolicies{}, Prev: cur})
	if err != nil {
		a.t.Fatal(err)
	}
	id := naming.NewID(naming.PrefixMigration)
	opts.Key, opts.Timezone, opts.MigrationID = a.key, "Asia/Shanghai", id
	p, err := plan.Build(diff.Diff(diff.Input{Cur: cur, Target: tm, CurApp: curApp, TargetApp: target}), tm, opts)
	if err != nil {
		a.t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	p.ContentHash = hex.EncodeToString(sum[:])
	pj, _ := json.Marshal(p)
	a.rw(func(ctx context.Context, tx pgx.Tx) error {
		s, err := sysdb.GetState(ctx, tx, a.names)
		if err != nil {
			return err
		}
		v := &sysdb.Version{ParentNo: s.PublishedVersionNo, Content: content, Sources: sources, ContentHash: hex.EncodeToString(sum[:]),
			UpdatedBy: a.actor, UpdatedAt: time.Now()}
		if err := sysdb.SaveDraft(ctx, tx, a.names, v); err != nil {
			return err
		}
		now := time.Now()
		return sysdb.InsertMigration(ctx, tx, a.names, &sysdb.Migration{ID: id, Kind: "publish", Status: "approved", DraftID: &v.ID,
			FromVersionNo: s.PublishedVersionNo, FromSnapshotNo: s.SnapshotNo, Plan: pj, PlanText: p.Text(), Risk: string(p.Risk),
			CreatedBy: a.actor, CreatedAt: now, ApprovedBy: &a.actor, ApprovedAt: &now})
	})
	return id, p
}

// publish 准备并执行一次迁移，要求成功。
func (a *testApp) publish(src string) *plan.Plan {
	a.t.Helper()
	id, p := a.prepare(src, plan.Options{})
	if err := a.ex.Run(context.Background(), a.key, id); err != nil {
		a.t.Fatalf("执行迁移: %v\n%s", err, p.Text())
	}
	a.assertMatches()
	return p
}

// assertMatches：数据库实际结构与当前快照的物理模型完全一致（第 17.2 节第 2 条）。
func (a *testApp) assertMatches() {
	a.t.Helper()
	m, _ := a.current()
	var actual *physical.Model
	err := store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.MigratorRole},
		func(ctx context.Context, tx pgx.Tx) (err error) {
			actual, err = introspect.Read(ctx, tx, a.key)
			return err
		})
	if err != nil {
		a.t.Fatal(err)
	}
	if d := introspect.Compare(m, actual); len(d) != 0 {
		a.t.Fatalf("实际结构与快照不一致:\n%s", introspect.Differences(d))
	}
}

func (a *testApp) migration(id string) *sysdb.Migration {
	var m *sysdb.Migration
	a.rw(func(ctx context.Context, tx pgx.Tx) (err error) {
		m, err = sysdb.GetMigration(ctx, tx, a.names, id)
		return err
	})
	return m
}

func (a *testApp) steps(id string) []sysdb.Step {
	var s []sysdb.Step
	a.rw(func(ctx context.Context, tx pgx.Tx) (err error) {
		s, err = sysdb.ListSteps(ctx, tx, a.names, id)
		return err
	})
	return s
}

// exec 以应用 owner 执行 SQL（测试数据准备）。
func (a *testApp) exec(sql string, args ...any) {
	a.t.Helper()
	err := store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.MigratorRole},
		func(ctx context.Context, tx pgx.Tx) error { _, err := tx.Exec(ctx, sql, args...); return err })
	if err != nil {
		a.t.Fatal(err)
	}
}

var errInjected = errors.New("注入的失败")

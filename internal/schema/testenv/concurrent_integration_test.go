package testenv_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/schema/testenv"
	"github.com/zeokeel/zeokeel/internal/store"
)

// newAppRow 登记一个 provisioning 状态的应用（正式版尚未创建存储）。
func (f *fixture) newAppRow(t *testing.T) string {
	t.Helper()
	key := "e" + strings.ReplaceAll(uuid.Must(uuid.NewV7()).String()[24:], "-", "")
	err := store.InTx(context.Background(), f.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, $2, 'provisioning', $3, now())`,
			uuid.Must(uuid.NewV7()), key, f.creator)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// 多个应用同时创建正式版存储与测试环境（模板建应用时 app.provision 与 testenv.provision 在不同 worker 上并发执行）：
// 全部成功，运行时能切换到每个环境的 rw 角色。共享对象（platform schema 与平台表）上的并发 GRANT 曾因
// "tuple concurrently updated" 使测试环境创建失败（第 6.19.1 节第 3 步）。
func TestConcurrentProvision(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	// 并发度高于测试共享连接池（每个测试环境操作持有一个锁连接）：本测试用独立的大连接池。
	cfg, err := pgxpool.ParseConfig(f.env.MigratorDSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 64
	cfg.ConnConfig.DefaultQueryExecMode = store.QueryExecModeFor(store.PoolMigrator)
	mig, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mig.Close)
	f.svc = schema.New(schema.Deps{
		Runtime: f.env.Runtime, Migrator: mig,
		LockConn: func(ctx context.Context) (*pgx.Conn, error) { return pgx.Connect(ctx, f.env.MigratorDSN) },
		APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll, Policies: st.RolePolicies{},
	})
	newMgr := func() *testenv.Manager {
		return testenv.New(testenv.Deps{Runtime: f.env.Runtime, Migrator: mig, Schema: f.svc,
			WaitUnloaded: func(context.Context, string) error { return nil }})
	}
	f.mgr = newMgr()
	const n = 6
	var keys []string
	for range n {
		keys = append(keys, f.newAppRow(t))
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2*n+1)
	start := make(chan struct{})
	wg.Add(1)
	go func() { // 已有应用的测试环境（与其他应用的正式版创建并发）
		defer wg.Done()
		<-start
		if _, err := f.mgr.Provision(ctx, f.key, f.creator); err != nil {
			errs <- fmt.Errorf("%s 测试环境: %w", f.key, err)
		}
	}()
	for _, key := range keys {
		wg.Add(1)
		go func() { // 正式版
			defer wg.Done()
			<-start
			if err := f.svc.Provision(ctx, key, f.creator, st.ForKey(st.Join(st.Application, customerV1), key)); err != nil {
				errs <- fmt.Errorf("%s 正式版: %w", key, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	// 正式版都已建好后，再同时创建这些应用的测试环境。
	for _, key := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := newMgr().Provision(ctx, key, f.creator); err != nil {
				errs <- fmt.Errorf("%s 测试环境: %w", key, err)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	for _, key := range append(keys, f.key) {
		for _, env := range []contract.Env{contract.EnvProd, contract.EnvTest} {
			nm, _ := store.AppNamesForEnv(key, env)
			err := store.InTx(ctx, f.env.Runtime, store.TxOptions{Role: nm.RWRole, Session: store.SystemSession("t")},
				func(ctx context.Context, tx pgx.Tx) error { return nil })
			if err != nil {
				t.Errorf("%s %s：%v", key, env, err)
			}
		}
	}
}

// 产品默认连接预算（第 4.3 节：迁移器连接池 4 条，迁移锁、测试环境锁独立连接各 2 个名额）与 default 队列默认并发
// （第 11.1.2 节：8）下，8 个应用的正式版、再 8 个测试环境同时创建不会互相等死：测试环境锁与迁移锁不占迁移器连接池，
// 超过名额的操作排队而不失败（ADR-034）。连接按 cmd/zeokeel 的方式注入。卡住时由超时判定失败。
func TestProvisionWithinPoolBudget(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pools, err := store.OpenPools(ctx, store.PoolConfig{RuntimeURL: f.env.RuntimeDSN, MigratorURL: f.env.MigratorDSN,
		InstanceID: "budget", NumCPU: 4, Worker: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pools.Close)
	mig := pools.Migrator
	svc := schema.New(schema.Deps{Runtime: f.env.Runtime, Migrator: mig, LockConn: pools.ConnectMigratorLock,
		APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll, Policies: st.RolePolicies{}})
	const workers = 8 // default 队列每实例默认并发（第 11.1.2 节；cmd/zeokeel 的 TestTestEnvLockBudget 守护该值）
	var keys []string
	for range workers {
		keys = append(keys, f.newAppRow(t))
	}
	mgr := testenv.New(testenv.Deps{Runtime: f.env.Runtime, Migrator: mig, LockConn: pools.ConnectTestEnvLock, Schema: svc,
		WaitUnloaded: func(context.Context, string) error { return nil }})
	// 同一 worker 实例上 default 队列同时处理 8 个任务：先是 8 个 app.provision，再是 8 个 testenv.provision。
	parallel := func(what string, fn func(key string) error) {
		var wg sync.WaitGroup
		errs := make(chan error, len(keys))
		start := make(chan struct{})
		for _, key := range keys {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := fn(key); err != nil {
					errs <- fmt.Errorf("%s %s: %w", what, key, err)
				}
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}
	}
	parallel("app.provision", func(key string) error {
		return svc.Provision(ctx, key, f.creator, st.ForKey(st.Join(st.Application, customerV1), key))
	})
	parallel("testenv.provision", func(key string) error { _, err := mgr.Provision(ctx, key, f.creator); return err })
	if ctx.Err() != nil {
		t.Fatalf("%d 个应用 / 测试环境同时创建在产品默认连接预算 %+v 下卡住", len(keys), pools.Limits)
	}
}

package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/testenv"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 测试环境（v2，第 6.20 节）的接入：管理器、任务处理器、测试快照的加载与卸载。
// 测试环境的快照、注册表分区与 instance.loaded 都以应用引用 "<key>@test" 为键。

// startTestEnv 实现 schema.Deps.StartTestEnv（app.provision 第 8 步）：入队 testenv.provision。
func (w *wiring) startTestEnv(ctx context.Context, key string, createdBy uuid.UUID) error {
	return w.testEnvManager().Start(ctx, key, createdBy)
}

// testEnvManager 在首次使用时创建（schema 构造之后）。
func (w *wiring) testEnvManager() *testenv.Manager {
	w.testEnvOnce.Do(func() {
		w.testEnv = testenv.New(testenv.Deps{Runtime: w.pools.Runtime, Migrator: w.pools.Migrator, LockConn: w.pools.ConnectTestEnvLock, Schema: w.schema,
			AfterSystemTables: w.provisionSemanticTable, Seed: w.seedTestEnv, Files: testFilesDeleter{open: w.testEnvFileStore},
			LoadStatus: loadStatusSource{w.loadBook()}}) // Seed：reset {seed: true}（wire_seed.go）；LoadStatus：testenv.get 的加载问题（ADR-468）
	})
	return w.testEnv
}

// registerTestEnvJobs 注册 testenv.* 任务处理器（startWorkers 调用）。
func (w *wiring) registerTestEnvJobs() {
	m := w.testEnvManager()
	wrap := func(fn func(ctx context.Context, payload []byte) (json.RawMessage, error)) queue.Handler {
		return queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
			res, err := fn(ctx, j.Payload)
			if err != nil {
				return queue.Outcome{}, err
			}
			return queue.Outcome{Result: res}, nil
		}}
	}
	w.worker.Handle(testenv.KindProvision, wrap(m.HandleProvision))
	w.worker.Handle(testenv.KindSync, wrap(m.HandleSync))
	w.worker.Handle(testenv.KindReset, wrap(m.HandleReset))
	w.worker.Handle(testenv.KindClear, wrap(m.HandleClear))
	w.worker.Handle(testenv.KindSeed, wrap(w.runSeed)) // 示例数据（wire_seed.go）
}

// testEnvApps 返回已创建测试环境的 active 应用的引用 "<key>@test"（启动与重连时加载快照）。
func (w *wiring) testEnvApps(ctx context.Context) ([]string, error) {
	var refs []string
	err := w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT key || '`+store.TestRefSuffix+`' FROM platform.app
 WHERE status = 'active' AND test_env_status IN ('ready', 'syncing', 'blocked') ORDER BY key`)
		if err != nil {
			return err
		}
		refs, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return refs, err
}

// testEnvEvent 处理 env = test 的 app_status：ready 时加载测试快照；deleting / none 时从注册表移除测试分区并确认卸载。
func (w *wiring) testEnvEvent(ctx context.Context, ev store.Event) {
	ref := ev.Ref()
	switch ev.Status {
	case testenv.StatusReady:
		w.loadApp(ctx, ref)
	case testenv.StatusDeleting, testenv.StatusNone:
		if r := w.registry(); r != nil {
			r.RemoveAppEnv(ev.App, contract.EnvTest)
		}
		if err := w.ackAppUnloaded(ctx, ref); err != nil {
			w.log().Error("确认卸载测试环境", "app", ev.App, "err", err)
		}
	}
}

// testEnvAppSpecs 返回正式版注册的测试环境能力（第 6.20.9 节）；测试快照不注册（registry 按域过滤）。
func (w *wiring) testEnvAppSpecs(app string, env contract.Env) []contract.CapabilitySpec {
	if env.IsTest() || w.schema == nil {
		return nil
	}
	return w.testEnvManager().Specs(app)
}

// testEnvMCPStage 返回测试环境快照（草稿）中的 MCP 接入阶段（第 6.20.3 节）；未加载时为空。
func (w *wiring) testEnvMCPStage(app string) string {
	if a := w.dslApp(store.AppRef(app, contract.EnvTest)); a != nil && a.Application != nil && a.Application.Spec.MCP != nil {
		return a.Application.Spec.MCP.Stage
	}
	return ""
}

// appDeleterStore 是附件存储中按应用前缀删除的部分（files.AppDeleter）。
type appDeleterStore interface {
	DeleteApp(ctx context.Context, app string) error
}

// testFilesDeleter 实现 testenv.FileDeleter：删除 apps/<key>/test/ 下的附件（第 6.20.4 节）；存储不支持时跳过。
type testFilesDeleter struct {
	open func() (appDeleterStore, error)
}

func (d testFilesDeleter) DeleteTestFiles(ctx context.Context, app string) error {
	st, err := d.open()
	if err != nil || st == nil {
		return err
	}
	return st.DeleteApp(ctx, store.AppRef(app, contract.EnvTest))
}

// testEnvFileStore 打开附件存储供测试环境删除附件。
func (w *wiring) testEnvFileStore() (appDeleterStore, error) {
	st, err := openFileStore(w.env.cfg, w.env.cfg.Files.Backend)
	if err != nil {
		return nil, fmt.Errorf("打开附件存储: %w", err)
	}
	d, ok := st.(appDeleterStore)
	if !ok {
		return nil, nil
	}
	return d, nil
}

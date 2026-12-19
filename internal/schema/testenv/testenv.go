// Package testenv 管理应用的测试环境（测试版，规格第 6.20 节）：创建、同步当前草稿、重置、清空、删除，
// 以及能力 <app>.testenv.get / sync / reset / clear / effects。测试环境与正式版使用同一迁移引擎（schema.Service），
// 以应用引用 "<key>@test" 调用即作用于存储键 <sk> = <key>_test 的 schema 与角色，并按测试策略执行（schema.PolicyFor）。
package testenv

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/store"
)

// platform.app.test_env_status 的取值（第 6.20.1 节）。
const (
	StatusNone         = "none"
	StatusProvisioning = "provisioning"
	StatusReady        = "ready"
	StatusSyncing      = "syncing"
	StatusBlocked      = "blocked"
	StatusFailed       = "failed"
	StatusDeleting     = "deleting"
)

// FileDeleter 删除测试环境的附件（存储前缀 apps/<key>/test/，第 13.1.1 节）。由 files 实现、cmd/zeokeel 注入；nil 时跳过。
type FileDeleter interface {
	DeleteTestFiles(ctx context.Context, app string) error
}

// SeedFunc 在重置后生成示例数据（reset {seed: true}，第 6.20.5 节；由 WP3 的 <app>.testenv.seed 实现提供）。
type SeedFunc func(ctx context.Context, app string, actor uuid.UUID) error

// Deps 是测试环境管理的依赖，由 cmd/zeokeel 注入。
type Deps struct {
	Runtime  *pgxpool.Pool // zeokeel_runtime：platform.app / platform.job（zeokeel_platform_rw）、测试系统表（测试 rw）
	Migrator *pgxpool.Pool // zeokeel_migrator：建删角色、schema、系统表与 TRUNCATE
	// LockConn 建立 migrator-lock 独立连接（store.Pools.ConnectTestEnvLock，不来自迁移器连接池，名额与迁移锁分开），用于持有测试环境锁
	// （ADR-034）。锁在整个操作期间持有，而操作本身还要从迁移器连接池取连接：锁若占池连接，并发操作数达到池上限时互相等死。
	// nil 时退回从迁移器连接池取（只用于测试）。
	LockConn func(ctx context.Context) (*pgx.Conn, error)
	Schema   *schema.Service
	Files    FileDeleter
	Seed     SeedFunc
	// AfterSystemTables 在测试环境建系统表之后调用（与正式版相同的钩子，参数为应用引用 "<key>@test"）；nil 时跳过。
	AfterSystemTables func(ctx context.Context, ref string) error
	// WaitUnloaded 等待各存活实例卸载测试环境（instance.loaded 中 "<key>@test" = -1，重置时第 6.19.2 节第 2 步）；
	// nil 时轮询 platform.instance，最多 UnloadTimeout。
	WaitUnloaded  func(ctx context.Context, ref string) error
	UnloadTimeout time.Duration
	// SyncDelay 是保存草稿后同步任务的延迟（去抖，默认 2 秒）。
	SyncDelay time.Duration
	Now       func() time.Time
	// LoadStatus 提供测试版最近一次能力注册的结果（testenv.get 的 loadError / capabilityErrors，ADR-468）；nil 时不附带。
	LoadStatus schema.LoadStatusSource
}

// Manager 实现测试环境的生命周期与能力。
type Manager struct{ d Deps }

// New 创建管理器。
func New(d Deps) *Manager {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.SyncDelay == 0 {
		d.SyncDelay = DefaultSyncDelay
	}
	if d.UnloadTimeout == 0 {
		d.UnloadTimeout = 60 * time.Second
	}
	return &Manager{d: d}
}

// DefaultSyncDelay 是保存草稿后同步的去抖延迟（第 6.20.2 节）。
const DefaultSyncDelay = 2 * time.Second

func ref(key string) string { return store.AppRef(key, contract.EnvTest) }

func testNames(key string) (store.AppNames, error) {
	return store.AppNamesForEnv(key, contract.EnvTest)
}

// errNotCreated 是测试环境不存在时的错误（第 6.20.9 节）。
func errNotCreated() error { return contract.Errorf(contract.CodeConflict, "测试环境尚未创建") }

// platformTx 以 zeokeel_platform_rw 执行。
func (m *Manager) platformTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, m.d.Runtime, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")}, fn)
}

// testTx 以测试环境的 rw 角色执行（系统会话）。
func (m *Manager) testTx(ctx context.Context, key string, fn func(ctx context.Context, tx pgx.Tx, n store.AppNames) error) error {
	n, err := testNames(key)
	if err != nil {
		return err
	}
	return store.InTx(ctx, m.d.Runtime, store.TxOptions{Role: n.RWRole, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		return fn(ctx, tx, n)
	})
}

// appRow 是 platform.app 中与测试环境有关的列。
type appRow struct {
	ID         uuid.UUID
	Status     string
	TestStatus string
	CreatedBy  uuid.UUID
}

func (m *Manager) app(ctx context.Context, key string) (*appRow, error) {
	var a appRow
	err := m.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id, status, test_env_status, created_by FROM platform.app WHERE key = $1`, key).
			Scan(&a.ID, &a.Status, &a.TestStatus, &a.CreatedBy)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contract.Errorf(contract.CodeNotFound, "应用 %s 不存在", key)
	}
	if err != nil {
		return nil, fmt.Errorf("读取应用 %s: %w", key, err)
	}
	return &a, nil
}

// setStatus 更新 test_env_status 并发送 app_status（env = test，第 4.3 节）；from 非空时只从这些状态转换。
func (m *Manager) setStatus(ctx context.Context, key, status string, from ...string) error {
	return m.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return setStatusTx(ctx, tx, key, status, from...)
	})
}

func setStatusTx(ctx context.Context, tx pgx.Tx, key, status string, from ...string) error {
	q := `UPDATE platform.app SET test_env_status = $2 WHERE key = $1 AND test_env_status <> $2`
	args := []any{key, status}
	if len(from) > 0 {
		q += ` AND test_env_status = ANY ($3)`
		args = append(args, from)
	}
	tag, err := tx.Exec(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("更新测试环境状态: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventAppStatus, App: key, Env: "test", Status: status})
}

// withLock 在 migrator-lock 独立连接（LockConn）上持有会话级 advisory lock，串行化同一应用测试环境的创建、同步、重置、清空与删除。
func (m *Manager) withLock(ctx context.Context, key string, fn func(ctx context.Context) error) error {
	var conn *pgx.Conn
	if m.d.LockConn != nil {
		c, err := m.d.LockConn(ctx)
		if err != nil {
			return fmt.Errorf("建立 migrator-lock 连接: %w", err)
		}
		defer c.Close(context.WithoutCancel(ctx)) // 关闭连接即释放会话级锁
		conn = c
	} else {
		pc, err := m.d.Migrator.Acquire(ctx)
		if err != nil {
			return fmt.Errorf("获取连接: %w", err)
		}
		defer pc.Release()
		conn = pc.Conn()
		defer func() {
			if _, err := conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, "zeokeel:testenv:"+key); err != nil {
				conn.Close(context.WithoutCancel(ctx)) // 解锁失败时关闭连接（会话结束即释放锁）
			}
		}()
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, "zeokeel:testenv:"+key); err != nil {
		return fmt.Errorf("获取测试环境锁: %w", err)
	}
	return fn(ctx)
}

// exists 报告测试环境的系统表是否存在。
func (m *Manager) exists(ctx context.Context, key string) (bool, error) {
	n, err := testNames(key)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := m.d.Runtime.QueryRow(ctx, `SELECT to_regnamespace($1) IS NOT NULL`, n.SysSchema).Scan(&ok); err != nil {
		return false, fmt.Errorf("检查测试环境: %w", err)
	}
	return ok, nil
}

func systemActor(actor uuid.UUID) uuid.UUID {
	if actor == uuid.Nil {
		return contract.SystemUserID
	}
	return actor
}

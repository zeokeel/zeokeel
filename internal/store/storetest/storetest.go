// Package storetest 为其他模块的集成测试提供已初始化的平台部署（PG 19，test/pgtest 容器）。
//
// 平台角色是集群级对象，因此同一测试进程只初始化一次（New 返回同一个 *Env），
// 各测试通过 NewApp 获得互不冲突的应用。testing.Short() 时跳过。
// 设置了 ZEOKEEL_TEST_PG_DSN（复用外部实例）时，该实例中不能已有 zeokeel 部署。
package storetest

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/test/pgtest"
)

// AdminPassword 是测试部署中 zeokeel_admin 的密码。
const AdminPassword = "storetest-admin"

// Env 是一个已执行 init 的测试部署。
type Env struct {
	SuperuserDSN string // 超级用户，连接 zeokeel 库
	AdminDSN     string // zeokeel_admin
	MigratorDSN  string // zeokeel_migrator
	RuntimeDSN   string // zeokeel_runtime
	Runtime      *pgxpool.Pool
	Migrator     *pgxpool.Pool
	AdminUserID  string
	DeploymentID string
	APIGroup     string
}

var (
	mu     sync.Mutex
	shared *Env
	appSeq atomic.Int64
)

// New 返回本进程共用的测试部署；首次调用时创建 zeokeel_admin、数据库 zeokeel 并执行 store.Bootstrap。
// 同一 PG 集群上的其他测试（如 internal/store 的 newCluster）会删除整套部署与平台角色：共用部署失效时重新建立
// （-count>1 时后一轮仍可用）。
func New(t testing.TB) *Env {
	t.Helper()
	super := pgtest.SuperuserDSN(t)
	mu.Lock()
	defer mu.Unlock()
	if shared != nil && !healthy(shared) {
		shared.Runtime.Close()
		shared.Migrator.Close()
		shared = nil
	}
	if shared == nil {
		e, err := setup(super)
		if err != nil {
			t.Fatalf("初始化测试部署: %v", err)
		}
		shared = e
	}
	return shared
}

// healthy 报告共用部署是否仍可用（两个连接池都能以各自角色访问平台库）。
func healthy(e *Env) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, p := range []*pgxpool.Pool{e.Runtime, e.Migrator} {
		var one int
		if err := p.QueryRow(ctx, `SELECT 1 FROM pg_database WHERE datname = current_database()`).Scan(&one); err != nil {
			return false
		}
	}
	return true
}

func setup(super string) (*Env, error) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, super)
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	if err := store.PrepareCluster(ctx, conn, store.PrepareOptions{AdminPassword: AdminPassword, Database: "zeokeel"}); err != nil {
		return nil, err
	}
	e := &Env{APIGroup: "paas.example.com"}
	if e.AdminDSN, err = dsn(super, store.RoleAdmin, AdminPassword); err != nil {
		return nil, err
	}
	admin, err := pgx.Connect(ctx, e.AdminDSN)
	if err != nil {
		return nil, err
	}
	defer admin.Close(ctx)
	res, err := store.Bootstrap(ctx, admin, store.BootstrapOptions{
		APIGroup: e.APIGroup,
		Admin:    store.FirstAdmin{Username: "admin", DisplayName: "管理员", PasswordHash: "$argon2id$v=19$m=65536,t=3,p=2$c2FsdA$aGFzaA"},
		DataKeys: []store.DataKey{{ID: store.PlatformHMACKeyID, Purpose: "platform_hmac", Ciphertext: bytes.Repeat([]byte{1}, 60), KEKVersion: 1}},
	})
	if err != nil {
		return nil, err
	}
	e.AdminUserID, e.DeploymentID = res.AdminUserID, res.DeploymentID
	u, _ := url.Parse(super)
	u.Path = "/zeokeel"
	e.SuperuserDSN = u.String()
	if e.MigratorDSN, err = dsn(super, store.RoleMigrator, res.MigratorPassword); err != nil {
		return nil, err
	}
	if e.RuntimeDSN, err = dsn(super, store.RoleRuntime, res.RuntimePassword); err != nil {
		return nil, err
	}
	// 连接池随进程存在（容器在进程退出时销毁）。
	// 语句执行模式与产品连接池一致（store.QueryExecModeFor）
	if e.Runtime, err = newPool(ctx, e.RuntimeDSN, store.PoolRuntime); err != nil {
		return nil, err
	}
	if e.Migrator, err = newPool(ctx, e.MigratorDSN, store.PoolMigrator); err != nil {
		return nil, err
	}
	return e, nil
}

func newPool(ctx context.Context, dsn string, name store.PoolName) (*pgxpool.Pool, error) {
	c, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	c.ConnConfig.DefaultQueryExecMode = store.QueryExecModeFor(name)
	return pgxpool.NewWithConfig(ctx, c)
}

func dsn(super, user, password string) (string, error) {
	u, err := url.Parse(super)
	if err != nil {
		return "", err
	}
	u.User = url.UserPassword(user, password)
	u.Path = "/zeokeel"
	return u.String(), nil
}

// NewApp 创建一个新的 active 应用（key 唯一）：建角色、schema、授权（第 6.19.1 节第 1–3 步）并写入 platform.app。
// 系统表与业务表由调用方（迁移引擎）自行创建。
func (e *Env) NewApp(t testing.TB) string {
	t.Helper()
	ctx := context.Background()
	key := fmt.Sprintf("t%d", appSeq.Add(1))
	steps := []func() error{
		func() error { return store.CreateAppRoles(ctx, e.Migrator, key) },
		func() error { return store.CreateAppSchemas(ctx, e.Migrator, key) },
		func() error { return store.GrantAppPrivileges(ctx, e.Migrator, key) },
		func() error {
			return store.InTx(ctx, e.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at, launched_at) VALUES ($1, $2, $2, 'active', $3, $4, $4)`, // 已上线（v2）
					uuid.Must(uuid.NewV7()), key, store.SystemUserID, time.Now())
				return err
			})
		},
	}
	for _, s := range steps {
		if err := s(); err != nil {
			t.Fatalf("创建测试应用 %s: %v", key, err)
		}
	}
	return key
}

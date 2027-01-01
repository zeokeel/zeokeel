package store

import (
	"bytes"
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/test/pgtest"
)

// 平台角色是集群级对象：本包的集成测试不并行，每个测试用 newCluster 建立并在结束时彻底清理。

type cluster struct {
	superDSN string
	adminDSN string
	db       string
}

const testAdminPassword = "admin-pw-for-tests"

// newCluster 执行第 15.3.2 节第 1 步，返回超级用户与 zeokeel_admin 的 DSN；测试结束时删除数据库与全部 zeokeel_ 角色。
func newCluster(t *testing.T) *cluster {
	t.Helper()
	super := pgtest.SuperuserDSN(t)
	ctx := context.Background()
	conn := mustConnect(t, super)
	defer conn.Close(ctx)
	dropDeployment(t, conn, "zeokeel") // 防御：上一个测试异常退出后的残留
	if err := PrepareCluster(ctx, conn, PrepareOptions{AdminPassword: testAdminPassword, Database: "zeokeel"}); err != nil {
		t.Fatalf("PrepareCluster: %v", err)
	}
	t.Cleanup(func() {
		c := mustConnect(t, super)
		defer c.Close(context.Background())
		dropDeployment(t, c, "zeokeel")
	})
	return &cluster{superDSN: super, adminDSN: withUser(t, super, RoleAdmin, testAdminPassword, "zeokeel"), db: "zeokeel"}
}

func dropDeployment(t *testing.T, conn *pgx.Conn, db string) {
	t.Helper()
	ctx := context.Background()
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{db}.Sanitize()+" WITH (FORCE)"); err != nil {
		t.Fatalf("删除数据库: %v", err)
	}
	rows, _ := conn.Query(ctx, `SELECT rolname FROM pg_roles WHERE rolname LIKE 'zeokeel\_%' ORDER BY rolname = 'zeokeel_admin', rolname`)
	roles, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("列出角色: %v", err)
	}
	for _, r := range roles {
		if _, err := conn.Exec(ctx, "DROP ROLE "+pgx.Identifier{r}.Sanitize()); err != nil {
			t.Fatalf("删除角色 %s: %v", r, err)
		}
	}
}

func withUser(t *testing.T, dsn, user, password, db string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(user, password)
	u.Path = "/" + db
	return u.String()
}

func mustConnect(t *testing.T, dsn string) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatalf("连接 %s: %v", dsn, err)
	}
	return c
}

func testBootstrapOptions() BootstrapOptions {
	return BootstrapOptions{
		APIGroup: "zeokeel.com",
		Admin:    FirstAdmin{Username: "admin", DisplayName: "管理员", PasswordHash: "$argon2id$v=19$m=65536,t=3,p=2$c2FsdA$aGFzaA"},
		DataKeys: []DataKey{{ID: PlatformHMACKeyID, Purpose: "platform_hmac", Ciphertext: bytes.Repeat([]byte{1}, 60), KEKVersion: 1}},
		Now:      time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC),
	}
}

type deployment struct {
	*cluster
	res         *BootstrapResult
	migratorDSN string
	runtimeDSN  string
}

// newDeploymentWithNow 建立集群并以指定时间执行 Bootstrap。
func newDeploymentWithNow(t *testing.T, now time.Time) *deployment {
	t.Helper()
	c := newCluster(t)
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(context.Background())
	opts := testBootstrapOptions()
	opts.Now = now
	res, err := Bootstrap(context.Background(), admin, opts)
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	return &deployment{
		cluster:     c,
		res:         res,
		migratorDSN: withUser(t, c.superDSN, RoleMigrator, res.MigratorPassword, c.db),
		runtimeDSN:  withUser(t, c.superDSN, RoleRuntime, res.RuntimePassword, c.db),
	}
}

// newDeployment 建立集群并执行 Bootstrap。
func newDeployment(t *testing.T) *deployment {
	return newDeploymentWithNow(t, testBootstrapOptions().Now)
}

func newPool(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	p, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// provisionApp 以迁移器执行第 6.19.1 节第 1–3 步。
func provisionApp(t *testing.T, mig *pgxpool.Pool, key string) {
	t.Helper()
	ctx := context.Background()
	if err := CreateAppRoles(ctx, mig, key); err != nil {
		t.Fatalf("CreateAppRoles: %v", err)
	}
	if err := CreateAppSchemas(ctx, mig, key); err != nil {
		t.Fatalf("CreateAppSchemas: %v", err)
	}
	if err := GrantAppPrivileges(ctx, mig, key); err != nil {
		t.Fatalf("GrantAppPrivileges: %v", err)
	}
}

func queryStrings(t *testing.T, q DBTX, sql string, args ...any) []string {
	t.Helper()
	rows, err := q.Query(context.Background(), sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return out
}

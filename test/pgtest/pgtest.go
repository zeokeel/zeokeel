// Package pgtest 为集成测试提供 PostgreSQL 19 实例（testcontainers，镜像 postgres:19.0）。
//
// 每个测试包共用一个容器；每次 New 调用从模板库克隆出独立数据库（规格第 17.1 节）。
// testing.Short() 时跳过。
package pgtest

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	tcpg "github.com/testcontainers/testcontainers-go/modules/postgres"
)

const image = "postgres:19.0"

// testServerArgs 是测试容器的 postgres 启动参数：测试数据不需要崩溃安全，
// 关闭持久化相关开销（fsync、同步提交、整页写），数据目录放内存（tmpfsDirs）。
var testServerArgs = []string{
	"postgres",
	"-c", "fsync=off",
	"-c", "synchronous_commit=off",
	"-c", "full_page_writes=off",
}

// tmpfsDirs：PG 19 镜像的 PGDATA 在 /var/lib/postgresql/19/docker，整个目录放内存。
var tmpfsDirs = map[string]string{"/var/lib/postgresql": "rw"}

var (
	once    sync.Once
	baseDSN string // 超级用户连接 postgres 库
	initErr error
	seq     atomic.Int64
)

// SuperuserDSN 返回容器的超级用户 DSN（连接 postgres 库）。必要时启动容器。
func SuperuserDSN(t testing.TB) string {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试：-short 时跳过")
	}
	once.Do(start)
	if initErr != nil {
		t.Fatalf("启动 PG 容器失败: %v", initErr)
	}
	return baseDSN
}

func start() {
	if dsn := os.Getenv("ZEOKEEL_TEST_PG_DSN"); dsn != "" { // 复用外部实例
		baseDSN = dsn
		return
	}
	ctx := context.Background()
	c, err := tcpg.Run(ctx, image,
		tcpg.WithDatabase("postgres"),
		tcpg.WithUsername("postgres"),
		tcpg.WithPassword("postgres"),
		tcpg.BasicWaitStrategies(),
		testcontainers.WithCmd(testServerArgs...),
		testcontainers.WithTmpfs(tmpfsDirs),
	)
	if err != nil {
		initErr = err
		return
	}
	baseDSN, initErr = c.ConnectionString(ctx, "sslmode=disable")
}

// NewDatabase 创建一个空的独立数据库并返回其超级用户 DSN；测试结束时删除。
// 注意：平台角色是集群级对象，同一容器内的测试需各自使用不同的部署或在测试中清理。
func NewDatabase(t testing.TB) string {
	t.Helper()
	dsn := SuperuserDSN(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("连接 PG: %v", err)
	}
	defer conn.Close(ctx)
	name := fmt.Sprintf("t_%d_%d", os.Getpid(), seq.Add(1))
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("创建数据库: %v", err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), dsn)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	})
	return WithDatabase(t, dsn, name)
}

// WithDatabase 把 URL 形式的 DSN 的库名替换为 name。
func WithDatabase(t testing.TB, dsn, name string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("解析 DSN: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

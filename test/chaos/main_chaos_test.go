//go:build chaos

package chaos

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	tcpg "github.com/testcontainers/testcontainers-go/modules/postgres"
)

// 本包的混沌场景独占一个 PG 19 容器，所有连接（含 storetest 的连接池）都经过故障注入代理 pgProxy：
// TestMain 把 ZEOKEEL_TEST_PG_DSN 指向代理，test/pgtest 与 internal/store/storetest 因而复用它。
var (
	pgProxy     *Proxy
	pgContainer *tcpg.PostgresContainer
	pgMu        sync.Mutex // 串行化容器重启
)

const pgImage = "postgres:19.0"

func TestMain(m *testing.M) {
	flag.Parse()
	if os.Getenv(childModeEnv) != "" { // 被 TestKillMigrationProcess 作为子进程启动
		os.Exit(childMain())
	}
	if testing.Short() {
		os.Exit(m.Run())
	}
	ctx := context.Background()
	c, err := tcpg.Run(ctx, pgImage, tcpg.WithDatabase("postgres"), tcpg.WithUsername("postgres"), tcpg.WithPassword("postgres"),
		tcpg.BasicWaitStrategies())
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动 PG 容器失败：", err)
		os.Exit(1)
	}
	pgContainer = c
	target, err := containerAddr(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if pgProxy, err = StartProxy("127.0.0.1:0", target); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("ZEOKEEL_TEST_PG_DSN", "postgres://postgres:postgres@"+pgProxy.Addr()+"/postgres?sslmode=disable")
	code := m.Run()
	_ = pgProxy.Close()
	_ = c.Terminate(ctx)
	os.Exit(code)
}

func containerAddr(ctx context.Context) (string, error) {
	host, err := pgContainer.Host(ctx)
	if err != nil {
		return "", fmt.Errorf("容器地址：%w", err)
	}
	port, err := pgContainer.MappedPort(ctx, "5432/tcp")
	if err != nil {
		return "", fmt.Errorf("容器端口：%w", err)
	}
	return host + ":" + port.Port(), nil
}

// crashRestartPG 模拟数据库主节点崩溃后切换到新主：docker kill（SIGKILL，不做检查点，重启时崩溃恢复），
// 停机 down 时长后重新启动容器，代理改指向新的映射端口，等待数据库可连接。
func crashRestartPG(t *testing.T, down time.Duration) {
	t.Helper()
	pgMu.Lock()
	defer pgMu.Unlock()
	ctx := context.Background()
	pgProxy.SetDown(true)
	if out, err := exec.Command("docker", "kill", "--signal", "KILL", pgContainer.GetContainerID()).CombinedOutput(); err != nil {
		t.Fatalf("docker kill：%v %s", err, out)
	}
	pgProxy.CutAll()
	time.Sleep(down)
	if err := pgContainer.Start(ctx); err != nil && !strings.Contains(err.Error(), "already") {
		t.Fatalf("重启容器：%v", err)
	}
	target, err := containerAddr(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pgProxy.SetTarget(target)
	pgProxy.SetDown(false)
	waitPG(t, 60*time.Second)
}

// waitPG 等待经代理可以连接并执行查询。
func waitPG(t *testing.T, timeout time.Duration) {
	t.Helper()
	dsn := os.Getenv("ZEOKEEL_TEST_PG_DSN")
	deadline := time.Now().Add(timeout)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		c, err := pgx.Connect(ctx, dsn)
		if err == nil {
			err = c.Ping(ctx)
			_ = c.Close(ctx)
		}
		cancel()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("数据库在 %v 内未恢复：%v", timeout, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

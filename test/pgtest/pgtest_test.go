package pgtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestNewDatabaseIsPG19(t *testing.T) {
	dsn := NewDatabase(t)
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var v int
	if err := conn.QueryRow(context.Background(), "SELECT current_setting('server_version_num')::int").Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v < 190000 {
		t.Fatalf("server_version_num = %d, want >= 190000", v)
	}
}

// 测试容器关闭持久化开销（测试数据不需要崩溃安全），加快集成测试。
func TestContainerTunedForSpeed(t *testing.T) {
	if os.Getenv("ZEOKEEL_TEST_PG_DSN") != "" {
		t.Skip("使用外部实例，不检查容器参数")
	}
	conn, err := pgx.Connect(context.Background(), SuperuserDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	for name, want := range map[string]string{"fsync": "off", "synchronous_commit": "off", "full_page_writes": "off"} {
		var got string
		if err := conn.QueryRow(context.Background(), "SELECT current_setting($1)", name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s = %s，期望 %s", name, got, want)
		}
	}
}

// 启动容器遇到瞬时错误（如并发进程共用的 Ryuk 回收容器正在删除）时重试；一直失败则返回最后一次的错误。
func TestStartWithRetry(t *testing.T) {
	calls := 0
	dsn, err := startWithRetry(3, 0, func() (string, error) {
		calls++
		if calls < 3 {
			return "", errors.New(`reaper: unexpected container status "removing"`)
		}
		return "postgres://ok", nil
	})
	if err != nil || dsn != "postgres://ok" || calls != 3 {
		t.Fatalf("第三次应成功：dsn=%q err=%v calls=%d", dsn, err, calls)
	}
	calls = 0
	_, err = startWithRetry(2, 0, func() (string, error) { calls++; return "", fmt.Errorf("第 %d 次失败", calls) })
	if err == nil || calls != 2 || !strings.Contains(err.Error(), "第 2 次失败") {
		t.Fatalf("应重试 2 次后返回最后的错误：err=%v calls=%d", err, calls)
	}
}

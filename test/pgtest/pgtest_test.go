package pgtest

import (
	"context"
	"os"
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

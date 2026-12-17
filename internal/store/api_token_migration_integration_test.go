package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 迁移 0009_api_token（第 4.5.4 节，ADR-080）：个人访问令牌与服务账号密钥。
func TestAPITokenMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "api_token" })
	if idx < 0 || all[idx].Version != 9 {
		t.Fatal("缺少迁移 0009_api_token")
	}
	res, err := Bootstrap(ctx, admin, testBootstrapOptions())
	if err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)
	var sel, ins, upd, del bool
	if err := sdb.QueryRow(ctx, `SELECT has_table_privilege('zeokeel_platform_rw', 'platform.api_token', 'SELECT'), has_table_privilege('zeokeel_platform_rw', 'platform.api_token', 'INSERT'),
  has_table_privilege('zeokeel_platform_rw', 'platform.api_token', 'UPDATE'), has_table_privilege('zeokeel_platform_rw', 'platform.api_token', 'DELETE')`).Scan(&sel, &ins, &upd, &del); err != nil {
		t.Fatal(err)
	}
	if !sel || !ins || !upd || del {
		t.Fatalf("rw 对 api_token 应有 SELECT, INSERT, UPDATE（令牌只吊销不删除）: %v %v %v %v", sel, ins, upd, del)
	}
	u := res.AdminUserID
	now := time.Now()
	ins1 := `INSERT INTO platform.api_token (id, kind, user_id, client_id, name, token_hash, display_prefix, scopes, expires_at, created_by, created_at)
VALUES ($1, $2, $3, $4, 'n', 'h', 'zkp_ABCDEFGH', '{app:crm:read}', $5, $3, $5)`
	if _, err := sdb.Exec(ctx, ins1, uuid.Must(uuid.NewV7()), "personal", u, nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := sdb.Exec(ctx, ins1, uuid.Must(uuid.NewV7()), "personal", u, "web-console", now); err == nil {
		t.Error("个人令牌不得有 client_id")
	}
	if _, err := sdb.Exec(ctx, ins1, uuid.Must(uuid.NewV7()), "service", u, nil, now); err == nil {
		t.Error("服务密钥必须有 client_id")
	}
	if _, err := sdb.Exec(ctx, ins1, uuid.Must(uuid.NewV7()), "other", u, nil, now); err == nil {
		t.Error("kind 取值")
	}
}

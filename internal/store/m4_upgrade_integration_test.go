package store

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
)

// M3 结构（迁移至 0008）升级到 M4（0009_api_token、0010_im_identity，ADR-089 整合）：已有外部身份保留且
// im_user_id 为空，新表可由运行角色读写；升级后再次执行无新迁移。
func TestUpgradeFromM3ToM4(t *testing.T) {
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
	m3 := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "org_approval" })
	if m3 < 0 || len(all) < m3+3 {
		t.Fatalf("迁移列表 %v", all)
	}
	opts := testBootstrapOptions()
	opts.Migrations = all[:m3+1]
	res, err := Bootstrap(ctx, admin, opts)
	if err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)
	// M3 时期已有的外部身份（OIDC 登录过的用户）
	idp := uuid.Must(uuid.NewV7())
	if _, err := sdb.Exec(ctx, `INSERT INTO platform.idp (id, kind, name, config, enabled) VALUES ($1, 'oidc', 'sso', '{}', true)`, idp); err != nil {
		t.Fatal(err)
	}
	if _, err := sdb.Exec(ctx, `INSERT INTO platform.user_identity (idp_id, subject, user_id) VALUES ($1, 'sub-1', $2)`, idp, res.AdminUserID); err != nil {
		t.Fatal(err)
	}

	done, err := UpgradePlatform(ctx, admin, all)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range done {
		names = append(names, m.Name)
	}
	for _, want := range []string{"api_token", "im_identity"} {
		if !slices.Contains(names, want) {
			t.Errorf("升级应执行 %s：%v", want, names)
		}
	}
	var im *string
	if err := sdb.QueryRow(ctx, `SELECT im_user_id FROM platform.user_identity WHERE idp_id = $1`, idp).Scan(&im); err != nil || im != nil {
		t.Fatalf("已有身份保留，im_user_id 为空：%v %v", im, err)
	}
	var ok bool
	if err := sdb.QueryRow(ctx, `SELECT has_table_privilege('zeokeel_platform_rw', 'platform.api_token', 'SELECT,INSERT,UPDATE')
  AND has_column_privilege('zeokeel_platform_rw', 'platform.user_identity', 'im_user_id', 'UPDATE')`).Scan(&ok); err != nil || !ok {
		t.Fatalf("运行角色对新表 / 新列的权限：%v %v", ok, err)
	}
	if again, err := UpgradePlatform(ctx, admin, all); err != nil || len(again) != 0 {
		t.Fatalf("重复升级：%v %v", again, err)
	}
	if err := VerifyStartup(ctx, newPool(t, withUser(t, c.superDSN, RoleRuntime, res.RuntimePassword, c.db)), all); err != nil {
		t.Fatalf("升级后启动检查：%v", err)
	}
}

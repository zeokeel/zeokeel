package store_test

import (
	"context"
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// 测试环境以 <sk> = <key>_test 执行第 6.19.1 节第 1–3 步：三个角色、三个 schema，授权与正式版以 <sk> 代入后相同（BI 除外）。
func TestTestEnvStorageMatchesProd(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	ctx := context.Background()
	key := env.NewApp(t)
	ref := store.AppRef(key, contract.EnvTest)
	for i := 0; i < 2; i++ { // 可重复执行
		if err := store.CreateAppRoles(ctx, env.Migrator, ref); err != nil {
			t.Fatal(err)
		}
		if err := store.CreateAppSchemas(ctx, env.Migrator, ref); err != nil {
			t.Fatal(err)
		}
		if err := store.GrantAppPrivileges(ctx, env.Migrator, ref); err != nil {
			t.Fatal(err)
		}
	}
	prodN, _ := store.AppNamesFor(key)
	testN, _ := store.AppNamesFor(ref)
	var nRoles, nSchemas int
	if err := env.Migrator.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname LIKE $1`, "zeokeel_app_"+key+"_test_%").Scan(&nRoles); err != nil {
		t.Fatal(err)
	}
	if err := env.Migrator.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE $1`, "app_"+key+"_test%").Scan(&nSchemas); err != nil {
		t.Fatal(err)
	}
	if nRoles != 3 || nSchemas != 3 {
		t.Fatalf("测试环境应有 3 个角色、3 个 schema，得到 %d、%d", nRoles, nSchemas)
	}
	prod := storetest.GrantFingerprint(t, env.Migrator, prodN)
	test := storetest.GrantFingerprint(t, env.Migrator, testN)
	if !slices.Equal(prod, test) {
		t.Fatalf("测试环境授权与正式版不同：\n正式版 %q\n测试版 %q", prod, test)
	}
	if len(prod) < 20 {
		t.Fatalf("授权清单过短，查询可能有误：%q", prod)
	}

	// 删除测试环境（第 6.19.2 节第 4–6 步，<sk> 代入）不影响正式版。
	for i := 0; i < 2; i++ {
		if err := store.RevokeAppRuntime(ctx, env.Migrator, ref); err != nil {
			t.Fatal(err)
		}
		if err := store.DropAppSchemas(ctx, env.Migrator, ref); err != nil {
			t.Fatal(err)
		}
		if err := store.DropAppRoles(ctx, env.Migrator, ref); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.Migrator.QueryRow(ctx, `SELECT (SELECT count(*) FROM pg_roles WHERE rolname LIKE $1) + (SELECT count(*) FROM pg_namespace WHERE nspname LIKE $2)`,
		"zeokeel_app_"+key+"_test_%", "app_"+key+"_test%").Scan(&nRoles); err != nil {
		t.Fatal(err)
	}
	if nRoles != 0 {
		t.Fatalf("测试环境删除后仍有 %d 个角色或 schema", nRoles)
	}
	if after := storetest.GrantFingerprint(t, env.Migrator, prodN); !slices.Equal(prod, after) {
		t.Fatalf("删除测试环境改变了正式版授权：\n前 %q\n后 %q", prod, after)
	}
}

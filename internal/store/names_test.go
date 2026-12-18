package store

import (
	"errors"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestAppNames(t *testing.T) {
	n, err := AppNamesFor("crm")
	if err != nil {
		t.Fatal(err)
	}
	want := AppNames{
		Key: "crm", SK: "crm", Ref: "crm", Schema: "app_crm", SysSchema: "app_crm_sys", TrashSchema: "app_crm_trash", BISchema: "app_crm_bi",
		OwnerRole: "zeokeel_app_crm_owner", MigratorRole: "zeokeel_app_crm_migrator", RWRole: "zeokeel_app_crm_rw",
		BIRole: "zeokeel_app_crm_bi", BILogin: "zeokeel_bi_crm", SQLLogin: "zeokeel_sql_crm",
	}
	if n != want {
		t.Fatalf("got %+v", n)
	}
}

func TestValidateAppKey(t *testing.T) {
	ok := []string{"crm", "a1", strings.Repeat("a", 24)}
	for _, k := range ok {
		if err := ValidateAppKey(k); err != nil {
			t.Errorf("%q 应合法: %v", k, err)
		}
	}
	bad := []string{"", "a", "1crm", "Crm", "crm_x", "crm-x", strings.Repeat("a", 25),
		"platform", "zeokeel", "public", "pg", "sys", "app", "admin", "sql", "bi"}
	for _, k := range bad {
		if err := ValidateAppKey(k); !errors.Is(err, ErrInvalidAppKey) {
			t.Errorf("%q 应非法, got %v", k, err)
		}
	}
	if _, err := AppNamesFor("Bad"); err == nil {
		t.Fatal("非法 key 不得生成名称")
	}
	// 最长角色名 ≤ 63 字节（第 4.2 节）
	n, _ := AppNamesFor(strings.Repeat("a", 24))
	if len(n.MigratorRole) != 45 {
		t.Fatalf("最长角色名长度 = %d, want 45", len(n.MigratorRole))
	}
}

func TestFixedRoleNames(t *testing.T) {
	if RoleAdmin != "zeokeel_admin" || RoleMigrator != "zeokeel_migrator" || RoleRuntime != "zeokeel_runtime" ||
		RolePlatformOwner != "zeokeel_platform_owner" || RolePlatformRW != "zeokeel_platform_rw" {
		t.Fatal("固定角色名与第 4.2 节不一致")
	}
	if SystemUserID != "00000000-0000-7000-8000-000000000001" {
		t.Fatal("system 用户 ID 与第 4.5.2 节不一致")
	}
}

func TestValidateAPIGroup(t *testing.T) {
	for _, g := range []string{"zeokeel.com", "a.b", "x-1.corp.local"} {
		if err := ValidateAPIGroup(g); err != nil {
			t.Errorf("%q 应合法: %v", g, err)
		}
	}
	for _, g := range []string{"", "example", "Paas.example.com", "paas_x.com", "a..b", ".a.b", "a.b.", "-a.b", "a-.b",
		strings.Repeat("a", 60) + ".com"} {
		if err := ValidateAPIGroup(g); err == nil {
			t.Errorf("%q 应非法", g)
		}
	}
}

// 存储定位器 (key, env) → <sk>（第 3.9 节、第 6.20.1 节）。
func TestAppNamesTestEnv(t *testing.T) {
	want := AppNames{
		Key: "crm", Env: contract.EnvTest, SK: "crm_test", Ref: "crm@test",
		Schema: "app_crm_test", SysSchema: "app_crm_test_sys", TrashSchema: "app_crm_test_trash",
		OwnerRole: "zeokeel_app_crm_test_owner", MigratorRole: "zeokeel_app_crm_test_migrator", RWRole: "zeokeel_app_crm_test_rw",
	}
	for _, get := range []func() (AppNames, error){
		func() (AppNames, error) { return AppNamesFor("crm@test") },
		func() (AppNames, error) { return AppNamesForEnv("crm", contract.EnvTest) },
	} {
		n, err := get()
		if err != nil {
			t.Fatal(err)
		}
		if n != want { // 测试环境没有 BI schema、BI 角色与登录角色
			t.Fatalf("got %+v", n)
		}
	}
	p, err := AppNamesForEnv("crm", contract.EnvProd)
	if err != nil || p.Schema != "app_crm" || p.Ref != "crm" {
		t.Fatalf("正式版: %+v %v", p, err)
	}
	// 最长测试角色名 49 字节（第 4.2 节）
	n, _ := AppNamesForEnv(strings.Repeat("a", 24), contract.EnvTest)
	if len(n.MigratorRole) != 50 {
		t.Fatalf("最长测试角色名长度 = %d, want 50", len(n.MigratorRole))
	}
	for _, bad := range []string{"crm@prod", "crm@", "@test", "crm_test", "crm@test@test", "Bad@test"} {
		if _, err := AppNamesFor(bad); !errors.Is(err, ErrInvalidAppKey) {
			t.Errorf("%q 应非法, got %v", bad, err)
		}
	}
	if _, err := AppNamesForEnv("crm", "dev"); err == nil {
		t.Fatal("未知环境应报错")
	}
}

func TestAppRef(t *testing.T) {
	if AppRef("crm", contract.EnvProd) != "crm" || AppRef("crm", contract.EnvTest) != "crm@test" {
		t.Fatal("AppRef")
	}
	if StorageKey("crm", contract.EnvProd) != "crm" || StorageKey("crm", contract.EnvTest) != "crm_test" {
		t.Fatal("StorageKey")
	}
	k, e := SplitAppRef("crm@test")
	if k != "crm" || e != contract.EnvTest {
		t.Fatalf("SplitAppRef = %q %q", k, e)
	}
	k, e = SplitAppRef("crm")
	if k != "crm" || e != contract.EnvProd {
		t.Fatalf("SplitAppRef = %q %q", k, e)
	}
}

func TestNoBIInTestEnv(t *testing.T) {
	if err := EnableAppBI(t.Context(), nil, "crm@test"); !errors.Is(err, ErrNoBIInTestEnv) {
		t.Fatalf("EnableAppBI: %v", err)
	}
	if err := SetBILoginPassword(t.Context(), nil, "crm@test", "x"); !errors.Is(err, ErrNoBIInTestEnv) {
		t.Fatalf("SetBILoginPassword: %v", err)
	}
	if err := EnsureSQLLogin(t.Context(), nil, "crm@test", "x"); !errors.Is(err, ErrNoBIInTestEnv) {
		t.Fatalf("EnsureSQLLogin: %v", err)
	}
}

// ADR-456：库里的 dsl.api_group 必须等于当前二进制的品牌组名；换了品牌的二进制不能接管其他品牌初始化的库。
func TestCheckAPIGroupMatches(t *testing.T) {
	if err := CheckAPIGroupMatches("zeokeel.com", "zeokeel.com"); err != nil {
		t.Fatalf("一致时不应报错: %v", err)
	}
	err := CheckAPIGroupMatches("paas.example.com", "zeokeel.com")
	if err == nil || !strings.Contains(err.Error(), "paas.example.com") || !strings.Contains(err.Error(), "zeokeel.com") {
		t.Fatalf("不一致应报错并写明两个组名，got %v", err)
	}
}

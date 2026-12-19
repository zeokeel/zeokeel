package store

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 固定的 PostgreSQL 角色（第 4.2 节）：前缀来自品牌目录 brand.id（brand.Role 派生，OEM 改 brand 后自动跟随）。
var (
	RoleAdmin         = brand.Role("admin")
	RoleMigrator      = brand.Role("migrator")
	RoleRuntime       = brand.Role("runtime")
	RolePlatformOwner = brand.Role("platform_owner")
	RolePlatformRW    = brand.Role("platform_rw")
)

// PlatformSchema 是平台数据所在 schema。
const PlatformSchema = "platform"

// SystemUserID 是 system 用户的固定 ID（第 4.5.2 节）。
const SystemUserID = "00000000-0000-7000-8000-000000000001"

// RoleAdminID 是每个应用的内置管理员角色 ID（第 00 章）。
const RoleAdminID = "rol_admin"

// RoleDeveloperID 是每个应用的内置应用开发者角色 ID（第 8.3.1 节，ADR-227）。
const RoleDeveloperID = "rol_developer"

// RoleBizAdminID 是每个应用的内置业务管理员角色 ID（第 8.3.1 节，ADR-227）。
const RoleBizAdminID = "rol_biz_admin"

// ErrInvalidAppKey 表示应用 key 不合法。
var ErrInvalidAppKey = errors.New("应用 key 不合法")

// ReservedAppKeys 是保留的应用 key（第 00 章 "保留名"）。
// 应用 key 与 API 组名校验的唯一实现在本包；cmd/zeokeel 与 internal/schema/naming 均转调此处。
// bounded: 只读常量表，初始化后不再写入。
var ReservedAppKeys = map[string]bool{
	"platform": true, brand.ID: true, "public": true, "pg": true, "sys": true,
	"app": true, "admin": true, "sql": true, "bi": true,
}

var appKeyRe = regexp.MustCompile(`^[a-z][a-z0-9]{1,23}$`)

// ValidateAppKey 校验应用 key：^[a-z][a-z0-9]{1,23}$ 且不是保留名。
func ValidateAppKey(key string) error {
	if !appKeyRe.MatchString(key) {
		return fmt.Errorf("%w: %q 应为小写字母开头、2–24 位小写字母或数字（匹配 ^[a-z][a-z0-9]{1,23}$）", ErrInvalidAppKey, key)
	}
	if ReservedAppKeys[key] {
		return fmt.Errorf("%w: %q 是保留名", ErrInvalidAppKey, key)
	}
	return nil
}

// AppNames 是一个应用某个环境的 schema 名与角色名（"应用存储定位器" 的结果，第 4.1 节、第 3.9 节；MVP 只有 schema 模式）。
// 测试环境（v2）以存储键 <sk> = <key>_test 代入，且没有 BI schema、BI 角色与登录角色（对应字段为空）。
type AppNames struct {
	Key          string       // 应用 key
	Env          contract.Env // 环境（零值为正式版）
	SK           string       // 存储键 <sk>：正式版 <key>，测试版 <key>_test
	Ref          string       // 环境限定的应用引用：正式版 <key>，测试版 <key>@test（快照、注册表、instance.loaded 的键）
	Schema       string       // app_<sk>
	SysSchema    string       // app_<sk>_sys
	TrashSchema  string       // app_<sk>_trash
	BISchema     string       // app_<key>_bi（仅正式版）
	OwnerRole    string       // zeokeel_app_<sk>_owner
	MigratorRole string       // zeokeel_app_<sk>_migrator
	RWRole       string       // zeokeel_app_<sk>_rw
	BIRole       string       // zeokeel_app_<key>_bi（仅正式版）
	BILogin      string       // zeokeel_bi_<key>（仅正式版）
	SQLLogin     string       // zeokeel_sql_<key>（仅正式版）
}

// TestRefSuffix 是测试环境应用引用的后缀（"<key>@test"，第 3.9 节）。
const TestRefSuffix = "@test"

// AppRef 返回环境限定的应用引用：正式版为 key，测试版为 "<key>@test"。
func AppRef(key string, env contract.Env) string {
	if env.IsTest() {
		return key + TestRefSuffix
	}
	return key
}

// SplitAppRef 把应用引用拆为 key 与环境（不校验 key）。
func SplitAppRef(ref string) (string, contract.Env) {
	if k, ok := strings.CutSuffix(ref, TestRefSuffix); ok {
		return k, contract.EnvTest
	}
	return ref, contract.EnvProd
}

// StorageKey 返回存储键 <sk>：正式版 <key>，测试版 <key>_test（第 00 章）。
func StorageKey(key string, env contract.Env) string {
	if env.IsTest() {
		return key + "_test"
	}
	return key
}

// AppNamesFor 校验应用引用（"<key>" 或 "<key>@test"）并返回该环境的名称。
func AppNamesFor(ref string) (AppNames, error) {
	key, env := SplitAppRef(ref)
	return AppNamesForEnv(key, env)
}

// AppNamesForEnv 校验 key 并返回 (key, env) 的名称（存储定位器）。
func AppNamesForEnv(key string, env contract.Env) (AppNames, error) {
	if err := ValidateAppKey(key); err != nil {
		return AppNames{}, err
	}
	if env != contract.EnvProd && env != contract.EnvTest {
		return AppNames{}, fmt.Errorf("未知的环境 %q", env)
	}
	sk := StorageKey(key, env)
	n := AppNames{
		Key:          key,
		Env:          env,
		SK:           sk,
		Ref:          AppRef(key, env),
		Schema:       "app_" + sk,
		SysSchema:    "app_" + sk + "_sys",
		TrashSchema:  "app_" + sk + "_trash",
		OwnerRole:    brand.Role("app_" + sk + "_owner"),
		MigratorRole: brand.Role("app_" + sk + "_migrator"),
		RWRole:       brand.Role("app_" + sk + "_rw"),
	}
	if !env.IsTest() {
		n.BISchema = "app_" + key + "_bi"
		n.BIRole = brand.Role("app_" + key + "_bi")
		n.BILogin = brand.Role("bi_" + key)
		n.SQLLogin = brand.Role("sql_" + key)
	}
	return n, nil
}

// dnsLabelRe 匹配单个合法 DNS label：小写字母、数字与 -，非空，且不能以 - 开头或结尾。
var dnsLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// ValidateAPIGroup 校验 DSL API 组名（第 5.2.4 节）：合法 DNS 名，每段为合法 DNS label，
// 至少含一个 .，总长 ≤ 63。这是 API 组名规则的唯一实现。
func ValidateAPIGroup(g string) error {
	bad := func(why string) error {
		return fmt.Errorf("API 组名 %q 无效：%s（应为企业控制的小写域名，如 zeokeel.com）", g, why)
	}
	switch {
	case g == "":
		return bad("不能为空")
	case len(g) > 63:
		return bad("总长不能超过 63 个字符")
	case !strings.Contains(g, "."):
		return bad("至少包含一个 .")
	}
	for label := range strings.SplitSeq(g, ".") {
		if !dnsLabelRe.MatchString(label) {
			return bad("每段只能包含小写字母、数字和 -，不能为空，且不能以 - 开头或结尾")
		}
	}
	return nil
}

// CheckAPIGroupMatches（ADR-456）：库里的 dsl.api_group 必须等于当前二进制的品牌组名。
func CheckAPIGroupMatches(stored, expected string) error {
	if stored != expected {
		return fmt.Errorf("平台库的 API 组名 dsl.api_group=%q 与本程序品牌的 API 组名 %q 不一致：这个库由其他品牌的程序初始化，不能用本程序启动", stored, expected)
	}
	return nil
}

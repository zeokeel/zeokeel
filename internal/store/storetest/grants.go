package storetest

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// GrantFingerprint 返回应用某个环境的角色、schema 与授权的规范化清单（用于对比正式版与测试版的授权，第 6.20.2 节）：
// 名称中的存储键替换为 "<sk>"，只含 owner / migrator / rw 三个功能角色（BI 角色与登录角色除外）。
// 包括：角色属性、成员关系、schema 属主与 ACL、默认权限、应用 schema 中表与列的 ACL 与属主、函数 ACL、
// 平台 schema 上授予这三个角色的表、列与 schema 权限。
func GrantFingerprint(t testing.TB, q store.DBTX, n store.AppNames) []string {
	t.Helper()
	roles := []string{n.OwnerRole, n.MigratorRole, n.RWRole}
	schemas := []string{n.Schema, n.SysSchema, n.TrashSchema}
	repl := []string{}
	for _, r := range []struct{ name, ph string }{
		{n.OwnerRole, "zeokeel_app_<sk>_owner"}, {n.MigratorRole, "zeokeel_app_<sk>_migrator"}, {n.RWRole, "zeokeel_app_<sk>_rw"},
		{n.SysSchema, "app_<sk>_sys"}, {n.TrashSchema, "app_<sk>_trash"}, {n.Schema, "app_<sk>"},
	} {
		repl = append(repl, r.name, r.ph)
	}
	norm := strings.NewReplacer(repl...)
	queries := []string{
		// 角色属性
		`SELECT 'role ' || rolname || ' login=' || rolcanlogin || ' bypassrls=' || rolbypassrls || ' createrole=' || rolcreaterole || ' inherit=' || rolinherit
		   FROM pg_roles WHERE rolname = ANY ($1)`,
		// 成员关系（任一端是三个角色之一）
		`SELECT 'member ' || r.rolname || ' -> ' || m.rolname || ' admin=' || am.admin_option || ' inherit=' || am.inherit_option || ' set=' || am.set_option
		   FROM pg_auth_members am JOIN pg_roles r ON r.oid = am.roleid JOIN pg_roles m ON m.oid = am.member
		  WHERE (r.rolname = ANY ($1) OR m.rolname = ANY ($1)) AND m.rolname <> 'zeokeel_admin'`,
		// schema 属主
		`SELECT 'schema ' || nspname || ' owner=' || pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = ANY ($2)`,
		// schema ACL
		`SELECT 'schemaacl ' || n.nspname || ' ' || coalesce(pg_get_userbyid(a.grantee), 'PUBLIC') || ' ' || a.privilege_type || ' by ' || pg_get_userbyid(a.grantor)
		   FROM pg_namespace n, aclexplode(n.nspacl) a WHERE n.nspname = ANY ($2) OR (n.nspname = 'platform' AND pg_get_userbyid(a.grantee) = ANY ($1))`,
		// 默认权限
		`SELECT 'defacl ' || pg_get_userbyid(d.defaclrole) || ' ' || coalesce(n.nspname, '*') || ' ' || d.defaclobjtype::text || ' '
		        || coalesce(pg_get_userbyid(a.grantee), 'PUBLIC') || ' ' || a.privilege_type
		   FROM pg_default_acl d LEFT JOIN pg_namespace n ON n.oid = d.defaclnamespace, aclexplode(d.defaclacl) a
		  WHERE pg_get_userbyid(d.defaclrole) = ANY ($1)`,
		// 默认权限条目本身（ACL 为空数组表示撤销）
		`SELECT 'defaclrow ' || pg_get_userbyid(d.defaclrole) || ' ' || coalesce(n.nspname, '*') || ' ' || d.defaclobjtype::text || ' n=' || cardinality(d.defaclacl)
		   FROM pg_default_acl d LEFT JOIN pg_namespace n ON n.oid = d.defaclnamespace WHERE pg_get_userbyid(d.defaclrole) = ANY ($1)`,
		// 应用 schema 中的表：属主与 ACL
		`SELECT 'rel ' || n.nspname || '.' || c.relname || ' kind=' || c.relkind::text || ' owner=' || pg_get_userbyid(c.relowner)
		   FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = ANY ($2)`,
		`SELECT 'relacl ' || n.nspname || '.' || c.relname || ' ' || coalesce(pg_get_userbyid(a.grantee), 'PUBLIC') || ' ' || a.privilege_type
		   FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace, aclexplode(c.relacl) a
		  WHERE n.nspname = ANY ($2) OR (n.nspname = 'platform' AND pg_get_userbyid(a.grantee) = ANY ($1))`,
		`SELECT 'colacl ' || n.nspname || '.' || c.relname || '.' || at.attname || ' ' || coalesce(pg_get_userbyid(a.grantee), 'PUBLIC') || ' ' || a.privilege_type
		   FROM pg_attribute at JOIN pg_class c ON c.oid = at.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace, aclexplode(at.attacl) a
		  WHERE (n.nspname = ANY ($2) OR n.nspname = 'platform') AND pg_get_userbyid(a.grantee) = ANY ($1)`,
		// 函数：属主与 ACL
		`SELECT 'func ' || n.nspname || '.' || p.proname || ' owner=' || pg_get_userbyid(p.proowner) || ' acl='
		        || coalesce((SELECT string_agg(coalesce(pg_get_userbyid(a.grantee), 'PUBLIC') || ':' || a.privilege_type, ',' ORDER BY 1)
		                       FROM aclexplode(p.proacl) a), 'default')
		   FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = ANY ($2)`,
	}
	var out []string
	for _, sql := range queries {
		// 每条查询只用到 $1、$2 之一时补上另一个参数的引用（扩展协议要求参数个数一致）。
		if !strings.Contains(sql, "$2") {
			sql += " AND cardinality($2::text[]) >= 0"
		}
		if !strings.Contains(sql, "$1") {
			sql += " AND cardinality($1::text[]) >= 0"
		}
		rows, err := q.Query(context.Background(), sql, roles, schemas)
		if err != nil {
			t.Fatalf("授权清单查询失败: %v\n%s", err, sql)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatalf("授权清单查询失败: %v", err)
		}
		for _, g := range got {
			out = append(out, norm.Replace(g))
		}
	}
	sort.Strings(out)
	return out
}

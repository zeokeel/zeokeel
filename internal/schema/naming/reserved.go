package naming

import (
	"strings"

	"github.com/zeokeel/zeokeel/internal/store"
)

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// ReservedAppKeys 是保留的应用 key（第 00 章 "保留名"）。
// 保留名表的唯一实现在 internal/store，这里保留导出名以兼容调用方。
var ReservedAppKeys = store.ReservedAppKeys

// ReservedDomainNames 是对象名与应用级 Action 名不得使用的领域名（第 00 章、第 10.2 节）。
var ReservedDomainNames = set("file", "approval", "job", "catalog", "confirmation", "dsl", "migration",
	"role", "trash", "ui", "search", "assistant", "comment", "audit", "webhook", "view", "sql", "flow", "bi", "secret")

// GeneratedVerbs 是每个对象生成的能力动词，流转名与对象级 Action 名不得使用（第 10.4.1 节）。
var GeneratedVerbs = []string{"query", "get", "aggregate", "create", "update", "assign", "delete", "restore",
	"history", "share", "unshare", "shares", "bulk_update", "bulk_transition", "bulk_delete", "import", "export"}

var generatedVerbSet = set(GeneratedVerbs...)

// SystemColumns 是每张业务表的系统列（第 4.7 节），按表中顺序。
var SystemColumns = []string{"id", "created_at", "created_by", "updated_at", "updated_by", "owner_id",
	"row_version", "deleted_at", "deleted_by", "_calc_rev"}

var systemColumnSet = set(SystemColumns...)

// PGSystemColumns 是 PostgreSQL 的系统列名。
var PGSystemColumns = set("xmin", "xmax", "cmin", "cmax", "ctid", "tableoid")

// ReservedRoleName 是 DSL 中不得定义的角色名（内置应用负责人）。
const ReservedRoleName = "admin"

// BuiltinRoleNames 是内置应用开发者、业务管理员的保留名：DSL 定义同名角色为警告（ADR-228）。
var BuiltinRoleNames = []string{"developer", "biz_admin"}

// 内置应用开发者、业务管理员的保留常量 ID（第 8.3.1 节），与 AdminRoleID 一样不得被 DSL 使用。
const (
	DeveloperRoleID = "rol_developer"
	BizAdminRoleID  = "rol_biz_admin"
)

// CapabilityApprovalPrefix 是能力审批专用的 Approval 名前缀（第 5.8、10.6.4 节）。
const CapabilityApprovalPrefix = "capability_"

// IsReservedDomainName 报告 name 是否为领域保留名。
func IsReservedDomainName(name string) bool { return ReservedDomainNames[name] }

// IsGeneratedVerb 报告 name 是否为生成动词。
func IsGeneratedVerb(name string) bool { return generatedVerbSet[name] }

// IsSystemColumn 报告 name 是否为业务表系统列（含 _calc_rev）。
func IsSystemColumn(name string) bool { return systemColumnSet[name] }

// IsReservedFieldName 报告 name 是否不得用作字段 api_name：系统列、PG 系统列、以 "_" 开头。
func IsReservedFieldName(name string) bool {
	return systemColumnSet[name] || PGSystemColumns[name] || strings.HasPrefix(name, "_")
}

package model

import (
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

// Entry 是用户在应用中适用于某对象、授予某动作的一个权限条目（第 8.4、8.8 节）。
// 应用 admin 视为 rows = true、无字段限制的条目。
type Entry struct {
	// Rows 是行谓词 rows(e)（已翻译为 SQL，参数从 $1 起编号）；空 SQL 表示 true。
	Rows sqlgen.Fragment
	// When 是动作条件（第 8.7 节，内存中求值）；nil 表示没有。
	When     *expr.Program
	Deny     []string // fields.deny
	ReadOnly []string // fields.readOnly
}

// Subject 是当前用户在应用中的身份（会话变量与 CEL user 变量，第 4.2.3、5.15.1 节）。
type Subject struct {
	UserID      string   // uuid 文本
	RoleIDs     []string // 有效角色 ID（zeokeel.role_ids）
	RoleNames   []string // 本应用中的角色名（CEL user.roles）
	DeptIDs     []string // 所属部门 ID（zeokeel.dept_ids）
	PrimaryDept string   // 主部门 ID；空表示没有（$my_department）
	Admin       bool     // 应用负责人（rol_admin）：全部数据、不受流转 roles 限制
	// BizAdmin 是业务管理员（rol_biz_admin，第 8.3.1 节）：全部数据只读（条目由 authz 编译注入）、可删除他人评论；
	// 会话变量 zeokeel.role_ids 额外含 rol_admin（ADR-240）。
	BizAdmin bool
	// RoleDepts 是按部门授予的角色（ADR-071）适用的部门 ID（已按绑定的“含下级”展开）：角色 ID → 部门 ID。
	// 只含至少有一条按部门绑定的角色；不在其中的角色按 DeptIDs 计算部门范围。
	RoleDepts map[string][]string
	Level     int // 职级（主岗位职级，CEL user.level，ADR-070）
	// CompanyIDs 是所属公司、PrimaryCompany 是主公司（ADR-095；CEL user.companies / user.company、rows.scope: company）。
	CompanyIDs     []string
	PrimaryCompany string
}

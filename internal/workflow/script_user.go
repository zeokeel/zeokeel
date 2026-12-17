package workflow

import (
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/workflow/script"
)

// scriptUserOf 把 CEL 的 user 转为脚本的 ctx.user（两者同源，含主公司与所属公司，ADR-095）；nil 为空用户。
func scriptUserOf(u *expr.User) script.User {
	if u == nil {
		return script.User{}
	}
	return script.User{ID: u.ID, Roles: u.Roles, Departments: u.Departments, PrimaryDepartment: u.PrimaryDepartment,
		Company: u.Company, Companies: u.Companies}
}

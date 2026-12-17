package authz

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

//go:embed org.sql
var orgSQLFile string

var orgSQL = parseNamedSQL(orgSQLFile)

// Org 实现 expr.Org：基于汇报关系闭包（platform.user_closure）与部门闭包（platform.department_closure、
// platform.user_department）判定，语义与 sqlgen 对 isSubordinateOf / inDepartment 的 SQL 翻译一致（第 8.6 节）。
// 每次查询以 zeokeel_platform_rw 只读事务执行；由 cmd/zeokeel 注入写入管道（WriteInput.Org）与流程求值。
type Org struct {
	db store.Beginner
}

// NewOrg 创建 Org；db 为 runtime 连接池（zeokeel_runtime）。
func NewOrg(db store.Beginner) *Org { return &Org{db: db} }

// IsSubordinateOf 报告 userID 是否为 managerID 的直接或间接下属（本人不算）。ID 不是 uuid 时为 false。
func (o *Org) IsSubordinateOf(ctx context.Context, userID, managerID string) (bool, error) {
	return o.exists(ctx, "is_subordinate", userID, managerID)
}

// InDepartment 报告 userID 是否属于 deptID 或其下级部门。ID 不是 uuid 时为 false。
func (o *Org) InDepartment(ctx context.Context, userID, deptID string) (bool, error) {
	return o.exists(ctx, "in_department", userID, deptID)
}

// DeptUnder 报告部门 deptID 是否为 ancestorID 本身或其下级部门（expr.DeptOrg）。ID 不是 uuid 时为 false。
func (o *Org) DeptUnder(ctx context.Context, deptID, ancestorID string) (bool, error) {
	return o.exists(ctx, "dept_under", deptID, ancestorID)
}

func (o *Org) exists(ctx context.Context, name, a, b string) (bool, error) {
	x, err1 := uuid.Parse(a)
	y, err2 := uuid.Parse(b)
	if err1 != nil || err2 != nil {
		return false, nil
	}
	var ok bool
	err := store.InTx(ctx, o.db, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, orgSQL[name], x, y).Scan(&ok) })
	if err != nil {
		return false, fmt.Errorf("查询组织关系: %w", err)
	}
	return ok, nil
}

package platform

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 可能减少平台管理员的写操作（解除 platform_admin 绑定、停用用户、移出或删除用户组）必须保证
// 操作之后仍至少有一个有效的平台管理员：status = active、非服务账号，直接绑定或经用户组绑定。

// lockAdminSet 以事务级咨询锁串行化这些操作，避免两个并发事务各自移除一个管理员后都通过检查。
// 必须在修改之前调用。
func lockAdminSet(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('zeokeel.platform_admin'))`); err != nil {
		return fmt.Errorf("锁定平台管理员集合: %w", err)
	}
	return nil
}

// ensureAdminRemains 在修改之后（同一事务）检查仍有有效的平台管理员，否则返回 conflict（事务回滚）。
func ensureAdminRemains(ctx context.Context, tx pgx.Tx) error {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (
  SELECT 1 FROM platform.users u
   WHERE u.status = 'active' AND NOT u.is_service
     AND EXISTS (SELECT 1 FROM platform.role_binding rb
                  WHERE rb.role = 'platform_admin'
                    AND ((rb.subject_type = 'user' AND rb.subject_id = u.id)
                      OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = u.id)))))`).Scan(&ok)
	if err != nil {
		return fmt.Errorf("检查平台管理员: %w", err)
	}
	if !ok {
		e := contract.Errorf(contract.CodeConflict, "不能移除或停用最后一个平台管理员")
		e.Hint = "请先把平台管理员角色授予其他用户"
		return e
	}
	return nil
}

// ensureNotLocalAdmin 拒绝停用平台本地管理员（有本地密码、非服务账号、直接或经用户组绑定 platform_admin，ADR-552）：
// 账号密码登录关闭后，他们是外部登录方式全部失效时唯一能进来的人（ADR-551）。要停用先撤销其平台管理员角色。
func ensureNotLocalAdmin(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var local bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (
  SELECT 1 FROM platform.users u
   WHERE u.id = $1 AND u.password_hash IS NOT NULL AND NOT u.is_service
     AND EXISTS (SELECT 1 FROM platform.role_binding rb
                  WHERE rb.role = 'platform_admin'
                    AND ((rb.subject_type = 'user' AND rb.subject_id = u.id)
                      OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = u.id)))))`, id).Scan(&local)
	if err != nil {
		return fmt.Errorf("检查平台本地管理员: %w", err)
	}
	if local {
		e := contract.Errorf(contract.CodeConflict, "平台本地管理员不能停用，如需停用请先在 \"平台角色\" 撤销其平台管理员角色")
		e.Hint = "平台本地管理员是外部登录失效时的兜底入口；如需停用，请先在 \"平台角色\" 撤销其平台管理员角色"
		return e
	}
	return nil
}

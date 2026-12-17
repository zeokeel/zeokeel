package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// onlyAdmins 把平台管理员绑定临时替换为给定的绑定，测试结束时恢复（本包测试串行执行）。
func (e *testEnv) onlyAdmins(t *testing.T, bindings ...[2]any) {
	t.Helper()
	type row struct {
		typ string
		id  uuid.UUID
	}
	var saved []row
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM platform.role_binding WHERE role = 'platform_admin' RETURNING subject_type, subject_id`)
		if err != nil {
			return err
		}
		saved, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var x row
			return x, r.Scan(&x.typ, &x.id)
		})
		if err != nil {
			return err
		}
		for _, b := range bindings {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', $1, $2)`, b[0], b[1]); err != nil {
				return err
			}
		}
		return nil
	})
	t.Cleanup(func() {
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM platform.role_binding WHERE role = 'platform_admin'`); err != nil {
				return err
			}
			for _, r := range saved {
				if _, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', $1, $2)`, r.typ, r.id); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// 禁止移除或停用最后一个平台管理员：解除绑定、停用用户、移出 / 删除承载角色的用户组都要检查。
func TestLastPlatformAdminGuard(t *testing.T) {
	e := newTestEnv(t)
	a := e.seedUser(t, uniq("pa"))
	b := e.seedUser(t, uniq("pb"))
	g := e.seedGroup(t, uniq("管理员组"), b)
	e.onlyAdmins(t, [2]any{"user", a})
	caller := principal(a)

	unbindA := map[string]any{"role": "platform_admin", "subjectType": "user", "subjectId": a}
	_, err := e.invoke(t, caller, "platform.role.unbind", unbindA)
	wantCode(t, err, contract.CodeConflict)
	// 由另一用户发起（停用自己另有 invalid_input 检查，ADR-044）
	_, err = e.invoke(t, principal(b), "platform.user.disable", map[string]any{"id": a})
	wantCode(t, err, contract.CodeConflict)

	// 经用户组仍有管理员时可以解除直接绑定
	e.mustInvoke(t, caller, "platform.role.bind", map[string]any{"role": "platform_admin", "subjectType": "group", "subjectId": g})
	e.mustInvoke(t, caller, "platform.role.unbind", unbindA)
	_, err = e.invoke(t, caller, "platform.group.remove_member", map[string]any{"id": g, "userIds": []uuid.UUID{b}})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.invoke(t, caller, "platform.group.delete", map[string]any{"id": g})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.invoke(t, caller, "platform.user.disable", map[string]any{"id": b})
	wantCode(t, err, contract.CodeConflict)

	// 停用的用户不算管理员
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'user', $1)`, a)
	e.exec(t, `UPDATE platform.users SET status = 'disabled' WHERE id = $1`, a)
	_, err = e.invoke(t, caller, "platform.user.disable", map[string]any{"id": b})
	wantCode(t, err, contract.CodeConflict)
	e.exec(t, `UPDATE platform.users SET status = 'active' WHERE id = $1`, a)
	e.mustInvoke(t, caller, "platform.user.disable", map[string]any{"id": b})
	// 解除审计员等其他角色不受限制
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('auditor', 'user', $1)`, a)
	e.mustInvoke(t, caller, "platform.role.unbind", map[string]any{"role": "auditor", "subjectType": "user", "subjectId": a})
}

package platform

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ErrAppNotReady 表示应用的角色或系统表尚不存在（provisioning、部分创建或已删除）。
var ErrAppNotReady = errors.New("应用尚未就绪")

var _ SubjectSource = (*Service)(nil)

// Subject 读取调用者的状态与平台角色（直接绑定 + 所在用户组绑定，第 8.3 节）。用户不存在时返回零值（不 active）。
func (s *Service) Subject(ctx context.Context, userID uuid.UUID) (Subject, error) {
	var sub Subject
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM platform.users WHERE id = $1`, userID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		sub.Active = status == UserActive
		sub.System = userID == contract.SystemUserID
		sub.PlatformRoles, err = platformRoles(ctx, tx, userID)
		return err
	})
	if err != nil {
		return Subject{}, fmt.Errorf("读取用户 %s: %w", userID, err)
	}
	return sub, nil
}

func platformRoles(ctx context.Context, tx pgx.Tx, userID uuid.UUID) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT role FROM platform.role_binding
WHERE (subject_type = 'user' AND subject_id = $1)
   OR (subject_type = 'group' AND subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = $1))
ORDER BY role`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// AnyAppBuiltinRoles 报告用户在任一 active 应用（正式版）中是否持有各内置角色（第 8.11 节、ADR-227）：
// 负责人 / 开发者 → platform.position.list、platform.app.import；负责人 / 业务管理员 → platform.group.list / get。
func (s *Service) AnyAppBuiltinRoles(ctx context.Context, userID uuid.UUID) (AppBuiltinRoles, error) {
	var out AppBuiltinRoles
	if s.d.Roles == nil {
		return out, contract.Errorf(contract.CodeUnavailable, "应用角色服务未启用")
	}
	apps, err := s.activeAppKeys(ctx)
	if err != nil {
		return out, err
	}
	for _, app := range apps {
		roles, err := s.appRoleIDs(ctx, app, userID)
		if errors.Is(err, ErrAppNotReady) {
			continue
		}
		if err != nil {
			return out, err
		}
		out = out.with(roles)
		if out.Owner && out.Developer && out.BizAdmin {
			break
		}
	}
	return out, nil
}

// with 合并一个应用中的有效角色 ID。
func (b AppBuiltinRoles) with(roles []string) AppBuiltinRoles {
	for _, r := range roles {
		switch r {
		case store.RoleAdminID:
			b.Owner = true
		case store.RoleDeveloperID:
			b.Developer = true
		case store.RoleBizAdminID:
			b.BizAdmin = true
		}
	}
	return b
}

func (s *Service) activeAppKeys(ctx context.Context) ([]string, error) {
	return s.appKeysWhere(ctx, `status = 'active'`)
}

func (s *Service) appKeysWhere(ctx context.Context, where string) ([]string, error) {
	var keys []string
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT key FROM platform.app WHERE `+where+` ORDER BY key`)
		if err != nil {
			return err
		}
		keys, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取应用列表: %w", err)
	}
	return keys, nil
}

// appRoleIDs 通过注入的 AppRoles（authz.Subjects）读取有效角色；应用未就绪时返回 ErrAppNotReady。
func (s *Service) appRoleIDs(ctx context.Context, app string, userID uuid.UUID) ([]string, error) {
	if s.d.Roles == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "应用角色服务未启用")
	}
	roles, err := s.d.Roles.AppRoleIDs(ctx, app, userID)
	if appMissing(err) {
		return nil, fmt.Errorf("应用 %s: %w", app, ErrAppNotReady)
	}
	if err != nil {
		return nil, fmt.Errorf("读取应用 %s 的角色: %w", app, err)
	}
	return roles, nil
}

// appTx 以 zeokeel_app_<key>_rw 执行只读事务（系统表无 RLS，会话只设置 user_id）。
func (s *Service) appTx(ctx context.Context, app string, userID uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, names store.AppNames) error) error {
	names, err := store.AppNamesFor(app)
	if err != nil {
		return contract.Wrap(contract.CodeNotFound, err, "应用不存在")
	}
	err = store.InTx(ctx, s.d.DB, store.TxOptions{Role: names.RWRole, ReadOnly: true,
		Session: store.Session{UserID: userID.String(), RoleIDs: []string{}, DeptIDs: []string{}}},
		func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, names) })
	if appMissing(err) {
		return fmt.Errorf("应用 %s: %w", app, ErrAppNotReady)
	}
	if err != nil {
		return fmt.Errorf("读取应用 %s 的角色: %w", app, err)
	}
	return nil
}

// appMissing 报告错误是否表示应用的角色、schema 或系统表不存在。
func appMissing(err error) bool {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		return false
	}
	switch pe.Code {
	case pgerrcode.UndefinedTable, pgerrcode.InvalidSchemaName, pgerrcode.UndefinedObject,
		pgerrcode.InvalidParameterValue, pgerrcode.InsufficientPrivilege:
		return true
	}
	return false
}

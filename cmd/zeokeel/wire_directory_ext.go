package main

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/workflow"
)

// 入站接口与公开表单的 runAs 可以是服务账号（ADR-081 第 3 条）：wfDirectory 另实现 workflow.ServiceUsers。
var _ workflow.ServiceUsers = wfDirectory{}

// ServiceUserByName 按用户名查找启用的服务账号；不存在、不是服务账号或已停用时 ok = false。
func (d wfDirectory) ServiceUserByName(ctx context.Context, name string) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := d.w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.users WHERE username = $1 AND is_service AND status = 'active'`, name).Scan(&id)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, err
	}
	return id, true, nil
}

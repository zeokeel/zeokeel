package platform

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// AppLaunched 报告应用是否已上线（platform.app.launched_at 非空，第 6.20.7 节）；
// 供 <app>.ui.manifest 的 app.launched（站点 "应用尚未发布" 状态，第 12.12.1 节）。应用不存在时返回 not_found。
func (s *Service) AppLaunched(ctx context.Context, app string) (bool, error) {
	var launched bool
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT launched_at IS NOT NULL FROM platform.app WHERE key = $1 AND status <> 'deleted'`, app).
			Scan(&launched)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, contract.Errorf(contract.CodeNotFound, "应用 %s 不存在", app)
	}
	if err != nil {
		return false, fmt.Errorf("读取应用 %s 上线状态: %w", app, err)
	}
	return launched, nil
}

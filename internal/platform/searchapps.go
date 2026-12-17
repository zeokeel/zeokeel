package platform

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

//go:embed searchapps.sql
var searchAppsSQLText string

var searchAppsSQL = parseNamedSQL(searchAppsSQLText)

// LaunchedApp 是一个已上线、active 的应用。
type LaunchedApp struct {
	Key  string
	Name string
}

// ProdAppsOf 返回用户在正式版中有任一有效角色的已上线 active 应用（全局搜索的范围，ADR-094；与 platform.app.list 的 myAccess.prod 同一判定）。
// 系统表未就绪的应用跳过。
func (s *Service) ProdAppsOf(ctx context.Context, user uuid.UUID) ([]LaunchedApp, error) {
	var apps []LaunchedApp
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, namedQ(searchAppsSQL, "searchapps.sql", "launched_active_apps"))
		if err != nil {
			return err
		}
		apps, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (LaunchedApp, error) {
			var a LaunchedApp
			return a, r.Scan(&a.Key, &a.Name)
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取应用: %w", err)
	}
	out := apps[:0]
	for _, a := range apps {
		roles, err := s.appRoleIDs(ctx, a.Key, user)
		if errors.Is(err, ErrAppNotReady) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if len(roles) > 0 {
			out = append(out, a)
		}
	}
	return out, nil
}

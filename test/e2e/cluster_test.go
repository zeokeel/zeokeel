package e2e

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// resetCluster 删除上一个端到端测试在同一 PG 容器中留下的部署（zeokeel 库与 zeokeel_* 集群角色），
// 使同一测试进程中的多个验收测试都能从第 15.3.2 节第 1 步开始。
func resetCluster(ctx context.Context, conn *pgx.Conn) error {
	if _, err := conn.Exec(ctx, `DROP DATABASE IF EXISTS zeokeel WITH (FORCE)`); err != nil {
		return fmt.Errorf("删除 zeokeel 库: %w", err)
	}
	rows, err := conn.Query(ctx, `SELECT rolname FROM pg_roles WHERE rolname LIKE 'zeokeel%' ORDER BY length(rolname) DESC`)
	if err != nil {
		return err
	}
	roles, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, r := range roles {
		if _, err := conn.Exec(ctx, `DROP ROLE `+pgx.Identifier{r}.Sanitize()); err != nil {
			return fmt.Errorf("删除角色 %s: %w", r, err)
		}
	}
	return nil
}

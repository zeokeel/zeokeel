package federation

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// 平台库迁移 0003_federation 建立四张表，zeokeel_platform_rw 有 DML 权限（规格第 10.14.8 节）。
func TestMigrationCreatesFederationTables(t *testing.T) {
	env := storetest.New(t)
	for _, tbl := range []string{"fed_server", "fed_tool", "fed_credential", "fed_oauth_state"} {
		rwTx(t, env, func(ctx context.Context, tx pgx.Tx) error {
			var ok bool
			err := tx.QueryRow(ctx, `SELECT has_table_privilege('zeokeel_platform_rw', 'platform.'||$1, 'SELECT, INSERT, UPDATE, DELETE')`, tbl).Scan(&ok)
			if err != nil {
				t.Errorf("%s: %v", tbl, err)
				return nil
			}
			if !ok {
				t.Errorf("%s: zeokeel_platform_rw 缺少 DML 权限", tbl)
			}
			return nil
		})
	}
}

// 迁移 0006_federation_apikey_sync：服务级 API key 密文、定时同步所用的凭据用户与最近一次同步错误（规格第 10.14.8 节）。
func TestMigrationAddsAPIKeyAndSyncColumns(t *testing.T) {
	env := storetest.New(t)
	rwTx(t, env, func(ctx context.Context, tx pgx.Tx) error {
		for _, col := range []string{"api_key", "sync_user", "sync_error"} {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
WHERE table_schema = 'platform' AND table_name = 'fed_server' AND column_name = $1`, col).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Errorf("fed_server 缺少列 %s", col)
			}
		}
		return nil
	})
}

package platform

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// seedConnectorExamples 为契约测试准备连接器示例（ADR-382～384）：导入演示连接器 demo、开放给全员、允许个人授权，
// 并登记假驱动与只放行 open.example.com 的连通性探测。
func (e *testEnv) seedConnectorExamples(t *testing.T) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, tb := range []string{"connector_grant", "connector_option", "connector_account", "connector_session_off", "connector_call", "connector_package"} {
			if _, err := tx.Exec(ctx, `DELETE FROM platform.`+tb); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.connector_grant (connector, subject_type, created_at) VALUES ('demo', 'all', now())`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.connector_option (connector, allow_personal_auth, updated_at) VALUES ('demo', true, now())`)
		return err
	})
	// 演示连接器依赖飞书企业应用：保存一份应用凭据（已有飞书身份源时只合并凭据）。
	e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "feishu", "appId": "cli_example", "secret": "example-secret"})
	dir := filepath.Join(t.TempDir(), "connectors")
	_, err := ImportConnectors(context.Background(), ConnectorImportOptions{Dir: dir, TarPath: writeConnectorTar(t, demoConnectorFiles("demo", "1.0.0"))})
	require.NoError(t, err)
	e.svc.SetConnectorsDir(dir)
	e.svc.RegisterConnectorDriver("demo", &fakeConnectorDriver{doneAfter: 1})
	e.svc.SetConnectorProbe(func(_ context.Context, host string) error {
		if host == "open.example.com" {
			return nil
		}
		return errors.New("dial tcp: no route")
	})
}

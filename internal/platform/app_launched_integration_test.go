package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// AppLaunched：launched_at 非空为已上线（ui.manifest 的 app.launched，第 12.12.1 节）。
func TestAppLaunched(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	ctx := context.Background()
	k := appKey()
	e.exec(t, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, 'x', 'active', $3, now())`,
		uuid.Must(uuid.NewV7()), k, contract.SystemUserID)
	got, err := e.svc.AppLaunched(ctx, k)
	if err != nil || got {
		t.Fatalf("构建中：got %v, %v", got, err)
	}
	e.exec(t, `UPDATE platform.app SET launched_at = now() WHERE key = $1`, k)
	if got, err = e.svc.AppLaunched(ctx, k); err != nil || !got {
		t.Fatalf("已上线：got %v, %v", got, err)
	}
	_, err = e.svc.AppLaunched(ctx, "no_such_app")
	wantCode(t, err, contract.CodeNotFound)
}

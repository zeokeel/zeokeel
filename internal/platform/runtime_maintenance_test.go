package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// fakeStaleEngine 在 fake 引擎上实现 RuntimeStaleCleaner，记录调用参数。
type fakeStaleEngine struct {
	*fakeRuntimeEngine
	calls []time.Duration
}

func (f *fakeStaleEngine) CleanupStaleExecs(ctx context.Context, olderThan time.Duration) (sandbox.StaleCleanup, error) {
	f.calls = append(f.calls, olderThan)
	return sandbox.StaleCleanup{ExecDirs: []string{"/users/u/sessions/r/exec-1"}}, nil
}

// 评审 #5 / ADR-189：serve 内周期维护——TTL 到期运行时被自动回收（不再等下一次执行或人工 gc），
// 遗留执行资源被清理，活跃运行时的磁盘用量被刷新。
func TestRuntimeMaintenanceExpiresAndRefreshes(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	fe := &fakeStaleEngine{fakeRuntimeEngine: eng}
	e.svc.SetRuntimeEngine(fe)
	user := e.seedUser(t, uniq("rt-maint"))
	expired, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	live, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	e.exec(t, `UPDATE platform.user_runtime SET expires_at = now() - interval '1 minute' WHERE id = $1`, expired.ID)
	eng.setPath(live.UpperDir, 3<<20)
	eng.setPath(live.WorkspaceDir, 2<<20)
	sharedRuntimeDisk.drop(live.ID)

	res := e.svc.RuntimeMaintenance(ctx)
	assert.Empty(t, res.Errors)
	require.NotNil(t, res.GC)
	assert.False(t, res.Empty())
	got, _, err := e.svc.GetRuntime(ctx, expired.ID)
	require.NoError(t, err)
	assert.Equal(t, RuntimeStateStopped, got.State, "TTL 到期的运行时应被周期任务回收")
	got, _, err = e.svc.GetRuntime(ctx, live.ID)
	require.NoError(t, err)
	assert.Equal(t, RuntimeStateRunning, got.State)
	require.Equal(t, []time.Duration{RuntimeStaleExecAge}, fe.calls)
	u, ok := cachedRuntimeDisk(live.ID)
	require.True(t, ok, "活跃运行时用量应被刷新")
	assert.EqualValues(t, 2, u.UsedMB(), "用量只计工作区（ADR-462），会话可写层不计入")
	_, ok = cachedRuntimeDisk(expired.ID)
	assert.False(t, ok, "已回收运行时不应保留用量缓存")
}

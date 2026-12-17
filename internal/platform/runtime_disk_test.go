package platform

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 评审 #3 / ADR-188：disk_mb 真正生效——upper + workspace 已达上限时拒绝新的执行，并给出业务化提示。
func TestRuntimeDiskQuotaRejectsWhenFull(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	user := e.seedUser(t, uniq("rt-disk"))
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	require.Greater(t, rt.DiskMB, 0)

	eng.setPath(rt.UpperDir, 10<<20)
	eng.setPath(rt.WorkspaceDir, int64(rt.DiskMB)<<20)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Actor: &user, Command: []string{"echo", "hi"}})
	require.Error(t, err)
	var ce *contract.Error
	require.True(t, errors.As(err, &ce), "应返回 contract.Error: %v", err)
	assert.Equal(t, contract.CodeConflict, ce.Code)
	assert.Contains(t, ce.Message, "工作区已满")
	assert.Contains(t, ce.Message, "请清理文件")
	assert.NotEmpty(t, ce.Hint)
	assert.Empty(t, eng.execs, "已满时不应启动沙箱")

	// 清理后可以继续执行（执行前重新测量，不沿用已满的缓存超过新鲜度窗口）。
	eng.setPath(rt.WorkspaceDir, 1<<20)
	sharedRuntimeDisk.drop(rt.ID)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Actor: &user, Command: []string{"echo", "hi"}})
	require.NoError(t, err)

	// 运行时用量对员工可见：platform.runtime.mine 返回 usedMB / limitMB。
	res, err := e.invokeSpec(t, e.svc.runtimeSpecs(), principal(user), "platform.runtime.mine", map[string]any{})
	require.NoError(t, err)
	out := res.Value.(map[string]any)
	assert.Equal(t, true, out["enabled"])
	ws := out["workspace"].(map[string]any)
	assert.EqualValues(t, rt.DiskMB, ws["limitMB"])
	assert.EqualValues(t, 11, ws["usedMB"])
	assert.Equal(t, false, ws["full"])
	items := out["runtimes"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	assert.Equal(t, rt.ID.String(), item["id"])
	assert.EqualValues(t, rt.DiskMB, item["limitMB"])
}

// 执行期间超限：周期测量发现超额即终止本次命令，结果落库并返回"工作区已满"。
func TestRuntimeDiskQuotaKillsRunawayExec(t *testing.T) {
	ctx := context.Background()
	old := runtimeDiskWatchInterval
	runtimeDiskWatchInterval = 20 * time.Millisecond
	t.Cleanup(func() { runtimeDiskWatchInterval = old })
	e, eng := newRuntimeTestEnv(t, nil)
	user := e.seedUser(t, uniq("rt-disk2"))
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		eng.setPath(rt.UpperDir, int64(rt.DiskMB+5)<<20) // 模拟 dd 写满
		select {
		case <-ctx.Done():
			now := time.Now()
			return &sandbox.ExecResult{ExitCode: 137, Canceled: true, StartedAt: now, EndedAt: now}, sandbox.ErrCanceled
		case <-time.After(5 * time.Second):
			t.Error("超限后应终止命令")
			now := time.Now()
			return &sandbox.ExecResult{ExitCode: 0, StartedAt: now, EndedAt: now}, nil
		}
	})
	out, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Actor: &user, Command: []string{"dd"}})
	require.Error(t, err)
	var ce *contract.Error
	require.True(t, errors.As(err, &ce), "应返回 contract.Error: %v", err)
	assert.Contains(t, ce.Message, "工作区已满")
	require.NotNil(t, out, "结果应已落库")
	found := false
	for _, w := range out.Warnings {
		if strings.Contains(w, "本次命令已被终止") {
			found = true
		}
	}
	assert.True(t, found, "执行结果应带业务化告警: %v", out.Warnings)
}

// ADR-269：磁盘镜像模式（硬限制）下用量来自 statfs，不遍历目录、执行中不测量杀命令；写满时给业务化提示。
func TestRuntimeDiskImageModeUsesStatfs(t *testing.T) {
	ctx := context.Background()
	old := runtimeDiskWatchInterval
	runtimeDiskWatchInterval = 20 * time.Millisecond
	t.Cleanup(func() { runtimeDiskWatchInterval = old })
	e, eng := newRuntimeTestEnv(t, nil)
	user := e.seedUser(t, uniq("rt-diskimg"))
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	limit := int64(rt.DiskMB) << 20
	eng.setDiskImage(user.String(), sandbox.DiskUsage{TotalBytes: limit, UsedBytes: 150 << 20, AvailBytes: limit - 150<<20})
	// 目录遍历口径即使超限也不应生效（镜像模式只看 statfs）
	eng.setPath(rt.WorkspaceDir, limit*2)
	eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		time.Sleep(80 * time.Millisecond) // 跨过多个测量间隔：镜像模式不应终止命令
		now := time.Now()
		return &sandbox.ExecResult{ExitCode: 1, StartedAt: now, EndedAt: now,
			StderrHead: []byte("dd: error writing '/mnt/workspace/big': No space left on device\n")}, ctx.Err()
	})
	out, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Actor: &user, Command: []string{"dd"}})
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Contains(t, strings.Join(out.Warnings, "；"), "工作区已满（已用 150 MB")

	res, err := e.invokeSpec(t, e.svc.runtimeSpecs(), principal(user), "platform.runtime.mine", map[string]any{})
	require.NoError(t, err)
	ws := res.Value.(map[string]any)["workspace"].(map[string]any)
	assert.EqualValues(t, 150, ws["usedMB"])
	assert.EqualValues(t, rt.DiskMB, ws["limitMB"])

	// 写满（可用 < 1MB）：执行前直接拒绝
	eng.setDiskImage(user.String(), sandbox.DiskUsage{TotalBytes: limit, UsedBytes: limit - 512<<10, AvailBytes: 512 << 10})
	sharedRuntimeDisk.drop(rt.ID)
	n := len(eng.execs)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Actor: &user, Command: []string{"echo"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "工作区已满")
	assert.Len(t, eng.execs, n, "已满时不应启动沙箱")
}

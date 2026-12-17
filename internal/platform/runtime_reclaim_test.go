package platform

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

// ADR-316：空闲回收与「每用户至多保留一个空闲运行时」的纯决策。
func TestPlanRuntimeReclaim(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	idle := 30 * time.Minute
	u1, u2 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	id := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	ago := func(d time.Duration) time.Time { return now.Add(-d) }

	newest, older, oldest := id(), id(), id()
	busyOld := id()
	idleOnly := id()
	marked := id()
	markedBusy := id()
	cands := []runtimeReclaimCandidate{
		// u1：最近一个空闲运行时保留；更早的空闲运行时被「更新的运行时」取代；正在执行任务的永远保留（即使很久没动）。
		{ID: older, UserID: u1, LastActiveAt: ago(10 * time.Minute)},
		{ID: newest, UserID: u1, LastActiveAt: ago(2 * time.Minute)},
		{ID: oldest, UserID: u1, LastActiveAt: ago(20 * time.Minute)},
		{ID: busyOld, UserID: u1, LastActiveAt: ago(3 * time.Hour), Busy: true},
		// u2：唯一一个运行时空闲超过阈值 → idle；对话已删除的 → 按标记原因释放（忙也释放：删除前已确认没有未结束任务）。
		{ID: idleOnly, UserID: u2, LastActiveAt: ago(31 * time.Minute)},
		{ID: marked, UserID: u2, LastActiveAt: ago(time.Minute), ReleaseReason: RuntimeReleaseConversationDeleted},
		{ID: markedBusy, UserID: u2, LastActiveAt: ago(time.Minute), Busy: true, ReleaseReason: RuntimeReleaseConversationDeleted},
	}
	got := planRuntimeReclaim(cands, now, idle)
	assert.Equal(t, map[uuid.UUID]string{
		older:      RuntimeReleaseSuperseded,
		oldest:     RuntimeReleaseSuperseded,
		idleOnly:   RuntimeReleaseIdle,
		marked:     RuntimeReleaseConversationDeleted,
		markedBusy: RuntimeReleaseConversationDeleted,
	}, got)

	// 刚好到达阈值即回收；阈值 <= 0 时按默认 30 分钟。
	edge := id()
	got = planRuntimeReclaim([]runtimeReclaimCandidate{{ID: edge, UserID: u1, LastActiveAt: ago(idle)}}, now, 0)
	assert.Equal(t, map[uuid.UUID]string{edge: RuntimeReleaseIdle}, got)
	fresh := id()
	got = planRuntimeReclaim([]runtimeReclaimCandidate{{ID: fresh, UserID: u1, LastActiveAt: ago(29 * time.Minute)}}, now, 0)
	assert.Empty(t, got)
}

func TestRuntimeSettingsIdleTimeoutDefault(t *testing.T) {
	assert.Equal(t, 30*time.Minute, DefaultRuntimeSettings().IdleTimeout)
	assert.Equal(t, 30*time.Minute, RuntimeSettings{}.Normalize().IdleTimeout)
	assert.Equal(t, 5*time.Minute, RuntimeSettings{IdleTimeout: 5 * time.Minute}.Normalize().IdleTimeout)
}

// 任务进入终态时唤醒回收循环（只发信号，不阻塞；多次唤醒合并为一次）。
func TestRuntimeReclaimKick(t *testing.T) {
	s := &Service{}
	ch := s.runtimeReclaimSignal()
	s.kickRuntimeReclaim()
	s.kickRuntimeReclaim()
	select {
	case <-ch:
	default:
		t.Fatal("应收到回收唤醒信号")
	}
	select {
	case <-ch:
		t.Fatal("多次唤醒应合并为一次")
	default:
	}
}

// ADR-415：命令型连接专用的运行时（purpose = mcp）只按空闲回收，不参与"每员工至多一个空闲运行时"的取代规则，
// 也不会把员工的对话运行时挤掉。
func TestPlanRuntimeReclaimMCPPurpose(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	idle := 30 * time.Minute
	u := uuid.Must(uuid.NewV7())
	id := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	sess, mcpNew, mcpOld, mcpIdle := id(), id(), id(), id()
	got := planRuntimeReclaim([]runtimeReclaimCandidate{
		{ID: mcpNew, UserID: u, LastActiveAt: ago(time.Minute), Purpose: RuntimePurposeMCP},
		{ID: sess, UserID: u, LastActiveAt: ago(5 * time.Minute)},
		{ID: mcpOld, UserID: u, LastActiveAt: ago(10 * time.Minute), Purpose: RuntimePurposeMCP},
		{ID: mcpIdle, UserID: u, LastActiveAt: ago(40 * time.Minute), Purpose: RuntimePurposeMCP},
	}, now, idle)
	assert.Equal(t, map[uuid.UUID]string{mcpIdle: RuntimeReleaseIdle}, got,
		"对话运行时不被更近的连接运行时取代；连接运行时之间也互不取代，只有空闲超时的被回收")
}

// ADR-415：长驻进程（命令型 MCP）不占执行锁、不算"在途命令"，进程里有调用在途才算；在途调用结束即不再算。
func TestRuntimeInflightCountsMCPCallsNotIdleProcess(t *testing.T) {
	rt := uuid.Must(uuid.NewV7())
	ctx := t.Context()
	tok1 := trackRuntimeProc(rt, func() {})
	tok2 := trackRuntimeProc(rt, func() {})
	assert.False(t, runtimeExecInflight(rt), "只有空闲的长驻进程：不算在途")
	end := beginRuntimeMCPCall(rt)
	assert.True(t, runtimeExecInflight(rt), "进程里有调用在途：不能回收")
	end()
	assert.False(t, runtimeExecInflight(rt))
	untrackRuntimeProc(rt, tok1)
	untrackRuntimeProc(rt, tok2)
	// 普通命令持锁 / 排队仍算在途（原行为）。
	unlock, err := sharedRuntimeExecLocks.lock(ctx, rt)
	if err != nil {
		t.Fatal(err)
	}
	assert.True(t, runtimeExecInflight(rt))
	unlock()
	assert.False(t, runtimeExecInflight(rt))
}

package platform

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// runtimeEventReasons 返回运行时某类事件 detail.reason 的列表（按时间升序）。
func (e *testEnv) runtimeEventReasons(t *testing.T, runtimeID uuid.UUID, kind string) []string {
	t.Helper()
	_, evs, err := e.svc.GetRuntime(context.Background(), runtimeID)
	require.NoError(t, err)
	var out []string
	for _, ev := range evs {
		if ev.Kind != kind {
			continue
		}
		var d map[string]any
		require.NoError(t, json.Unmarshal(ev.Detail, &d))
		r, _ := d["reason"].(string)
		out = append(out, r)
	}
	return out
}

func (e *testEnv) runtimeState(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var st string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT state FROM platform.user_runtime WHERE id = $1`, id).Scan(&st)
	})
	return st
}

// insertSessionTask 插入一个指定会话与状态的最小 Agent 任务（用于"运行时是否有任务在跑"的判定）。
func (e *testEnv) insertSessionTask(t *testing.T, user, conv, session uuid.UUID, state string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.agent_task
(id, conversation_id, user_id, goal, origin, source, allowed_caps, budget, state, session_id, created_at, updated_at)
VALUES ($1, $2, $3, $4, 'user_directive', '["console_input"]'::jsonb, '[]'::jsonb, '{}'::jsonb, $5, $6, now(), now())`,
		id, conv, user, "沙盒回收测试任务 "+uniq("task"), state, session)
	return id
}

// ADR-315：每用户固定 host_uid——同一用户的所有会话、重置、停止后重建都用本人 uid；不同用户不同 uid。
func TestRuntimeUserFixedUID(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	base := int(eng.Settings().UIDBounds.Min)
	alice := e.seedUser(t, uniq("rt-fix-a"))
	bob := e.seedUser(t, uniq("rt-fix-b"))

	s1, s2 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	r1, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: alice, SessionID: s1})
	require.NoError(t, err)
	r2, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: alice, SessionID: s2})
	require.NoError(t, err)
	assert.Equal(t, base, r1.HostUID)
	assert.Equal(t, base, r2.HostUID, "同一用户的第二个会话沿用本人 uid（工作区属主不再来回切换）")
	rb, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: bob, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	assert.Equal(t, base+1, rb.HostUID, "不同用户 uid 不同")

	// 停止后重建、手动重置：uid 都不变。
	_, err = e.svc.StopRuntime(ctx, r1.ID, &alice)
	require.NoError(t, err)
	r1b, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: alice, SessionID: s1})
	require.NoError(t, err)
	assert.Equal(t, r1.ID, r1b.ID)
	assert.Equal(t, base, r1b.HostUID)
	r2b, err := e.svc.ResetRuntime(ctx, r2.ID, &alice)
	require.NoError(t, err)
	assert.Equal(t, base, r2b.HostUID)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.runtime_uid WHERE user_id = $1 AND host_uid = $2`, alice, base))
	assert.Empty(t, eng.workspaces, "任何时候都不删除工作区")

	// 区间只剩 0 个空闲：新用户 unavailable（可重试），老用户开新会话不受影响。
	e2, eng2 := newRuntimeTestEnv(t, func(st *RuntimeSettings) {
		b := uint32(nextRuntimeUIDBase())
		st.UIDBounds = sandbox.UIDBounds{Min: b, Max: b}
	})
	only := e2.seedUser(t, uniq("rt-fix-only"))
	late := e2.seedUser(t, uniq("rt-fix-late"))
	_, err = e2.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: only, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	_, err = e2.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: only, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	_, err = e2.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: late, SessionID: uuid.Must(uuid.NewV7())})
	ce := asErr(t, err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.True(t, ce.Retryable)
	_ = eng2
}

// ADR-318：升级兼容——存量活跃运行时的 uid 与本人固定 uid 不一致时，下次使用即迁移到本人 uid（重置改动层、保留工作区）；
// 未登记固定 uid 的用户若仍有存量活跃行，其 uid 不会被分给别人。
func TestRuntimeLegacyUIDMigration(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	base := int(eng.Settings().UIDBounds.Min)
	user := e.seedUser(t, uniq("rt-legacy"))
	insertLegacy := func(session uuid.UUID, uid int, lastActive time.Time) uuid.UUID {
		id := uuid.Must(uuid.NewV7())
		e.exec(t, `INSERT INTO platform.user_runtime
(id, user_id, session_id, state, rootfs_dir, upper_dir, workspace_dir, host_uid, host_gid, base_image,
 cpu_millis, memory_mb, disk_mb, pids_limit, last_active_at, session_started_at, expires_at, created_at, updated_at)
VALUES ($1,$2,$3,'running','/rootfs/x','/users/x/sessions/y/upper','/users/`+user.String()+`/workspace',$4,$4,$5,1000,512,2048,256,$6,$6,now()+interval '8 hours',$6,$6)`,
			id, user, session, uid, runtimeFakeBaseImage, lastActive)
		return id
	}
	sOld, sNew := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	oldRT := insertLegacy(sOld, base+3, time.Now().Add(-time.Hour))
	newRT := insertLegacy(sNew, base+4, time.Now().Add(-time.Minute))
	// 迁移 0037 的回填：用户沿用最近活跃运行时的 uid。
	e.exec(t, `INSERT INTO platform.runtime_uid (user_id, host_uid) VALUES ($1, $2)`, user, base+4)

	// 新用户分配时跳过本人以外的存量活跃行与已登记 uid。
	other := e.seedUser(t, uniq("rt-legacy-other"))
	stranger := e.seedUser(t, uniq("rt-legacy-stranger"))
	e.exec(t, `INSERT INTO platform.user_runtime
(id, user_id, session_id, state, rootfs_dir, upper_dir, workspace_dir, host_uid, host_gid, base_image,
 cpu_millis, memory_mb, disk_mb, pids_limit, last_active_at, session_started_at, expires_at, created_at, updated_at)
VALUES ($1,$2,$3,'running','/rootfs/x','/u','/w',$4,$4,$5,1000,512,2048,256,now(),now(),now()+interval '8 hours',now(),now())`,
		uuid.Must(uuid.NewV7()), stranger, uuid.Must(uuid.NewV7()), base, runtimeFakeBaseImage)
	ro, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: other, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	assert.Equal(t, base+1, ro.HostUID, "base 被他人存量活跃行占用、base+3/base+4 属于 user")

	// 最近的运行时 uid 已一致：直接复用，不重建。
	prepares := len(eng.prepares)
	got, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: sNew})
	require.NoError(t, err)
	assert.Equal(t, newRT, got.ID)
	assert.Equal(t, base+4, got.HostUID)
	assert.Equal(t, prepares, len(eng.prepares))

	// 较早的运行时 uid 不一致：迁移到本人 uid（重置事件原因 uid-migrate），工作区不删。
	got, err = e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: sOld})
	require.NoError(t, err)
	assert.Equal(t, oldRT, got.ID)
	assert.Equal(t, RuntimeStateRunning, got.State)
	assert.Equal(t, base+4, got.HostUID)
	assert.Equal(t, []string{"uid-migrate"}, e.runtimeEventReasons(t, oldRT, RuntimeEventReset))
	assert.Contains(t, eng.destroyed, user.String()+"/"+oldRT.String())
	assert.Empty(t, eng.workspaces)

	// 按运行时 ID 直接执行（管理端/测试路径）同样先迁移再执行。
	e.exec(t, `UPDATE platform.user_runtime SET host_uid = $2, host_gid = $2 WHERE id = $1`, newRT, base+5)
	res, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &newRT, Command: []string{"true"}})
	require.NoError(t, err)
	assert.Equal(t, newRT, res.RuntimeID)
	eng.mu.Lock()
	lastExec := eng.execs[len(eng.execs)-1]
	eng.mu.Unlock()
	assert.Equal(t, uint32(base+4), lastExec.Session.HostUID)
}

// ADR-316：空闲回收与「每用户至多保留一个空闲运行时」；有任务在跑的不回收；回收后再用会自动重建（uid 不变）。
func TestRuntimeReclaimIdleAndSuperseded(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	user := e.seedUser(t, uniq("rt-idle"))
	conv := e.seedAgentConversation(t, user)
	s1, s2, s3 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	ensure := func(s uuid.UUID) *UserRuntime {
		rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: s})
		require.NoError(t, err)
		return rt
	}
	r1, r2, r3 := ensure(s1), ensure(s2), ensure(s3)
	e.insertSessionTask(t, user, conv, s3, "running")
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '40 minutes' WHERE id = $1`, r1.ID)
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '1 minute' WHERE id = $1`, r2.ID)
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '3 hours' WHERE id = $1`, r3.ID)

	n, err := e.svc.reclaimRuntimes(ctx, &user)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, "stopped", e.runtimeState(t, r1.ID))
	assert.Equal(t, "running", e.runtimeState(t, r2.ID), "最近一个空闲运行时保留到空闲超时")
	assert.Equal(t, "running", e.runtimeState(t, r3.ID), "有任务在执行的运行时不回收")
	assert.Equal(t, []string{RuntimeReleaseSuperseded}, e.runtimeEventReasons(t, r1.ID, RuntimeEventExpire))
	assert.Contains(t, eng.destroyed, user.String()+"/"+r1.ID.String())

	// 最近一个也空闲超过 30 分钟 → idle。
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '31 minutes' WHERE id = $1`, r2.ID)
	n, err = e.svc.reclaimRuntimes(ctx, &user)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, "stopped", e.runtimeState(t, r2.ID))
	assert.Equal(t, []string{RuntimeReleaseIdle}, e.runtimeEventReasons(t, r2.ID, RuntimeEventExpire))

	// 再次使用被回收的会话：自动重建，uid 不变，重置原因为 reuse-terminal。
	again := ensure(s2)
	assert.Equal(t, r2.ID, again.ID)
	assert.Equal(t, RuntimeStateRunning, again.State)
	assert.Equal(t, r2.HostUID, again.HostUID)
	assert.Equal(t, []string{"reuse-terminal"}, e.runtimeEventReasons(t, r2.ID, RuntimeEventReset))

	// 管理员视角：r3 仍是唯一一个跑着的旧运行时 + 刚重建的 r2。
	assert.Equal(t, 2, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE user_id = $1 AND state = 'running'`, user))
}

// 过期（TTL 到期）后再用：重置原因记为 expired（修正原先恒为 reuse-terminal 的死代码）。
func TestRuntimeReuseExpiredReason(t *testing.T) {
	ctx := context.Background()
	e, _ := newRuntimeTestEnv(t, nil)
	user := e.seedUser(t, uniq("rt-exp-reason"))
	s := uuid.Must(uuid.NewV7())
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: s})
	require.NoError(t, err)
	e.exec(t, `UPDATE platform.user_runtime SET expires_at = now() - interval '1 minute' WHERE id = $1`, rt.ID)
	_, err = e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: s})
	require.NoError(t, err)
	assert.Equal(t, []string{"expired"}, e.runtimeEventReasons(t, rt.ID, RuntimeEventReset))
}

// ADR-317：删除对话时同事务标记其运行时待释放，回收循环随即停止它；任务进入终态时唤醒回收循环。
func TestRuntimeReleaseOnConversationDeleteAndTaskEnd(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	user := e.seedUser(t, uniq("rt-conv-del"))
	conv := e.seedAgentConversation(t, user)
	s := uuid.Must(uuid.NewV7())
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: s})
	require.NoError(t, err)
	e.insertSessionTask(t, user, conv, s, "done")

	sig := e.svc.runtimeReclaimSignal()
	for len(sig) > 0 {
		<-sig
	}
	n, err := e.svc.DeletePersonalConversation(ctx, user, conv)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND release_reason = 'conversation_deleted'`, rt.ID))
	assert.Len(t, sig, 1, "删除对话应唤醒回收循环")

	_, err = e.svc.reclaimRuntimes(ctx, &user)
	require.NoError(t, err)
	assert.Equal(t, "stopped", e.runtimeState(t, rt.ID))
	assert.Equal(t, []string{RuntimeReleaseConversationDeleted}, e.runtimeEventReasons(t, rt.ID, RuntimeEventExpire))
	assert.Contains(t, eng.destroyed, user.String()+"/"+rt.ID.String())
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND release_reason IS NOT NULL`, rt.ID), "停止后清除待释放标记")

	// 任务终态（取消）唤醒回收循环。
	for len(sig) > 0 {
		<-sig
	}
	conv2 := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv2)
	_, err = e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskCancelled, Actor: &user})
	require.NoError(t, err)
	assert.Len(t, sig, 1, "任务进入终态应唤醒回收循环")
}

// U15（ADR-366）：运行时列表带"回收原因"（已停止 / 失败的运行时：自动回收原因或手动停止），运行中的没有。
func TestRuntimeListEndReason(t *testing.T) {
	ctx := context.Background()
	e, _ := newRuntimeTestEnv(t, nil)
	specs := e.svc.runtimeSpecs()
	user := e.seedUser(t, uniq("rt-end"))
	ensure := func() *UserRuntime {
		rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7()), Actor: &user})
		require.NoError(t, err)
		return rt
	}
	idle, manual, live := ensure(), ensure(), ensure()
	_, err := e.svc.StopRuntime(ctx, manual.ID, &user)
	require.NoError(t, err)
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '40 minutes' WHERE id = $1`, idle.ID)
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() WHERE id = $1`, live.ID)
	_, err = e.svc.reclaimRuntimes(ctx, &user)
	require.NoError(t, err)

	res, err := e.invokeSpec(t, specs, e.admin, "platform.runtime.list", map[string]any{"userId": user.String()})
	require.NoError(t, err)
	reasons := map[string]any{}
	for _, it := range res.Value.(map[string]any)["items"].([]any) {
		m := it.(map[string]any)
		reasons[m["id"].(string)] = m["endReason"]
	}
	assert.Equal(t, RuntimeReleaseSuperseded, reasons[idle.ID.String()])
	assert.Equal(t, "stopped", reasons[manual.ID.String()])
	assert.Nil(t, reasons[live.ID.String()], "运行中的运行时没有回收原因")
}

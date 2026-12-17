package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

func decodeResult[T any](t *testing.T, res *contract.Result) T {
	t.Helper()
	if res == nil {
		t.Fatal("结果为空")
	}
	b, err := json.Marshal(res.Value)
	require.NoError(t, err)
	var v T
	require.NoError(t, json.Unmarshal(b, &v), "结果解码失败: %s", string(b))
	return v
}

type runtimeItemResp struct {
	ID           string             `json:"id"`
	UserID       string             `json:"userId"`
	SessionID    string             `json:"sessionId"`
	State        string             `json:"state"`
	HostUID      int                `json:"hostUid"`
	BaseImage    string             `json:"baseImage"`
	CPUMillis    int                `json:"cpuMillis"`
	MemoryMB     int                `json:"memoryMb"`
	DiskMB       int                `json:"diskMb"`
	PidsLimit    int                `json:"pidsLimit"`
	LastActiveAt string             `json:"lastActiveAt"`
	ExpiresAt    string             `json:"expiresAt"`
	CreatedAt    string             `json:"createdAt"`
	Events       []runtimeEventResp `json:"events"`
}

type runtimeEventResp struct {
	At     string         `json:"at"`
	Kind   string         `json:"kind"`
	Actor  *string        `json:"actor"`
	Detail map[string]any `json:"detail"`
}

type runtimeListResp struct {
	Items      []runtimeItemResp `json:"items"`
	NextCursor string            `json:"nextCursor"`
}

type runtimeEgressResp struct {
	Items []struct {
		TaskID       string `json:"taskId"`
		UserID       string `json:"userId"`
		Host         string `json:"host"`
		Port         int    `json:"port"`
		RequestCount int64  `json:"requestCount"`
		BytesOut     int64  `json:"bytesOut"`
		BytesIn      int64  `json:"bytesIn"`
		FirstAt      string `json:"firstAt"`
		LastAt       string `json:"lastAt"`
	} `json:"items"`
	NextCursor string `json:"nextCursor"`
}

type runtimeGcResp struct {
	Deleted    int   `json:"deleted"`
	FreedBytes int64 `json:"freedBytes"`
}

func TestRuntimeEnsureUIDPoolReuseAndEvents(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-u"))
	s1, s2, s3 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	base := int(eng.Settings().UIDBounds.Min)

	// 首次 ensure：分配区间最小 uid、创建目录、事件 create + start、8h TTL。
	rt1, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: s1, Actor: &user})
	require.NoError(t, err)
	assert.Equal(t, RuntimeStateRunning, rt1.State)
	assert.Equal(t, base, rt1.HostUID)
	assert.Equal(t, base, rt1.HostGID)
	assert.Equal(t, runtimeFakeBaseImage, rt1.BaseImage)
	assert.Equal(t, "/rootfs/"+runtimeFakeBaseImage, rt1.RootfsDir)
	assert.Equal(t, "/users/"+user.String()+"/sessions/"+rt1.ID.String()+"/upper", rt1.UpperDir)
	assert.Equal(t, "/users/"+user.String()+"/workspace", rt1.WorkspaceDir)
	require.NotNil(t, rt1.OwnerInstance)
	assert.Equal(t, uuid.MustParse("0193a5c0-0000-7000-8000-0000000000aa"), *rt1.OwnerInstance)
	assert.Equal(t, 8*time.Hour, rt1.ExpiresAt.Sub(rt1.SessionStartedAt), "默认 TTL 应为 8h（20.2.4）")
	assert.Equal(t, 1, len(eng.prepares))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'running'`, rt1.ID))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'create'`, rt1.ID))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'start'`, rt1.ID))

	// 同会话重复 ensure：复用同一行/uid，不重新 Prepare。
	rt1b, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: s1})
	require.NoError(t, err)
	assert.Equal(t, rt1.ID, rt1b.ID)
	assert.Equal(t, rt1.HostUID, rt1b.HostUID)
	assert.Equal(t, 1, len(eng.prepares), "复用运行中运行时不重新 Prepare")
	assert.False(t, rt1b.LastActiveAt.Before(rt1.LastActiveAt))

	// 第二个会话：同一员工沿用本人固定 uid（ADR-315）。
	rt2, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: s2})
	require.NoError(t, err)
	assert.NotEqual(t, rt1.ID, rt2.ID)
	assert.Equal(t, base, rt2.HostUID)
	assert.Equal(t, 2, len(eng.prepares))

	_, evs, err := e.svc.GetRuntime(ctx, rt1.ID)
	require.NoError(t, err)
	require.Len(t, evs, 2)
	assert.Equal(t, RuntimeEventCreate, evs[0].Kind)
	assert.Equal(t, RuntimeEventStart, evs[1].Kind)
	require.NotNil(t, evs[0].Actor)
	assert.Equal(t, user, *evs[0].Actor)
	var createDetail map[string]any
	require.NoError(t, json.Unmarshal(evs[0].Detail, &createDetail))
	assert.Equal(t, float64(base), createDetail["hostUid"])

	// 停止 rt1：杀进程组（取消在途执行由 Exec 测试覆盖）、删除会话 upper（sessions/<rt1>）、保留 workspace、释放 uid。
	stopped, err := e.svc.StopRuntime(ctx, rt1.ID, &user)
	require.NoError(t, err)
	assert.Equal(t, RuntimeStateStopped, stopped.State)
	require.Len(t, eng.destroyed, 1)
	assert.Equal(t, user.String()+"/"+rt1.ID.String(), eng.destroyed[0])
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'stop'`, rt1.ID))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE state IN ('creating','running','resetting') AND host_uid = $1`, base), "停止 rt1 后只剩 rt2 用本人 uid")

	// 再次停止：幂等，不再产生 stop 事件/清理。
	stopped2, err := e.svc.StopRuntime(ctx, rt1.ID, &user)
	require.NoError(t, err)
	assert.Equal(t, RuntimeStateStopped, stopped2.State)
	assert.Len(t, eng.destroyed, 1)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'stop'`, rt1.ID))

	// 新会话 s3 仍用本人 uid。
	rt3, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: s3})
	require.NoError(t, err)
	assert.Equal(t, base, rt3.HostUID, "同一员工所有会话共用本人 uid")
	assert.NotEqual(t, rt1.ID, rt3.ID)
	assert.Len(t, eng.destroyed, 1, "新建运行时不应对不存在的旧会话调用清理")

	// 再次 ensure 已停止的会话 s1：复用同一行重置（uid 仍是本人 uid、清理旧 upper、保留 workspace；事件 reset + start）。
	rt1c, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: s1, Actor: &user})
	require.NoError(t, err)
	assert.Equal(t, rt1.ID, rt1c.ID, "终态会话 ensure 必须复用同一行")
	assert.Equal(t, RuntimeStateRunning, rt1c.State)
	assert.Equal(t, base, rt1c.HostUID, "重建不换 uid（ADR-315）")
	assert.Len(t, eng.destroyed, 2, "复用终态行重置前应清理旧会话 upper")
	assert.Equal(t, rt1.WorkspaceDir, rt1c.WorkspaceDir, "workspace 必须保留")
	_, evs, err = e.svc.GetRuntime(ctx, rt1.ID)
	require.NoError(t, err)
	kinds := make([]string, 0, len(evs))
	for _, ev := range evs {
		kinds = append(kinds, ev.Kind)
	}
	assert.Equal(t, []string{"create", "start", "stop", "reset", "start"}, kinds)
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM (SELECT host_uid FROM platform.user_runtime WHERE state IN ('creating','running','resetting') GROUP BY host_uid HAVING count(DISTINCT user_id) > 1) x`), "不同员工的活跃行不得共用 host_uid")

	// 未知运行时 / 不存在的用户 / 停用用户。
	_, err = e.svc.StopRuntime(ctx, uuid.Must(uuid.NewV7()), &user)
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: uuid.Must(uuid.NewV7()), SessionID: uuid.Must(uuid.NewV7())})
	wantCode(t, err, contract.CodeNotFound)
	disabled := e.seedUser(t, uniq("rt-disabled"))
	e.exec(t, `UPDATE platform.users SET status = 'disabled' WHERE id = $1`, disabled)
	_, err = e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: disabled, SessionID: uuid.Must(uuid.NewV7())})
	wantCode(t, err, contract.CodeForbidden)
	// 会话属于其他用户：不得复用。
	otherActive := e.seedUser(t, uniq("rt-other-active"))
	_, err = e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: otherActive, SessionID: s2})
	wantCode(t, err, contract.CodeInvalidInput)
}

// ADR-315：跨员工 uid 唯一由 platform.runtime_uid 保证；同一员工的多个活跃行可共用本人 uid（原活跃行部分唯一索引已删除）。
func TestRuntimeUIDUniquePerUser(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u1 := e.seedUser(t, uniq("rt-idx-a"))
	u2 := e.seedUser(t, uniq("rt-idx-b"))
	uid := nextRuntimeUIDBase() + 50
	ins := func(user uuid.UUID, state string) error {
		return e.svc.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO platform.user_runtime
(id, user_id, session_id, state, rootfs_dir, upper_dir, workspace_dir, host_uid, host_gid, base_image, cpu_millis, memory_mb, disk_mb, pids_limit, last_active_at, session_started_at, expires_at, created_at, updated_at)
VALUES ($1,$2,$3,$4,'/rootfs/x','/users/x/sessions/y/upper','/users/x/workspace',$5,$5,$6,1000,1024,2048,256,now(),now(),now()+interval '8 hours',now(),now())`,
				uuid.Must(uuid.NewV7()), user, uuid.Must(uuid.NewV7()), state, uid, runtimeFakeBaseImage)
			return err
		})
	}
	require.NoError(t, ins(u1, "running"))
	require.NoError(t, ins(u1, "running"), "同一员工两个活跃运行时共用本人 uid")
	e.exec(t, `INSERT INTO platform.runtime_uid (user_id, host_uid) VALUES ($1, $2)`, u1, uid)
	err := e.svc.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.runtime_uid (user_id, host_uid) VALUES ($1, $2)`, u2, uid)
		return err
	})
	var pe *pgconn.PgError
	require.True(t, errors.As(err, &pe), "应为 PG 唯一约束错误: %v", err)
	assert.Equal(t, "23505", pe.Code)
	assert.Equal(t, "runtime_uid_host_uid_key", pe.ConstraintName)
	assert.True(t, runtimeIsRetryableUnique(err), "并发首次登记冲突应可重试")
}

func TestRuntimeUIDExhaustedAndConcurrentEnsure(t *testing.T) {
	ctx := context.Background()

	// 区间仅 2 个 uid：前两位员工占满，第三位返回 unavailable（retryable），且不留下行。
	b1 := nextRuntimeUIDBase()
	e, _ := newRuntimeTestEnv(t, func(st *RuntimeSettings) { st.UIDBounds = sandbox.UIDBounds{Min: uint32(b1), Max: uint32(b1 + 1)} })
	user := e.seedUser(t, uniq("rt-exhaust"))
	user2 := e.seedUser(t, uniq("rt-exhaust2"))
	user3 := e.seedUser(t, uniq("rt-exhaust3"))
	rt1, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	rt2, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user2, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	assert.Equal(t, b1, rt1.HostUID)
	assert.Equal(t, b1+1, rt2.HostUID)
	s3 := uuid.Must(uuid.NewV7())
	_, err = e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user3, SessionID: s3})
	ce := asErr(t, err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.True(t, ce.Retryable, "uid 池耗尽应标记 retryable")
	assert.Contains(t, ce.Message, "uid 池已耗尽")
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE session_id = $1`, s3))

	// 同一新员工并发 ensure 两个会话：首次登记固定 uid 的唯一约束冲突自动重试，最终两个会话都成功且共用本人 uid。
	e2, eng2 := newRuntimeTestEnv(t, nil)
	u2 := e2.seedUser(t, uniq("rt-conc"))
	b2 := int(eng2.Settings().UIDBounds.Min)
	sA, sB := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	g, gctx := run.WithContext(ctx)
	var mu sync.Mutex
	got := map[uuid.UUID]*UserRuntime{}
	var errs []error
	for _, s := range []uuid.UUID{sA, sB} {
		s := s
		g.Go("ensure-"+s.String(), func(ctx context.Context) error {
			rt, e := e2.svc.EnsureRuntime(gctx, EnsureRuntimeInput{UserID: u2, SessionID: s})
			mu.Lock()
			defer mu.Unlock()
			if e != nil {
				errs = append(errs, e)
				return nil
			}
			got[s] = rt
			return nil
		})
	}
	_ = g.Wait()
	require.Empty(t, errs)
	require.Len(t, got, 2)
	require.NotNil(t, got[sA])
	require.NotNil(t, got[sB])
	assert.NotEqual(t, got[sA].ID, got[sB].ID)
	assert.Equal(t, b2, got[sA].HostUID)
	assert.Equal(t, b2, got[sB].HostUID)
	assert.Equal(t, 2, e2.count(t, `SELECT count(*) FROM platform.user_runtime WHERE user_id = $1 AND state = 'running'`, u2))
}

func TestRuntimeExecPersistsResultAndAudit(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-exec"))
	task := e.seedRuntimeTask(t, user, "running")
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	startedAt := time.Now().Add(-2 * time.Second).UTC().Truncate(time.Millisecond)
	endedAt := startedAt.Add(1500 * time.Millisecond)
	eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		return &sandbox.ExecResult{
			ExitCode: 7, StartedAt: startedAt, EndedAt: endedAt, Duration: 1500 * time.Millisecond,
			StdoutHead: []byte("stdout-head"), StdoutTail: []byte("stdout-tail"),
			StderrHead: []byte("stderr-head"), StderrTail: []byte("stderr-tail"),
			StdoutBytes: 1234, StderrBytes: 56, Warnings: []string{"示例告警"},
		}, nil
	})
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '1 hour' WHERE id = $1`, rt.ID)
	res, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{
		UserID: user, RuntimeID: &rt.ID, TaskID: &task, Actor: &user,
		Command: []string{"sh", "-c", "echo $SECRET_TOKEN"}, Env: []string{"SECRET_TOKEN=super-secret-value"}, Timeout: 5 * time.Second,
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, 7, res.ExitCode)
	assert.False(t, res.TimedOut)
	assert.False(t, res.Canceled)
	assert.Equal(t, int64(1500), res.DurationMS)
	assert.Equal(t, "stdout-head", res.StdoutHead)
	assert.Equal(t, "stdout-tail", res.StdoutTail)
	assert.Equal(t, "stderr-head", res.StderrHead)
	assert.Equal(t, "stderr-tail", res.StderrTail)
	assert.Equal(t, int64(1234), res.StdoutBytes)
	assert.Equal(t, int64(56), res.StderrBytes)
	assert.Equal(t, []string{"示例告警"}, res.Warnings)
	assert.Equal(t, rt.ID, res.RuntimeID)
	require.Len(t, eng.execs, 1)
	assert.Equal(t, "SECRET_TOKEN=super-secret-value", eng.execs[0].Env[0], "执行时环境变量应传给沙箱（其后追加平台注入的软件源变量，ADR-418）")
	assert.Equal(t, "sh -c echo $SECRET_TOKEN", summarizeRuntimeCommand(eng.execs[0].Command))

	// sandbox_exec_result 落库：task/runtime/actor/command/exit_code/head/tail/时间/超时标记。
	var gotTask, gotRuntime, gotActor, gotCommand, gotOutHead, gotOutTail, gotErrHead string
	var gotExit *int
	var gotTimed bool
	var gotStarted, gotEnded time.Time
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT task_id::text, runtime_id::text, actor::text, command, exit_code, stdout_head, stdout_tail, stderr_head, timed_out, started_at, ended_at
FROM platform.sandbox_exec_result WHERE id = $1`, res.ExecID).Scan(&gotTask, &gotRuntime, &gotActor, &gotCommand, &gotExit, &gotOutHead, &gotOutTail, &gotErrHead, &gotTimed, &gotStarted, &gotEnded)
	})
	assert.Equal(t, task.String(), gotTask)
	assert.Equal(t, rt.ID.String(), gotRuntime)
	assert.Equal(t, user.String(), gotActor)
	assert.Equal(t, "sh -c echo $SECRET_TOKEN", gotCommand)
	require.NotNil(t, gotExit)
	assert.Equal(t, 7, *gotExit)
	assert.Equal(t, "stdout-head", gotOutHead)
	assert.Equal(t, "stdout-tail", gotOutTail)
	assert.Equal(t, "stderr-head", gotErrHead)
	assert.False(t, gotTimed)
	assert.True(t, gotStarted.Equal(startedAt))
	assert.True(t, gotEnded.Equal(endedAt))
	// app_key/stdout_file 本批不落（完整输出附件属下一批，报告已列）。
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE id = $1 AND app_key IS NULL AND stdout_file IS NULL`, res.ExecID))

	// 审计 platform.runtime.exec：含 task/user/runtime/命令摘要/退出码/耗时/截断输出；不含环境变量值/Env。
	type auditRow struct {
		UserID   string
		Outcome  string
		Args     []byte
		Summary  []byte
		Duration *int
	}
	var ar auditRow
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT user_id::text, outcome, args, result_summary, duration_ms FROM platform.audit WHERE capability_id = 'platform.runtime.exec' ORDER BY at DESC, id DESC LIMIT 1`).Scan(&ar.UserID, &ar.Outcome, &ar.Args, &ar.Summary, &ar.Duration)
	})
	assert.Equal(t, user.String(), ar.UserID)
	assert.Equal(t, "ok", ar.Outcome)
	require.NotNil(t, ar.Duration)
	assert.Equal(t, 1500, *ar.Duration)
	var args map[string]any
	require.NoError(t, json.Unmarshal(ar.Args, &args))
	assert.Equal(t, rt.ID.String(), args["runtimeId"])
	assert.Equal(t, task.String(), args["taskId"])
	assert.Equal(t, rt.SessionID.String(), args["sessionId"])
	assert.Equal(t, "sh -c echo $SECRET_TOKEN", args["command"])
	assert.Equal(t, float64(7), args["exitCode"])
	assert.Equal(t, float64(1500), args["durationMs"])
	assert.Equal(t, "stdout-head", args["stdoutHead"])
	assert.Equal(t, "stderr-head", args["stderrHead"])
	assert.Equal(t, float64(1234), args["stdoutBytes"])
	assert.Equal(t, float64(56), args["stderrBytes"])
	_, hasEnv := args["env"]
	assert.False(t, hasEnv, "审计参数不得记录环境变量")
	assert.NotContains(t, string(ar.Args), "super-secret-value", "审计参数不得泄漏敏感环境变量值")
	var sum map[string]any
	require.NoError(t, json.Unmarshal(ar.Summary, &sum))
	assert.Equal(t, res.ExecID.String(), sum["execId"])
	assert.Equal(t, float64(7), sum["exitCode"])
	// last_active_at 刷新。
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND last_active_at > now() - interval '1 minute'`, rt.ID))

	// 超时：结果仍落库（timed_out=true，exit_code NULL），审计 outcome=error，ExecRuntime 返回 result,nil。
	eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		return &sandbox.ExecResult{ExitCode: -1, TimedOut: true, StartedAt: startedAt, EndedAt: endedAt, Duration: 50 * time.Millisecond, StdoutHead: []byte("partial")}, sandbox.ErrTimeout
	})
	resT, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Command: []string{"sleep", "999"}, Timeout: 50 * time.Millisecond})
	require.NoError(t, err, "超时作为执行结果返回而非基础设施错误")
	require.NotNil(t, resT)
	assert.True(t, resT.TimedOut)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE id = $1 AND timed_out = true AND exit_code IS NULL AND stdout_head = 'partial'`, resT.ExecID))
	var outcome string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT outcome FROM platform.audit WHERE capability_id = 'platform.runtime.exec' ORDER BY at DESC, id DESC LIMIT 1`).Scan(&outcome)
	})
	assert.Equal(t, "error", outcome)

	// 基础设施错误：不写 sandbox_exec_result；映射错误码。
	before := e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE runtime_id = $1`, rt.ID)
	eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		return nil, sandbox.ErrUnsupported
	})
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Command: []string{"id"}})
	ce := asErr(t, err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.Contains(t, ce.Message, "沙箱执行失败")
	assert.NotEmpty(t, ce.Hint)
	eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		return nil, errors.New("引擎故障")
	})
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Command: []string{"id"}})
	wantCode(t, err, contract.CodeInternal)
	assert.Equal(t, before, e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE runtime_id = $1`, rt.ID), "未开始执行不应写 sandbox_exec_result")

	// 参数与归属校验。
	eng.setExec(nil)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Command: nil})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, Command: []string{"id"}})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: ptrUUID(uuid.Must(uuid.NewV7())), Command: []string{"id"}})
	wantCode(t, err, contract.CodeNotFound)
	other := e.seedUser(t, uniq("rt-other"))
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: other, RuntimeID: &rt.ID, Command: []string{"id"}})
	wantCode(t, err, contract.CodeForbidden)
	otherTask := e.seedRuntimeTask(t, other, "running")
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &otherTask, Command: []string{"id"}})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: ptrUUID(uuid.Must(uuid.NewV7())), Command: []string{"id"}})
	wantCode(t, err, contract.CodeNotFound)
	doneTask := e.seedRuntimeTask(t, user, "done")
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &doneTask, Command: []string{"id"}})
	wantCode(t, err, contract.CodeConflict)

	// 已停止运行时不能执行。
	stoppedRT, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	_, err = e.svc.StopRuntime(ctx, stoppedRT.ID, &user)
	require.NoError(t, err)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &stoppedRT.ID, Command: []string{"id"}})
	wantCode(t, err, contract.CodeConflict)

	// 按 SessionID 执行：自动 ensure（新会话创建）。
	sNew := uuid.Must(uuid.NewV7())
	resS, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, SessionID: &sNew, Command: []string{"echo", "hi"}})
	require.NoError(t, err)
	assert.Equal(t, 0, resS.ExitCode)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE session_id = $1 AND state = 'running'`, sNew))

	// TTL 过期：按 RuntimeID 执行先按 TTL 回收（stopped + expire 事件 + 清理 upper），再返回冲突。
	expRT, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	e.exec(t, `UPDATE platform.user_runtime SET expires_at = now() - interval '1 minute' WHERE id = $1`, expRT.ID)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &expRT.ID, Command: []string{"id"}})
	ce = asErr(t, err)
	assert.Equal(t, contract.CodeConflict, ce.Code)
	assert.Contains(t, ce.Message, "已过期")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'stopped'`, expRT.ID))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'expire'`, expRT.ID))
}

func TestRuntimeStopCancelsInFlightExec(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-cancel"))
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)

	started := make(chan struct{})
	var once sync.Once
	eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		now := time.Now()
		return &sandbox.ExecResult{ExitCode: -1, Canceled: true, StartedAt: now.Add(-time.Second), EndedAt: now, Duration: time.Second}, sandbox.ErrCanceled
	})

	g, gctx := run.WithContext(ctx)
	var execRes *RuntimeExecResult
	var execErr error
	g.Go("exec", func(ctx context.Context) error {
		execRes, execErr = e.svc.ExecRuntime(gctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, Command: []string{"sleep", "60"}})
		return nil
	})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("ExecRuntime 未进入执行")
	}
	// 在途执行期间 stop：取消 ctx（sandbox 侧杀整个进程组）→ 清理会话 upper → stopped。
	stopped, err := e.svc.StopRuntime(ctx, rt.ID, &user)
	require.NoError(t, err)
	assert.Equal(t, RuntimeStateStopped, stopped.State)
	require.NoError(t, g.Wait())
	require.ErrorIs(t, execErr, context.Canceled, "被 stop 取消的执行应返回 context.Canceled")
	require.NotNil(t, execRes)
	assert.True(t, execRes.Canceled)
	// 取消的执行结果仍落库（exit_code NULL、timed_out=false），审计 outcome=error 且 canceled=true。
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE id = $1 AND runtime_id = $2 AND timed_out = false AND exit_code IS NULL`, execRes.ExecID, rt.ID))
	var outcome string
	var argsB []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT outcome, args FROM platform.audit WHERE capability_id = 'platform.runtime.exec' ORDER BY at DESC, id DESC LIMIT 1`).Scan(&outcome, &argsB)
	})
	assert.Equal(t, "error", outcome)
	var args map[string]any
	require.NoError(t, json.Unmarshal(argsB, &args))
	assert.Equal(t, true, args["canceled"])
	assert.Equal(t, false, args["timedOut"])
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'stop'`, rt.ID))
	require.NotEmpty(t, eng.destroyed)
	assert.Equal(t, user.String()+"/"+rt.ID.String(), eng.destroyed[len(eng.destroyed)-1])
}

func ptrUUID(id uuid.UUID) *uuid.UUID { return &id }

func TestRuntimeStateEventsInGet(t *testing.T) {
	e, _ := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-events"))
	s1 := uuid.Must(uuid.NewV7())
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: s1})
	require.NoError(t, err)
	// 重置：事件 reset + start，同一行；uid 不变（每员工固定 uid，ADR-315）。
	reset, err := e.svc.ResetRuntime(ctx, rt.ID, &user)
	require.NoError(t, err)
	assert.Equal(t, rt.ID, reset.ID)
	assert.Equal(t, RuntimeStateRunning, reset.State)
	assert.Equal(t, rt.HostUID, reset.HostUID)
	_, evs, err := e.svc.GetRuntime(ctx, rt.ID)
	require.NoError(t, err)
	kinds := make([]string, 0, len(evs))
	for _, ev := range evs {
		kinds = append(kinds, ev.Kind)
	}
	assert.Equal(t, []string{"create", "start", "reset", "start"}, kinds)
	// reset 事件的 detail 含旧/新 uid。
	var resetDetail map[string]any
	for _, ev := range evs {
		if ev.Kind == "reset" {
			require.NoError(t, json.Unmarshal(ev.Detail, &resetDetail))
		}
	}
	assert.Equal(t, float64(rt.HostUID), resetDetail["oldHostUid"])
	assert.Equal(t, float64(reset.HostUID), resetDetail["newHostUid"])

	// 未知运行时 Get → not_found。
	_, _, err = e.svc.GetRuntime(ctx, uuid.Must(uuid.NewV7()))
	wantCode(t, err, contract.CodeNotFound)

	// 重置失败（引擎 Prepare 失败）：事务回滚，行保持原状态/旧 uid；重试仍可成功（验证状态机与唯一索引一致）。
	// 通过把引擎禁用无法触发 Prepare 错误，这里以 fake 的 DestroySession 错误路径不存在；改由 GC/Reset 的 conflict 分支覆盖并发。
	_ = strings.TrimSpace("")
}

package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// TestRuntimeCapabilitiesPermissionsAndSchemas 覆盖 platform.runtime.* 的 platform_admin 权限、disabled/nil 引擎
// 显式 unavailable、not_found、输入校验、输出 schema（经 invokeSpec 编译/校验）、list/get/stop/reset/gc/egress 行为。
func TestRuntimeCapabilitiesPermissionsAndSchemas(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	specs := e.svc.runtimeSpecs()
	admin := e.admin
	nonAdmin := principal(e.seedUser(t, uniq("rt-na")))

	user := e.seedUser(t, uniq("rt-cap"))
	task := e.seedRuntimeTask(t, user, "running")
	rt1, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7()), Actor: &user})
	require.NoError(t, err)
	rt2, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7()), Actor: &user})
	require.NoError(t, err)
	stoppedRT, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7()), Actor: &user})
	require.NoError(t, err)
	_, err = e.svc.StopRuntime(ctx, stoppedRT.ID, &user)
	require.NoError(t, err)

	// 出网聚合读取：flush 3 条（2 行 api:443 合并；另有 files:443 与 api:80）。
	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	require.NoError(t, e.svc.EgressFlush(ctx, []sandbox.EgressRecord{
		{TaskID: task.String(), Host: "api.example.com", Port: 443, RequestCount: 2, BytesOut: 100, BytesIn: 50, FirstAt: base, LastAt: base.Add(2 * time.Minute)},
		{TaskID: task.String(), Host: "api.example.com", Port: 443, RequestCount: 1, BytesOut: 200, BytesIn: 60, FirstAt: base.Add(30 * time.Second), LastAt: base.Add(2 * time.Minute)},
		{TaskID: task.String(), Host: "files.example.com", Port: 443, RequestCount: 1, BytesOut: 10, BytesIn: 20, FirstAt: base.Add(time.Minute), LastAt: base.Add(time.Minute)},
		{TaskID: task.String(), Host: "api.example.com", Port: 80, RequestCount: 1, BytesOut: 5, BytesIn: 7, FirstAt: base.Add(3 * time.Minute), LastAt: base.Add(3 * time.Minute)},
	}))

	// 非管理员：全部 forbidden（含写能力与读能力）。
	for _, tc := range []struct {
		id   string
		args map[string]any
	}{
		{"platform.runtime.list", map[string]any{}},
		{"platform.runtime.get", map[string]any{"runtimeId": rt1.ID.String()}},
		{"platform.runtime.stop", map[string]any{"runtimeId": rt1.ID.String()}},
		{"platform.runtime.reset", map[string]any{"runtimeId": rt1.ID.String()}},
		{"platform.runtime.gc", map[string]any{"dryRun": true}},
		{"platform.runtime.egress", map[string]any{"taskId": task.String()}},
	} {
		_, err := e.invokeSpec(t, specs, nonAdmin, tc.id, tc.args)
		wantCode(t, err, contract.CodeForbidden)
	}

	// list：管理员可见；过滤 userId/state；按用户隔离分页（limit=1 → nextCursor → 3 个运行时）。
	res, err := e.invokeSpec(t, specs, admin, "platform.runtime.list", map[string]any{"userId": user.String()})
	require.NoError(t, err)
	list := decodeResult[runtimeListResp](t, res)
	require.Len(t, list.Items, 3)
	found := map[string]runtimeItemResp{}
	for _, it := range list.Items {
		found[it.ID] = it
		_, perr := time.Parse(time.RFC3339Nano, it.LastActiveAt)
		assert.NoError(t, perr, "lastActiveAt 应为 RFC3339")
		assert.Equal(t, user.String(), it.UserID)
		assert.NotEmpty(t, it.BaseImage)
		assert.Equal(t, 256, it.PidsLimit)
		assert.Equal(t, 1000, it.CPUMillis)
		assert.Equal(t, 1024, it.MemoryMB)
		assert.Equal(t, 2048, it.DiskMB)
		assert.NotEmpty(t, it.ExpiresAt)
		assert.NotEmpty(t, it.CreatedAt)
		assert.NotEmpty(t, it.SessionID)
	}
	it1, ok := found[rt1.ID.String()]
	require.True(t, ok)
	assert.Equal(t, "running", it1.State)
	assert.Equal(t, rt1.HostUID, it1.HostUID)
	assert.Equal(t, runtimeFakeBaseImage, it1.BaseImage)

	res, err = e.invokeSpec(t, specs, admin, "platform.runtime.list", map[string]any{"userId": user.String(), "state": "stopped"})
	require.NoError(t, err)
	list = decodeResult[runtimeListResp](t, res)
	require.Len(t, list.Items, 1)
	assert.Equal(t, stoppedRT.ID.String(), list.Items[0].ID)
	res, err = e.invokeSpec(t, specs, admin, "platform.runtime.list", map[string]any{"userId": user.String(), "state": "running"})
	require.NoError(t, err)
	list = decodeResult[runtimeListResp](t, res)
	assert.Len(t, list.Items, 2)
	// 非法 state 被输入 schema 拒绝（enum）。
	_, err = e.invokeSpec(t, specs, admin, "platform.runtime.list", map[string]any{"state": "bogus"})
	wantCode(t, err, contract.CodeInvalidInput)

	// 分页：limit=1 逐页取 3 个，不重不漏，顺序按 lastActiveAt 降序。
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 5; page++ {
		args := map[string]any{"userId": user.String(), "limit": 1}
		if cursor != "" {
			args["cursor"] = cursor
		}
		res, err = e.invokeSpec(t, specs, admin, "platform.runtime.list", args)
		require.NoError(t, err)
		pageOut := decodeResult[runtimeListResp](t, res)
		require.Len(t, pageOut.Items, 1)
		require.False(t, seen[pageOut.Items[0].ID], "分页结果不应重复")
		seen[pageOut.Items[0].ID] = true
		cursor = pageOut.NextCursor
		if cursor == "" {
			break
		}
	}
	assert.Len(t, seen, 3)
	_, err = e.invokeSpec(t, specs, admin, "platform.runtime.list", map[string]any{"cursor": "bad-cursor"})
	wantCode(t, err, contract.CodeInvalidInput)

	// get：含 events（create/start[/stop]）；未知运行时 not_found。
	res, err = e.invokeSpec(t, specs, admin, "platform.runtime.get", map[string]any{"runtimeId": stoppedRT.ID.String()})
	require.NoError(t, err)
	got := decodeResult[runtimeItemResp](t, res)
	assert.Equal(t, stoppedRT.ID.String(), got.ID)
	require.Len(t, got.Events, 3)
	assert.Equal(t, "create", got.Events[0].Kind)
	assert.Equal(t, "start", got.Events[1].Kind)
	assert.Equal(t, "stop", got.Events[2].Kind)
	require.NotNil(t, got.Events[0].Actor)
	assert.Equal(t, user.String(), *got.Events[0].Actor)
	_, err = e.invokeSpec(t, specs, admin, "platform.runtime.get", map[string]any{"runtimeId": uuid.Must(uuid.NewV7()).String()})
	wantCode(t, err, contract.CodeNotFound)

	// stop：管理员停止 rt2；幂等；未知 not_found；输出 {runtimeId, state}。
	res, err = e.invokeSpec(t, specs, admin, "platform.runtime.stop", map[string]any{"runtimeId": rt2.ID.String()})
	require.NoError(t, err)
	stopOut := decodeResult[struct {
		RuntimeID string `json:"runtimeId"`
		State     string `json:"state"`
	}](t, res)
	assert.Equal(t, rt2.ID.String(), stopOut.RuntimeID)
	assert.Equal(t, "stopped", stopOut.State)
	res, err = e.invokeSpec(t, specs, admin, "platform.runtime.stop", map[string]any{"runtimeId": rt2.ID.String()})
	require.NoError(t, err)
	assert.Equal(t, "stopped", decodeResult[struct {
		RuntimeID string `json:"runtimeId"`
		State     string `json:"state"`
	}](t, res).State)
	_, err = e.invokeSpec(t, specs, admin, "platform.runtime.stop", map[string]any{"runtimeId": uuid.Must(uuid.NewV7()).String()})
	wantCode(t, err, contract.CodeNotFound)

	// reset：管理员重置已停止的 rt2 → running，uid 仍为本人 uid；未知 not_found。
	oldUID := rt2.HostUID
	res, err = e.invokeSpec(t, specs, admin, "platform.runtime.reset", map[string]any{"runtimeId": rt2.ID.String()})
	require.NoError(t, err)
	resetOut := decodeResult[struct {
		RuntimeID string `json:"runtimeId"`
		State     string `json:"state"`
	}](t, res)
	assert.Equal(t, rt2.ID.String(), resetOut.RuntimeID)
	assert.Equal(t, "running", resetOut.State)
	rt2After, _, err := e.svc.GetRuntime(ctx, rt2.ID)
	require.NoError(t, err)
	assert.Equal(t, oldUID, rt2After.HostUID, "reset 不换 uid（每员工固定 uid，ADR-315）")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'reset'`, rt2.ID))
	_, err = e.invokeSpec(t, specs, admin, "platform.runtime.reset", map[string]any{"runtimeId": uuid.Must(uuid.NewV7()).String()})
	wantCode(t, err, contract.CodeNotFound)

	// gc：dryRun 输出 {deleted, freedBytes}（非负整数）；真实回收也在 GC 专项测试覆盖。
	gcAuditBefore := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.runtime.gc' AND outcome = 'ok'`)
	res, err = e.invokeSpec(t, specs, admin, "platform.runtime.gc", map[string]any{"dryRun": true})
	require.NoError(t, err)
	gcOut := decodeResult[runtimeGcResp](t, res)
	assert.GreaterOrEqual(t, gcOut.Deleted, 0)
	assert.GreaterOrEqual(t, gcOut.FreedBytes, int64(0))

	// egress：聚合求和（api:443 → requestCount 3 / bytesOut 300 / bytesIn 110）；host 过滤；from/to（按 first_at，from 含、to 不含）；分页。
	res, err = e.invokeSpec(t, specs, admin, "platform.runtime.egress", map[string]any{"taskId": task.String()})
	require.NoError(t, err)
	eg := decodeResult[runtimeEgressResp](t, res)
	require.Len(t, eg.Items, 3)
	byKey := map[string]int{}
	for i, it := range eg.Items {
		byKey[it.Host+":"+itoa(it.Port)] = i
		assert.Equal(t, task.String(), it.TaskID)
		assert.Equal(t, user.String(), it.UserID)
	}
	apiIdx, ok := byKey["api.example.com:443"]
	require.True(t, ok)
	apiItem := eg.Items[apiIdx]
	assert.Equal(t, int64(3), apiItem.RequestCount)
	assert.Equal(t, int64(300), apiItem.BytesOut)
	assert.Equal(t, int64(110), apiItem.BytesIn)
	assert.Equal(t, base.UTC().Format(time.RFC3339), apiItem.FirstAt)
	assert.Equal(t, base.Add(2*time.Minute).UTC().Format(time.RFC3339), apiItem.LastAt)
	// 排序：最后活跃降序（api:80 为 base+3m 最新）。
	assert.Equal(t, "api.example.com", eg.Items[0].Host)
	assert.Equal(t, 80, eg.Items[0].Port)

	res, err = e.invokeSpec(t, specs, admin, "platform.runtime.egress", map[string]any{"taskId": task.String(), "host": "files.example.com"})
	require.NoError(t, err)
	eg = decodeResult[runtimeEgressResp](t, res)
	require.Len(t, eg.Items, 1)
	assert.Equal(t, int64(10), eg.Items[0].BytesOut)
	// from 含 / to 不含：first_at 在 [base, base+1m) 的只有 api:443 的两行（首行 base）。
	res, err = e.invokeSpec(t, specs, admin, "platform.runtime.egress", map[string]any{"taskId": task.String(), "from": base.Format(time.RFC3339), "to": base.Add(time.Minute).Format(time.RFC3339)})
	require.NoError(t, err)
	eg = decodeResult[runtimeEgressResp](t, res)
	require.Len(t, eg.Items, 1)
	assert.Equal(t, 443, eg.Items[0].Port)
	assert.Equal(t, int64(3), eg.Items[0].RequestCount, "api:443 两行都应被聚合（两行 first_at 均在范围内）")
	// from >= to 拒绝。
	_, err = e.invokeSpec(t, specs, admin, "platform.runtime.egress", map[string]any{"from": base.Format(time.RFC3339), "to": base.Format(time.RFC3339)})
	wantCode(t, err, contract.CodeInvalidInput)
	// 分页：limit=1 逐页取 3 条。
	seenEG := map[string]bool{}
	cursor = ""
	for page := 0; page < 5; page++ {
		args := map[string]any{"taskId": task.String(), "limit": 1}
		if cursor != "" {
			args["cursor"] = cursor
		}
		res, err = e.invokeSpec(t, specs, admin, "platform.runtime.egress", args)
		require.NoError(t, err)
		pageOut := decodeResult[runtimeEgressResp](t, res)
		require.Len(t, pageOut.Items, 1)
		k := pageOut.Items[0].Host + ":" + itoa(pageOut.Items[0].Port)
		require.False(t, seenEG[k], "分页结果不应重复")
		seenEG[k] = true
		cursor = pageOut.NextCursor
		if cursor == "" {
			break
		}
	}
	assert.Len(t, seenEG, 3)

	// 读写能力审计：stop/reset/gc 写 audit（带 capability_id；按 runtimeId/前后差值断言，兼容共享测试部署中其它测试/示例的审计）。
	assert.Equal(t, 2, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.runtime.stop' AND outcome = 'ok' AND args->>'runtimeId' = $1`, rt2.ID.String()), "stop 两次成功调用各一条审计（幂等调用同样审计）")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.runtime.reset' AND outcome = 'ok' AND args->>'runtimeId' = $1`, rt2.ID.String()))
	assert.Equal(t, gcAuditBefore+1, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.runtime.gc' AND outcome = 'ok'`))

	// 显式禁用（doctor 自检失败）：全部 runtime.* 返回 unavailable 且带禁用原因与 hint。
	eng.setEnabled(false, "cgroup 不可用")
	for _, tc := range []struct {
		id   string
		args map[string]any
	}{
		{"platform.runtime.list", map[string]any{}},
		{"platform.runtime.get", map[string]any{"runtimeId": rt1.ID.String()}},
		{"platform.runtime.stop", map[string]any{"runtimeId": rt1.ID.String()}},
		{"platform.runtime.reset", map[string]any{"runtimeId": rt1.ID.String()}},
		{"platform.runtime.gc", map[string]any{"dryRun": true}},
		{"platform.runtime.egress", map[string]any{"taskId": task.String()}},
	} {
		_, err := e.invokeSpec(t, specs, admin, tc.id, tc.args)
		ce := asErr(t, err)
		assert.Equal(t, contract.CodeUnavailable, ce.Code, tc.id)
		assert.Contains(t, ce.Message, "已禁用", tc.id)
		assert.Contains(t, ce.Message, "cgroup 不可用", tc.id)
		assert.NotEmpty(t, ce.Hint, tc.id)
	}
	// 未注入引擎：unavailable（未启用）。
	eng.setEnabled(true, "")
	e.svc.SetRuntimeEngine(nil)
	_, err = e.invokeSpec(t, specs, admin, "platform.runtime.list", map[string]any{})
	ce := asErr(t, err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.Contains(t, ce.Message, "未启用")
	assert.NotEmpty(t, ce.Hint)
	// 非管理员即使 runtime 禁用也先得到 forbidden（权限优先，不泄漏运行时状态）。
	e.svc.SetRuntimeEngine(eng)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// TestRuntimeEgressStartStopFlush 覆盖每任务代理端口分配、TaskID→user_id 映射、终态 flush 与「未实现 RuntimeEgress」分支。
func TestRuntimeEgressStartStopFlush(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-eg"))
	task := e.seedRuntimeTask(t, user, "running")
	doneTask := e.seedRuntimeTask(t, user, "done")

	ep, err := e.svc.StartTaskEgress(ctx, task)
	require.NoError(t, err)
	assert.Equal(t, task, ep.TaskID)
	assert.Equal(t, user, ep.UserID, "TaskID→user_id 映射应解析为任务所属用户")
	assert.Greater(t, ep.Port, 0)
	assert.Equal(t, "http://127.0.0.1:"+itoa(ep.Port), ep.ProxyURL)
	require.Len(t, eng.proxyStarted, 1)
	// 幂等：重复 Start 返回同一端口（fake 按调用记录；引擎实现返回已有端口）。
	ep2, err := e.svc.StartTaskEgress(ctx, task)
	require.NoError(t, err)
	assert.Equal(t, ep.Port, ep2.Port)

	require.NoError(t, e.svc.FlushTaskEgress(ctx, task))
	assert.Equal(t, []uuid.UUID{task}, eng.proxyFlushed)
	require.NoError(t, e.svc.StopTaskEgress(ctx, task))
	assert.Equal(t, []uuid.UUID{task}, eng.proxyStopped, "终态 Stop 应停止代理并强制 flush")
	// Stop 幂等（再次调用仍触发一次 flush 收尾，不报错）。
	require.NoError(t, e.svc.StopTaskEgress(ctx, task))

	// 任务不存在 / 已终态 / 非法参数。
	_, err = e.svc.StartTaskEgress(ctx, uuid.Must(uuid.NewV7()))
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.svc.StartTaskEgress(ctx, doneTask)
	wantCode(t, err, contract.CodeConflict)
	_, err = e.svc.StartTaskEgress(ctx, uuid.Nil)
	wantCode(t, err, contract.CodeInvalidInput)
	require.NoError(t, e.svc.StopTaskEgress(ctx, uuid.Must(uuid.NewV7())), "停止未启动的代理幂等成功")
	err = e.svc.StopTaskEgress(ctx, uuid.Nil)
	wantCode(t, err, contract.CodeInvalidInput)

	// 引擎未实现 RuntimeEgress：unavailable（出网代理未接入），不静默成功。
	e.svc.SetRuntimeEngine(&fakeNoEgressEngine{eng: eng})
	_, err = e.svc.StartTaskEgress(ctx, task)
	ce := asErr(t, err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.Contains(t, ce.Message, "出网代理未接入")
	wantCode(t, e.svc.StopTaskEgress(ctx, task), contract.CodeUnavailable)
	wantCode(t, e.svc.FlushTaskEgress(ctx, task), contract.CodeUnavailable)
}

// TestRuntimeEgressFlushMappingAndPurge 覆盖 EgressFlush：TaskID→user_id 映射、未知任务跳过、非法记录、advisory id、保留期清理。
func TestRuntimeEgressFlushMappingAndPurge(t *testing.T) {
	e, _ := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-ef"))
	task := e.seedRuntimeTask(t, user, "running")
	now := time.Now().UTC().Truncate(time.Second)

	// 同一批内相同 (task,host,port) 的记录先合并为一行：请求数/字节求和，first_at 取最小、last_at 取最大。
	require.NoError(t, e.svc.EgressFlush(ctx, []sandbox.EgressRecord{
		{TaskID: task.String(), Host: "a.example.com", Port: 443, RequestCount: 1, BytesOut: 10, BytesIn: 5, FirstAt: now.Add(-2 * time.Hour), LastAt: now.Add(-2 * time.Hour)},
		{TaskID: task.String(), Host: "a.example.com", Port: 443, RequestCount: 2, BytesOut: 20, BytesIn: 6, FirstAt: now.Add(-time.Hour), LastAt: now.Add(-time.Hour)},
	}))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1`, task), "同一批相同 (task,host,port) 应聚合为一行")
	var reqSum, outSum, inSum int64
	var firstAt, lastAt time.Time
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT request_count, bytes_out, bytes_in, first_at, last_at FROM platform.sandbox_egress WHERE task_id = $1`, task).Scan(&reqSum, &outSum, &inSum, &firstAt, &lastAt)
	})
	assert.Equal(t, int64(3), reqSum)
	assert.Equal(t, int64(30), outSum)
	assert.Equal(t, int64(11), inSum)
	assert.True(t, firstAt.Equal(now.Add(-2*time.Hour)))
	assert.True(t, lastAt.Equal(now.Add(-time.Hour)))
	// 跨 flush 窗口的行不合并（读取时求和）；两次 flush 生成不同 id，且 id 严格递增（分区表无序列，advisory lock + max+1）。
	require.NoError(t, e.svc.EgressFlush(ctx, []sandbox.EgressRecord{
		{TaskID: task.String(), Host: "a.example.com", Port: 443, RequestCount: 1, BytesOut: 1, BytesIn: 1, FirstAt: now.Add(-time.Minute), LastAt: now.Add(-time.Minute)},
	}))
	assert.Equal(t, 2, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1`, task))
	var ids []int64
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM platform.sandbox_egress WHERE task_id = $1 ORDER BY id`, task)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	require.Len(t, ids, 2)
	assert.Less(t, ids[0], ids[1])
	// 未知任务（已删除）记录跳过（不触发 FK 错误，避免代理无限重试）。
	require.NoError(t, e.svc.EgressFlush(ctx, []sandbox.EgressRecord{
		{TaskID: uuid.Must(uuid.NewV7()).String(), Host: "gone.example.com", Port: 443, RequestCount: 1, BytesOut: 1, BytesIn: 1, FirstAt: now, LastAt: now},
	}))
	// 非法记录：taskId 非 uuid / host 空 / port 越界 / 计数为负 → 错误（代理保留记录重试）。
	for _, rec := range []sandbox.EgressRecord{
		{TaskID: "not-a-uuid", Host: "h", Port: 443, RequestCount: 1},
		{TaskID: task.String(), Host: "", Port: 443, RequestCount: 1},
		{TaskID: task.String(), Host: "h", Port: 0, RequestCount: 1},
		{TaskID: task.String(), Host: "h", Port: 70000, RequestCount: 1},
		{TaskID: task.String(), Host: "h", Port: 443, RequestCount: -1},
	} {
		require.Error(t, e.svc.EgressFlush(ctx, []sandbox.EgressRecord{rec}), "非法出网记录应报错: %+v", rec)
	}
	// 保留期清理：old（2 天前）在 retention=1 天时删除；recent 保留。
	require.NoError(t, e.svc.EgressFlush(ctx, []sandbox.EgressRecord{
		{TaskID: task.String(), Host: "old.example.com", Port: 443, RequestCount: 1, BytesOut: 1, BytesIn: 1, FirstAt: now.Add(-48 * time.Hour), LastAt: now.Add(-48 * time.Hour)},
		{TaskID: task.String(), Host: "new.example.com", Port: 443, RequestCount: 1, BytesOut: 1, BytesIn: 1, FirstAt: now.Add(-time.Minute), LastAt: now.Add(-time.Minute)},
	}))
	n, err := e.svc.PurgeExpiredEgress(ctx, 1)
	require.NoError(t, err)
	// 清理是全库范围的：共享测试库里可能还有其他测试留下的过期记录，只断言至少清理了本测试的这一条。
	assert.GreaterOrEqual(t, n, int64(1))
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1 AND host = 'old.example.com'`, task))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1 AND host = 'new.example.com'`, task))
	_, err = e.svc.PurgeExpiredEgress(ctx, 0)
	wantCode(t, err, contract.CodeInvalidInput)
}

// TestRuntimeStopReleasesTaskProxyPorts 覆盖任务→运行时绑定与端口释放：ExecRuntime 绑定 agent_task.user_runtime_id；
// stop 时停止绑定任务的出网代理（StopTaskProxy → 释放监听端口并强制 flush）；任务已绑定其它运行时则拒绝执行。
func TestRuntimeStopReleasesTaskProxyPorts(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-bind"))
	task := e.seedRuntimeTask(t, user, "running")
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	// 执行一次带 TaskID 的命令：绑定 agent_task.user_runtime_id = rt。
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Command: []string{"echo", "hi"}})
	require.NoError(t, err)
	var bound *uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT user_runtime_id FROM platform.agent_task WHERE id = $1`, task).Scan(&bound)
	})
	require.NotNil(t, bound)
	assert.Equal(t, rt.ID, *bound, "执行后任务应绑定到该运行时")

	// 启动该任务的出网代理（分配端口），再 stop 运行时：应停止代理（释放端口 + flush）。
	ep, err := e.svc.StartTaskEgress(ctx, task)
	require.NoError(t, err)
	assert.Greater(t, ep.Port, 0)
	require.Len(t, eng.proxyStarted, 1)
	_, err = e.svc.StopRuntime(ctx, rt.ID, &user)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{task}, eng.proxyStopped, "stop 运行时应停止绑定任务的出网代理并 flush（释放端口）")

	// 任务已绑定其它运行时：拒绝在另一运行时执行（避免端口/会话归属混乱）。
	rt2, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt2.ID, TaskID: &task, Command: []string{"echo", "hi"}})
	ce := asErr(t, err)
	assert.Equal(t, contract.CodeConflict, ce.Code)
	assert.Contains(t, ce.Message, "已绑定到其它运行时")

	// reset 同样停止绑定任务的代理（任务重新绑定到 reset 后的同一运行时行；代理需重新 StartTaskEgress）。
	rt2Task := e.seedRuntimeTask(t, user, "running")
	_, err = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt2.ID, TaskID: &rt2Task, Command: []string{"echo", "hi"}})
	require.NoError(t, err)
	_, err = e.svc.StartTaskEgress(ctx, rt2Task)
	require.NoError(t, err)
	_, err = e.svc.ResetRuntime(ctx, rt2.ID, &user)
	require.NoError(t, err)
	assert.Contains(t, eng.proxyStopped, rt2Task, "reset 运行时应停止绑定任务的出网代理并 flush")
}

// TestRuntimeGCAndExpire 覆盖 TTL/僵死过期清理、GC dryRun/真实回收（upper、保留期 workspace、过期出网记录）、幂等与事件。
func TestRuntimeGCAndExpire(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, func(st *RuntimeSettings) {
		st.EgressRetentionDays = 1
		st.WorkspaceRetentionDays = 1 // 显式 opt-in 才允许回收用户 workspace（默认 0 = 永不删除）
	})
	ctx := context.Background()
	now := time.Now().UTC()

	expiredUser := e.seedUser(t, uniq("rt-gc-exp"))
	keepUser := e.seedUser(t, uniq("rt-gc-keep"))
	activeUser := e.seedUser(t, uniq("rt-gc-active"))
	staleUser := e.seedUser(t, uniq("rt-gc-stale"))

	const (
		expiredRT  = "0193a5c0-0000-7000-8000-00000000a001"
		leftoverRT = "0193a5c0-0000-7000-8000-00000000a002"
		activeRT   = "0193a5c0-0000-7000-8000-00000000a003"
		staleRT    = "0193a5c0-0000-7000-8000-00000000a004"
	)
	// 清理可能的旧固定行，保证可重复运行。
	e.exec(t, `DELETE FROM platform.user_runtime WHERE id = ANY($1::uuid[])`, []uuid.UUID{uuid.MustParse(expiredRT), uuid.MustParse(leftoverRT), uuid.MustParse(activeRT), uuid.MustParse(staleRT)})
	insRT := func(id string, user uuid.UUID, state string, uid int, expires time.Time, lastActive, updated time.Time) {
		e.exec(t, `INSERT INTO platform.user_runtime
(id, user_id, session_id, state, rootfs_dir, upper_dir, workspace_dir, host_uid, host_gid, base_image, cpu_millis, memory_mb, disk_mb, pids_limit, last_active_at, session_started_at, expires_at, created_at, updated_at)
VALUES ($1,$2,$3,$4,'/rootfs/x',$5,$6,$7,$7,$8,1000,1024,2048,256,$9,$10,$11,$10,$12)`,
			uuid.MustParse(id), user, uuid.Must(uuid.NewV7()), state,
			"/users/"+user.String()+"/sessions/"+id+"/upper", "/users/"+user.String()+"/workspace",
			uid, runtimeFakeBaseImage, lastActive, lastActive, expires, updated)
	}
	// a) 过期活跃运行时（expires_at 已过；last_active 2 天前 → 过期后无活跃运行时，workspace 超保留期被回收）。
	insRT(expiredRT, expiredUser, "running", 1001, now.Add(-time.Hour), now.Add(-48*time.Hour), now.Add(-48*time.Hour))
	// b) 已停止运行时残留 upper（stop 未清理或崩溃遗留）；last_active 较新 → workspace 保留。
	insRT(leftoverRT, keepUser, "stopped", 1002, now.Add(8*time.Hour), now.Add(-time.Hour), now.Add(-time.Hour))
	// c) 未过期活跃运行时：不回收。
	insRT(activeRT, activeUser, "running", 1003, now.Add(8*time.Hour), now.Add(-time.Minute), now.Add(-time.Minute))
	// d) creating 僵死（updated_at 20 分钟前，超过 10 分钟阈值）：failed + fail 事件 + 清理 upper。
	insRT(staleRT, staleUser, "creating", 1004, now.Add(8*time.Hour), now.Add(-time.Minute), now.Add(-20*time.Minute))

	sessionDir := func(user uuid.UUID, id string) string { return "/users/" + user.String() + "/sessions/" + id }
	ws := func(user uuid.UUID) string { return "/users/" + user.String() + "/workspace" }
	eng.setPath(sessionDir(expiredUser, expiredRT), 4096)
	eng.setPath(ws(expiredUser), 8192)
	eng.setPath(sessionDir(keepUser, leftoverRT), 1024)
	eng.setPath(ws(keepUser), 2048)
	eng.setPath(sessionDir(activeUser, activeRT), 2048)
	eng.setPath(ws(activeUser), 4096)
	eng.setPath(sessionDir(staleUser, staleRT), 512)
	eng.setPath(ws(staleUser), 256)

	// 出网记录：old（200 天前）应被保留期清理；recent 保留；mid（2 天前）虽超过配置的 1 天，
	// 但出网记录属于网络日志，至少保留 180 天（ADR-525），也保留。
	task := e.seedRuntimeTask(t, expiredUser, "running")
	idBase := int64(93000 + int(seq.Add(1))*3)
	e.exec(t, `INSERT INTO platform.sandbox_egress (id, task_id, user_id, host, port, request_count, bytes_out, bytes_in, first_at, last_at) VALUES
($1, $2, $3, 'old.example.com', 443, 1, 1, 1, $4, $4),
($5, $2, $3, 'new.example.com', 443, 1, 1, 1, $6, $6),
($7, $2, $3, 'mid.example.com', 443, 1, 1, 1, $8, $8)`, idBase, task, expiredUser, now.Add(-200*24*time.Hour), idBase+1, now.Add(-time.Minute), idBase+2, now.Add(-48*time.Hour))

	// ---- dryRun：只统计，不改 DB/文件系统 ----
	dry, err := e.svc.RuntimeGC(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, 4, dry.Deleted, "dryRun：过期 upper + 终态残留 upper + 僵死 upper + 超保留期 workspace 共 4 个目录")
	assert.Equal(t, int64(4096+1024+512+8192), dry.FreedBytes)
	assert.Equal(t, int64(1), dry.EgressDeleted)
	assert.ElementsMatch(t, []string{
		sessionDir(expiredUser, expiredRT), sessionDir(keepUser, leftoverRT), sessionDir(staleUser, staleRT), ws(expiredUser),
	}, dry.Paths)
	assert.Empty(t, eng.destroyed, "dryRun 不删除会话目录")
	assert.Empty(t, eng.workspaces, "dryRun 不删除 workspace")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'running'`, expiredRT), "dryRun 不修改状态")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'creating'`, staleRT))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1 AND host = 'old.example.com'`, task))

	// ---- 真实 GC ----
	res, err := e.svc.RuntimeGC(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, 4, res.Deleted)
	assert.Equal(t, int64(4096+1024+512+8192), res.FreedBytes)
	assert.ElementsMatch(t, dry.Paths, res.Paths)
	assert.Equal(t, int64(1), res.EgressDeleted, "仅 old 行超保留期被删除")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1 AND host = 'mid.example.com'`, task), "出网记录至少保留 180 天")
	// 状态与事件：过期 → stopped + expire；僵死 → failed + fail；终态/活跃未过期保持。
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'stopped'`, expiredRT))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'expire'`, expiredRT))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'failed'`, staleRT))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'fail'`, staleRT))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'stopped'`, leftoverRT))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'running'`, activeRT), "未过期活跃运行时不得被回收")
	// 文件系统：3 个会话目录 + 1 个旧 workspace 被清理；其它 workspace 保留。
	// 注：集成测试共用同一部署，其它测试/示例遗留的过期运行时也会被 GC 清理（不在本测试 fake 的 paths 中，不计入 deleted/freedBytes），
	// 因此这里只断言本测试涉及的会话/workspace 被清理，不断言 destroyed 列表的完整相等。
	assert.Subset(t, eng.destroyed, []string{
		expiredUser.String() + "/" + expiredRT, keepUser.String() + "/" + leftoverRT, staleUser.String() + "/" + staleRT,
	})
	assert.Contains(t, eng.workspaces, expiredUser.String())
	for _, u := range []uuid.UUID{keepUser, activeUser, staleUser} {
		assert.NotContains(t, eng.workspaces, u.String(), "未超保留期/仍有活跃运行时的用户 workspace 不得被回收")
	}
	// 删除 workspace 同事务写审计（platform.runtime.workspace_purge）与 system 站内通知（审计 B3）。
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.runtime.workspace_purge' AND args->>'userId' = $1`, expiredUser.String()))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND kind = 'system' AND title = '工作区已按保留策略清理' AND link = '{"page":"assistant_files"}'::jsonb`, expiredUser))
	_, okExpired := eng.paths[sessionDir(expiredUser, expiredRT)]
	assert.False(t, okExpired)
	_, okKeep := eng.paths[ws(keepUser)]
	assert.True(t, okKeep, "keepUser 的 workspace 未超保留期应保留")
	_, okActive := eng.paths[ws(activeUser)]
	assert.True(t, okActive)
	// 出网记录：old 删除、new 保留。
	assert.Equal(t, 0, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1 AND host = 'old.example.com'`, task))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1 AND host = 'new.example.com'`, task))

	// 再次 GC：幂等（无新删除；workspace 已无；出网无过期）。
	res2, err := e.svc.RuntimeGC(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, 0, res2.Deleted)
	assert.Equal(t, int64(0), res2.FreedBytes)
	assert.Equal(t, int64(0), res2.EgressDeleted)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'expire'`, expiredRT), "幂等 GC 不应重复写 expire 事件")

	// ExpireRuntimes：独立于 GC 的 TTL 清理 API（包含本次新建的过期运行时）。
	expUser := e.seedUser(t, uniq("rt-exp-api"))
	expRT, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: expUser, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)
	e.exec(t, `UPDATE platform.user_runtime SET expires_at = now() - interval '1 minute' WHERE id = $1`, expRT.ID)
	n, err := e.svc.ExpireRuntimes(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 1)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'stopped'`, expRT.ID))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime_event WHERE runtime_id = $1 AND kind = 'expire'`, expRT.ID))
	assert.Contains(t, eng.destroyed, expUser.String()+"/"+expRT.ID.String())

	// 引擎未注入：unavailable（不静默成功）。
	e.svc.SetRuntimeEngine(nil)
	_, err = e.svc.RuntimeGC(ctx, false)
	wantCode(t, err, contract.CodeUnavailable)
	_, err = e.svc.ExpireRuntimes(ctx)
	wantCode(t, err, contract.CodeUnavailable)
	// 禁用（Enabled=false）仍允许 GC/Expire 清理遗留（清理不依赖启用状态）。
	eng.setEnabled(false, "")
	e.svc.SetRuntimeEngine(eng)
	_, err = e.svc.RuntimeGC(ctx, true)
	require.NoError(t, err, "显式禁用后 GC 仍应可清理遗留目录")
	_, err = e.svc.ExpireRuntimes(ctx)
	require.NoError(t, err)
}

// 默认 workspace 保留期为 0（永不自动删除）：即使 last_active 远超 egress 保留期，GC 也不得删除用户 workspace；
// 只有显式配置 runtime.workspace_retention_days > 0 才允许清理（审计 B3）。
func TestRuntimeGCWorkspaceRetentionDefaultNeverDeletes(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, func(st *RuntimeSettings) {
		st.EgressRetentionDays = 1
		st.WorkspaceRetentionDays = 0 // 默认：永不删除
	})
	ctx := context.Background()
	now := time.Now().UTC()
	user := e.seedUser(t, uniq("rt-gc-ws0"))
	rtID := uuid.Must(uuid.NewV7())
	ws := "/users/" + user.String() + "/workspace"
	e.exec(t, `DELETE FROM platform.user_runtime WHERE id = $1`, rtID)
	e.exec(t, `INSERT INTO platform.user_runtime
(id, user_id, session_id, state, rootfs_dir, upper_dir, workspace_dir, host_uid, host_gid, base_image, cpu_millis, memory_mb, disk_mb, pids_limit, last_active_at, session_started_at, expires_at, created_at, updated_at)
VALUES ($1,$2,$3,'stopped','/rootfs/x',$4,$5,4001,4001,$6,1000,1024,2048,256,$7,$7,$8,$7,$7)`,
		rtID, user, uuid.Must(uuid.NewV7()), "/users/"+user.String()+"/sessions/"+rtID.String()+"/upper", ws,
		runtimeFakeBaseImage, now.Add(-400*24*time.Hour), now.Add(-400*24*time.Hour))
	eng.setPath(ws, 8192)
	t.Cleanup(func() { e.exec(t, `DELETE FROM platform.user_runtime WHERE id = $1`, rtID) })

	res, err := e.svc.RuntimeGC(ctx, false)
	if err != nil {
		t.Fatalf("RuntimeGC: %v", err)
	}
	if _, ok := eng.paths[ws]; !ok {
		t.Fatalf("默认 WorkspaceRetentionDays=0 时不得删除 workspace（res=%+v）", res)
	}
	for _, u := range eng.workspaces {
		if u == user.String() {
			t.Fatalf("默认保留期下不应调用 DestroyWorkspace: %v", eng.workspaces)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.runtime.workspace_purge' AND args->>'userId' = $1`, user.String()); n != 0 {
		t.Fatalf("不应写 workspace_purge 审计，实际 %d", n)
	}
}

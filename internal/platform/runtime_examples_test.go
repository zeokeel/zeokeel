package platform

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// seedRuntimeExamples 准备 platform.runtime.* 能力示例的固定数据（可重复执行）：
//   - exAdminUser（platform_admin 角色兜底）；
//   - 4 个会话级运行时：running / stopped / running（stop 示例目标）/ running（reset 示例目标）；
//   - 一个 personal 会话与 running 任务（出网记录与 TaskID→user_id 映射）；
//   - sandbox_egress：api.example.com:443（两行聚合为 requestCount=3、300/110）与 files.example.com:443。
//
// 由 lead 在 contract_integration_test.go 的 seedExamples 末尾调用；并在 newTestEnv 注入 fake 引擎：
//
//	svc.SetRuntimeEngine(newRuntimeFakeEngine())
//
// 以便 TestContractAllSpecs 能覆盖 runtime.* 示例（真实沙箱由 TestRuntimeRealSandboxExec 与 internal/sandbox 覆盖）。
func (e *testEnv) seedRuntimeExamples(t *testing.T) {
	t.Helper()
	adminID := uuid.MustParse(exAdminUser)
	runningID := uuid.MustParse(exRuntimeRunning)
	stoppedID := uuid.MustParse(exRuntimeStopped)
	stoppableID := uuid.MustParse(exRuntimeStoppable)
	resettableID := uuid.MustParse(exRuntimeResettable)
	convID := uuid.MustParse(exRuntimeConversation)
	taskID := uuid.MustParse(exRuntimeTask)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 14, h, m, 0, 0, time.UTC) }
	sha := runtimeFakeBaseImage
	upper := func(rt string) string { return "/users/" + adminID.String() + "/sessions/" + rt + "/upper" }
	ws := "/users/" + adminID.String() + "/workspace"
	rootfs := "/rootfs/" + sha

	// 1) 调用者：exAdminUser + platform_admin（兜底，与其它示例种子一致）
	e.exec(t, `INSERT INTO platform.users (id, username, display_name, email, status, created_at, updated_at)
VALUES ($1, 'exadmin', '平台管理员', 'admin@example.com', 'active', now(), now())
ON CONFLICT (id) DO UPDATE SET username = EXCLUDED.username, display_name = EXCLUDED.display_name, email = EXCLUDED.email, status = EXCLUDED.status`, adminID)
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'user', $1) ON CONFLICT DO NOTHING`, adminID)

	// 2) 清理上次运行的示例数据（运行时事件/出网/任务/会话级联；固定 ID 可重复插入）
	e.exec(t, `DELETE FROM platform.sandbox_egress WHERE task_id = $1`, taskID)
	e.exec(t, `DELETE FROM platform.agent_task WHERE id = $1`, taskID)
	e.exec(t, `DELETE FROM platform.assistant_conversation WHERE id = $1`, convID)
	e.exec(t, `DELETE FROM platform.user_runtime WHERE id = ANY($1::uuid[])`, []uuid.UUID{runningID, stoppedID, stoppableID, resettableID})

	// 3) personal 会话 + running 任务（示例 egress 的 task_id 与 user 映射）
	e.exec(t, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, NULL, $2, '运行时示例会话', 0, $3, $3, 'personal')`, convID, adminID, at(9, 0))
	e.exec(t, `INSERT INTO platform.agent_task
(id, conversation_id, user_id, goal, origin, source, allowed_caps, budget, state, session_id, created_at, updated_at)
VALUES ($1, $2, $3, '示例：在沙箱内执行命令', 'user_directive', '["console_input"]'::jsonb, '[]'::jsonb, '{}'::jsonb, 'running', $4, $5, $5)`,
		taskID, convID, adminID, uuid.Must(uuid.NewV7()), at(9, 0))

	// 4) 出网流量（按 task/host/port 聚合：api.example.com:443 → requestCount 3、bytesOut 300、bytesIn 110）
	e.exec(t, `INSERT INTO platform.sandbox_egress (id, task_id, user_id, host, port, request_count, bytes_out, bytes_in, first_at, last_at) VALUES
(90011, $1, $2, 'api.example.com', 443, 2, 100, 50, $3, $4),
(90012, $1, $2, 'api.example.com', 443, 1, 200, 60, $4, $4),
(90013, $1, $2, 'files.example.com', 443, 1, 10, 20, $3, $3)`, taskID, adminID, at(9, 4), at(9, 5))

	// 5) 运行时行：host_uid 165530..165533（在默认 uid 区间内；165531 已停止不占活跃唯一索引）
	e.exec(t, `INSERT INTO platform.user_runtime
(id, user_id, session_id, state, rootfs_dir, upper_dir, workspace_dir, host_uid, host_gid, base_image,
 cpu_millis, memory_mb, disk_mb, pids_limit, owner_instance, last_active_at, session_started_at, expires_at, created_at, updated_at)
VALUES
($1, $5, $6, 'running', $7, $8, $9, 165530, 165530, $10, 1000, 1024, 2048, 256, $11, $12, $13, $14, $13, $12),
($2, $5, $15, 'stopped', $7, $8, $9, 165531, 165531, $10, 1000, 1024, 2048, 256, $11, $12, $13, $14, $13, $12),
($3, $5, $16, 'running', $7, $8, $9, 165532, 165532, $10, 1000, 1024, 2048, 256, $11, $12, $13, $14, $13, $12),
($4, $5, $17, 'running', $7, $8, $9, 165533, 165533, $10, 1000, 1024, 2048, 256, $11, $12, $13, $14, $13, $12)`,
		runningID, stoppedID, stoppableID, resettableID, adminID,
		uuid.MustParse(exRuntimeSession), rootfs, upper(runningID.String()), ws, sha,
		uuid.MustParse("0193a5c0-0000-7000-8000-0000000000aa"),
		at(9, 5), at(9, 0), at(17, 0),
		uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()))

	// 6) exRuntimeRunning 的事件：create（09:00:00）+ start（09:00:01）
	e.exec(t, `INSERT INTO platform.user_runtime_event (runtime_id, user_id, at, kind, actor, detail) VALUES
($1, $2, $3, 'create', $2, '{"baseImage":"`+sha+`","hostUid":165530}'::jsonb),
($1, $2, $4, 'start', $2, '{"hostUid":165530}')`, runningID, adminID, at(9, 0), at(9, 0).Add(time.Second))
}

// TestRuntimeExamplesContract 对 6 个 runtime 能力做契约测试（输入校验 → 执行 → 输出符合 outputSchema）与静态检查；
// 不依赖 specs.go/authz.go 接线（lead 接入后 TestContractAllSpecs 也会覆盖）。
func TestRuntimeExamplesContract(t *testing.T) {
	e := newTestEnv(t)
	e.svc.SetRuntimeEngine(newRuntimeFakeEngine())
	e.seedRuntimeExamples(t)
	p := &contract.Principal{UserID: uuid.MustParse(exAdminUser), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI,
		Scopes: []string{"platform:admin"}, AuthTime: time.Now()}
	specs := e.svc.runtimeSpecs()
	wantIDs := []string{
		"platform.runtime.egress", "platform.runtime.gc", "platform.runtime.get",
		"platform.runtime.list", "platform.runtime.mine", "platform.runtime.reset", "platform.runtime.stop",
	}
	ids := make([]string, 0, len(specs))
	for _, sp := range specs {
		ids = append(ids, sp.ID)
		if !sp.Expose.MCP || !sp.Expose.UI {
			t.Errorf("%s 应同时暴露给 MCP 与界面（10.13）", sp.ID)
		}
		switch sp.ID {
		case "platform.runtime.list", "platform.runtime.get", "platform.runtime.egress", "platform.runtime.mine":
			if sp.Kind != contract.KindQuery || sp.Risk != contract.RiskLow || sp.Confirm != contract.ConfirmNone {
				t.Errorf("%s 应为 low 风险 query", sp.ID)
			}
		case "platform.runtime.stop", "platform.runtime.reset", "platform.runtime.gc":
			if sp.Kind != contract.KindMutation {
				t.Errorf("%s 应为 mutation", sp.ID)
			}
			if sp.Risk != contract.RiskHigh || sp.Confirm != contract.ConfirmHuman {
				t.Errorf("%s 应为 high + human（平台管理类默认，10.1.2）", sp.ID)
			}
			if !sp.Annotations.Destructive {
				t.Errorf("%s 应标记 destructive", sp.ID)
			}
		default:
			t.Errorf("出现未预期的能力 %s", sp.ID)
		}
	}
	slices.Sort(ids)
	if !slices.Equal(ids, wantIDs) {
		t.Errorf("能力 ID = %v，want %v", ids, wantIDs)
	}

	// 示例顺序：list → get → stop → reset → gc → egress。
	// stop 示例把 exRuntimeStoppable 停掉；reset 示例把 exRuntimeResettable 重建；gc dryRun 只统计；egress 只读。
	for _, sp := range specs {
		t.Run(sp.ID, func(t *testing.T) { checkExamples(t, sp, p) })
	}

	// 可重复运行：再次 seed 后所有示例仍通过（-count>1）。
	e.seedRuntimeExamples(t)
	for _, sp := range specs {
		checkExamples(t, sp, p)
	}

	// 示例执行后的状态：exRuntimeStoppable 已 stopped；exRuntimeResettable 仍 running（员工固定 uid，在 fake 引擎区间内）。
	rt, _, err := e.svc.GetRuntime(t.Context(), uuid.MustParse(exRuntimeStoppable))
	if err != nil || rt.State != RuntimeStateStopped {
		t.Fatalf("stop 示例后 exRuntimeStoppable 应为 stopped: %+v err=%v", rt, err)
	}
	rt, _, err = e.svc.GetRuntime(t.Context(), uuid.MustParse(exRuntimeResettable))
	if err != nil || rt.State != RuntimeStateRunning {
		t.Fatalf("reset 示例后 exRuntimeResettable 应为 running: %+v err=%v", rt, err)
	}
	if rt.HostUID == 165533 {
		t.Error("reset 示例应迁移到员工在当前 uid 区间内的固定 uid（165533 不在 fake 引擎区间内）")
	}
}

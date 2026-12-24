package platform

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 本文件是 Agent 任务核心（第 20.3 节）的 PG 19 集成测试：迁移 0015、任务创建与校验、
// 事件序号原子递增、状态迁移与同会话唯一活跃约束、回合/检查点/恢复、黑板只增与版本化读取、
// 崩溃恢复、能力权限与 list/get/cancel/resume。对应迁移 platform/0015_agent_platform.up.sql。

// ---- 测试辅助 ----

func (e *testEnv) agentTx(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) error {
	t.Helper()
	return store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, fn)
}

func (e *testEnv) agentStrings(t *testing.T, sql string, args ...any) []string {
	t.Helper()
	var out []string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	return out
}

func agentPgErr(t *testing.T, err error) *pgconn.PgError {
	t.Helper()
	if err == nil {
		t.Fatal("应返回数据库错误")
	}
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		t.Fatalf("错误不是 PgError: %T %v", err, err)
	}
	return pe
}

func wantPgErr(t *testing.T, err error, code, constraint string) {
	t.Helper()
	pe := agentPgErr(t, err)
	if pe.Code != code {
		t.Fatalf("SQLSTATE = %s，want %s（%v）", pe.Code, code, err)
	}
	if constraint != "" && pe.ConstraintName != constraint {
		t.Fatalf("约束名 = %q，want %q（%v）", pe.ConstraintName, constraint, err)
	}
}

func (e *testEnv) seedAgentConversation(t *testing.T, user uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, NULL, $2, $3, 0, now(), now(), 'personal')`, id, user, "会话 "+uniq("conv"))
	return id
}

// seedAgentRuntime 插入一条 running 状态的会话级运行时（第 20.2.4 节），用于验证任务的 user_runtime 绑定。
func (e *testEnv) seedAgentRuntime(t *testing.T, user, session uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	hostUID := 100000 + int(seq.Add(1))
	now := time.Now()
	// 清理：测试结束先删引用该运行时/session 的任务，再删运行时行（避免污染 RuntimeGC 等全局扫描测试）。
	t.Cleanup(func() {
		e.exec(t, `DELETE FROM platform.agent_task WHERE user_runtime_id = $1 OR session_id = $2`, id, session)
		e.exec(t, `DELETE FROM platform.user_runtime WHERE id = $1`, id)
	})
	e.exec(t, `INSERT INTO platform.user_runtime
(id, user_id, session_id, state, rootfs_dir, upper_dir, workspace_dir, host_uid, host_gid, base_image,
 cpu_millis, memory_mb, disk_mb, pids_limit, session_started_at, expires_at, created_at, updated_at)
VALUES ($1, $2, $3, 'running', '/rootfs', '/sessions/u', '/users/ws', $4, $4, 'sha256:base', 1000, 512, 1024, 64, $5, $6, $5, $5)`,
		id, user, session, hostUID, now, now.Add(8*time.Hour))
	return id
}

func (e *testEnv) createAgentTask(t *testing.T, user, conv uuid.UUID, opts ...func(*CreateTaskInput)) *Task {
	t.Helper()
	in := CreateTaskInput{
		ConversationID: conv,
		UserID:         user,
		Goal:           "完成任务 " + uniq("goal"),
		Source:         []string{SourceConsoleInput},
		AllowedCaps:    []string{"crm.customer.query"},
		Budget:         json.RawMessage(`{"maxModelCalls":5,"maxTokens":1000,"maxWrites":2}`),
		SessionID:      uuid.Must(uuid.NewV7()),
	}
	for _, o := range opts {
		o(&in)
	}
	task, err := e.svc.CreateTask(context.Background(), in)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	return task
}

func (e *testEnv) agentSpecs() []contract.CapabilitySpec { return e.svc.agentTaskSpecs() }

func (e *testEnv) invokeAgent(t *testing.T, p *contract.Principal, id string, args any) (*contract.Result, error) {
	t.Helper()
	return e.invokeSpec(t, e.agentSpecs(), p, id, args)
}

func (e *testEnv) mustInvokeAgent(t *testing.T, p *contract.Principal, id string, args any) map[string]any {
	t.Helper()
	res, err := e.invokeAgent(t, p, id, args)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return mustJSON(t, res.Value)
}

func (e *testEnv) seedAgentEgress(t *testing.T, task *Task, host string, port int, bytesOut, bytesIn int64) {
	t.Helper()
	e.exec(t, `INSERT INTO platform.sandbox_egress (id, task_id, user_id, host, port, request_count, bytes_out, bytes_in, first_at, last_at)
VALUES ($1, $2, $3, $4, $5, 1, $6, $7, now(), now())`, 900000+seq.Add(1), task.ID, task.UserID, host, port, bytesOut, bytesIn)
}

func agentRawEqual(t *testing.T, raw json.RawMessage, want string) {
	t.Helper()
	var gotV, wantV any
	if err := json.Unmarshal(raw, &gotV); err != nil {
		t.Fatalf("解析实际 JSON 失败: %v（%s）", err, raw)
	}
	if err := json.Unmarshal([]byte(want), &wantV); err != nil {
		t.Fatalf("解析期望 JSON 失败: %v（%s）", err, want)
	}
	if !reflect.DeepEqual(gotV, wantV) {
		t.Fatalf("JSON = %s，want %s", raw, want)
	}
}

func mustEventPayload(t *testing.T, ev TaskEvent) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(ev.Payload, &m); err != nil {
		t.Fatalf("解析事件负载失败: %v（%s）", err, ev.Payload)
	}
	return m
}

// ---- 迁移 0015 验证 ----

func TestAgentTaskMigration0015(t *testing.T) {
	e := newTestEnv(t)

	// 1) 迁移已记录且名称正确
	got := e.agentStrings(t, `SELECT version::text || ':' || name FROM platform.schema_migration WHERE version = 15`)
	if !slices.Equal(got, []string{"15:agent_platform"}) {
		t.Fatalf("schema_migration 0015 = %v", got)
	}

	// 2) 0015 建表与 0015 对 assistant_conversation 的扩展列
	tables := []string{"agent_task", "agent_turn_record", "agent_task_event", "agent_checkpoint", "agent_blackboard",
		"user_runtime", "user_runtime_event", "sandbox_exec_result", "sandbox_egress", "mcp_grant", "agent_grant_token", "skill", "skill_grant"}
	for _, tb := range tables {
		var exists bool
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT to_regclass('platform.' || $1) IS NOT NULL`, tb).Scan(&exists)
		})
		if !exists {
			t.Errorf("迁移 0015 缺少表 platform.%s", tb)
		}
	}

	// 3) agent_task 列与规格 20.3.5 / 迁移一致
	cols := e.agentStrings(t, `SELECT attname::text || ' ' || format_type(atttypid, atttypmod) || CASE WHEN attnotnull THEN ' not null' ELSE '' END
FROM pg_attribute WHERE attrelid = 'platform.agent_task'::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum`)
	wantCols := []string{
		"id uuid not null", "conversation_id uuid not null", "parent_task_id uuid", "user_id uuid not null", "goal text not null",
		"origin text not null", "source jsonb not null", "directive_msg uuid", "allowed_caps jsonb not null",
		"tools_version integer not null", "budget jsonb not null", "used jsonb not null", "output_schema jsonb",
		"state text not null", "waiting_for jsonb", "error jsonb", "result jsonb", "artifacts jsonb",
		"session_id uuid not null", "user_runtime_id uuid", "snapshot_no bigint", "priority integer not null",
		"heartbeat_at timestamp with time zone", "lease_until timestamp with time zone", "event_seq bigint not null",
		"created_at timestamp with time zone not null", "updated_at timestamp with time zone not null", "expires_at timestamp with time zone",
		// 迁移 0038（ADR-319）：执行出错计数与退避
		"run_errors integer not null", "retry_after timestamp with time zone",
		// 迁移 0065（ADR-473）：spawn_task 派出关系
		"spawned_by_task_id uuid",
		"grant_jti uuid", // 0067（ADR-476）
		"spawn_key text", // 0069（ADR-481）：spawn_task 幂等键
	}
	if !slices.Equal(cols, wantCols) {
		t.Fatalf("agent_task 列 = %v\nwant %v", cols, wantCols)
	}

	// 4) 关键索引（调度、租约、等待 TTL、同会话唯一活跃、事件/检查点/黑板）
	idx := e.agentStrings(t, `SELECT indexname::text FROM pg_indexes WHERE schemaname = 'platform' AND tablename = ANY($1)`,
		[]string{"agent_task", "agent_turn_record", "agent_task_event", "agent_checkpoint", "agent_blackboard",
			"agent_task_session_executing"}) // 同会话唯一执行中在辅助表上（ADR-534）
	for _, want := range []string{
		"ix_task_sched", "ix_task_lease", "ix_task_waiting_expiry", "ux_task_session_executing", "ix_task_conversation", "ix_task_user",
		"ix_task_event_at", "ix_checkpoint_task", "ix_blackboard_task", "ix_blackboard_user",
	} {
		if !slices.Contains(idx, want) {
			t.Errorf("缺少索引 %s；现有 %v", want, idx)
		}
	}

	// 5) 约束行为：ck_task_waiting（waiting_* 与 waiting_for 必须同时成立或同时不成立）
	user := e.seedUser(t, uniq("mig_u"))
	conv := e.seedAgentConversation(t, user)
	var rawIDs []uuid.UUID
	defer func() {
		// 清理本测试写入的原始任务，避免 waiting_* / running 行污染后续测试的全局扫描（如 ExpiredWaitingTaskIDs / OrphanTaskIDs）。
		if len(rawIDs) > 0 {
			e.exec(t, `DELETE FROM platform.agent_task WHERE id = ANY($1::uuid[])`, rawIDs)
		}
	}()
	rawTask := func(ctx context.Context, tx pgx.Tx, id, session uuid.UUID, state, origin, source string, waiting any) error {
		rawIDs = append(rawIDs, id)
		_, err := tx.Exec(ctx, `INSERT INTO platform.agent_task
(id, conversation_id, user_id, goal, origin, source, allowed_caps, budget, state, waiting_for, session_id, created_at, updated_at)
VALUES ($1, $2, $3, '迁移测试', $4, $5::jsonb, '[]'::jsonb, '{}'::jsonb, $6, $7::jsonb, $8, now(), now())`,
			id, conv, user, origin, source, state, waiting, session)
		return err
	}
	waitingJSON := `{"type":"user","id":"q-1","expiresAt":"2026-12-14T11:00:00.000000000Z"}`
	err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return rawTask(ctx, tx, uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), "waiting_user", "user_directive", `["console_input"]`, nil)
	})
	wantPgErr(t, err, "23514", "ck_task_waiting")
	err = e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return rawTask(ctx, tx, uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), "running", "user_directive", `["console_input"]`, waitingJSON)
	})
	wantPgErr(t, err, "23514", "ck_task_waiting")
	if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return rawTask(ctx, tx, uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), "waiting_user", "user_directive", `["console_input"]`, waitingJSON)
	}); err != nil {
		t.Fatalf("合法 waiting_user + waiting_for 应可写入: %v", err)
	}

	// 6) ck_task_origin_source：user_directive 只允许单元素 source；autonomous 可多来源
	err = e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return rawTask(ctx, tx, uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), "queued", "user_directive", `["console_input","im_message"]`, nil)
	})
	wantPgErr(t, err, "23514", "ck_task_origin_source")
	if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return rawTask(ctx, tx, uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), "queued", "autonomous", `["console_input","im_message"]`, nil)
	}); err != nil {
		t.Fatalf("autonomous 多来源应可写入: %v", err)
	}
	// 新增 DB 兜底：未登记来源、空 source、非数组、user_directive + 单非 console_input 均被拒绝
	for _, tc := range []struct {
		name, origin, source, constraint string
	}{
		{"未登记来源", "autonomous", `["web_chat"]`, "ck_task_source_enum"},
		{"空来源", "autonomous", `[]`, "ck_task_source_array"},
		{"非数组来源", "autonomous", `"console_input"`, "ck_task_source_array"},
		{"user_directive 非 console_input", "user_directive", `["page_context"]`, "ck_task_origin_source"},
	} {
		err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return rawTask(ctx, tx, uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), "queued", tc.origin, tc.source, nil)
		})
		if err == nil {
			t.Fatalf("%s 应被 DB 约束拒绝", tc.name)
		}
		pe := agentPgErr(t, err)
		if pe.Code != "23514" || pe.ConstraintName != tc.constraint {
			t.Fatalf("%s: SQLSTATE=%s constraint=%s，want 23514/%s", tc.name, pe.Code, pe.ConstraintName, tc.constraint)
		}
	}

	// 7) ux_task_session_executing（ADR-201）：同会话至多一个「执行中」任务（running 且持有租约）；
	//    queued、等待恢复（running 无租约）、waiting_*、blocked 都可与之并存。
	session := uuid.Must(uuid.NewV7())
	execTask := func(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
		if err := rawTask(ctx, tx, id, session, "running", "user_directive", `["console_input"]`, nil); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET lease_until = now() + interval '1 minute', heartbeat_at = now() WHERE id = $1`, id)
		return err
	}
	if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error { return execTask(ctx, tx, uuid.Must(uuid.NewV7())) }); err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{"queued", "running", "waiting_user", "waiting_approval", "waiting_external", "blocked"} {
		waiting := any(nil)
		if strings.HasPrefix(st, "waiting_") {
			waiting = waitingJSON
		}
		if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return rawTask(ctx, tx, uuid.Must(uuid.NewV7()), session, st, "user_directive", `["console_input"]`, waiting)
		}); err != nil {
			t.Fatalf("%s 任务应可与执行中任务同会话并存: %v", st, err)
		}
	}
	err = e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error { return execTask(ctx, tx, uuid.Must(uuid.NewV7())) })
	wantPgErr(t, err, "23505", "ux_task_session_executing")

	// 8) ck_blackboard_entry_size：单条目 ≤ 64KB
	bbTask := uuid.Must(uuid.NewV7())
	if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return rawTask(ctx, tx, bbTask, uuid.Must(uuid.NewV7()), "queued", "user_directive", `["console_input"]`, nil)
	}); err != nil {
		t.Fatal(err)
	}
	err = e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.agent_blackboard (id, user_id, task_id, key, kind, value, version, created_at)
VALUES ($1, $2, $3, 'big', 'note', to_jsonb(repeat('a', 70000)), 1, now())`, uuid.Must(uuid.NewV7()), user, bbTask)
		return err
	})
	wantPgErr(t, err, "23514", "ck_blackboard_entry_size")
	if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.agent_blackboard (id, user_id, task_id, key, kind, value, version, created_at)
VALUES ($1, $2, $3, 'ok', 'note', '{"ok":true}'::jsonb, 1, now())`, uuid.Must(uuid.NewV7()), user, bbTask)
		return err
	}); err != nil {
		t.Fatalf("小条目应可写入: %v", err)
	}

	// 9) 0015 对 assistant_conversation 的 kind CHECK：personal 必须无 app，app 必须有 app
	err = e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, 'crm', $2, 't', 0, now(), now(), 'personal')`, uuid.Must(uuid.NewV7()), user)
		return err
	})
	wantPgErr(t, err, "23514", "ck_assistant_conversation_kind")
	err = e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, NULL, $2, 't', 0, now(), now(), 'app')`, uuid.Must(uuid.NewV7()), user)
		return err
	})
	wantPgErr(t, err, "23514", "ck_assistant_conversation_kind")
	// 既有格式（省略 kind，默认 app 且 app 非空）保持可用
	if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at)
VALUES ($1, 'crm', $2, 't', 0, now(), now())`, uuid.Must(uuid.NewV7()), user)
		return err
	}); err != nil {
		t.Fatalf("省略 kind 的旧格式会话应仍可写入: %v", err)
	}

	// 10) 删除任务级联清理回合、事件、检查点、黑板（黑板 created_by_task_id 指向自身也随级联删除）
	cascadeID := uuid.Must(uuid.NewV7())
	if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := rawTask(ctx, tx, cascadeID, uuid.Must(uuid.NewV7()), "queued", "user_directive", `["console_input"]`, nil); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.agent_turn_record (id, task_id, seq, state, request, started_at)
VALUES ($1, $2, 1, 'done', '{}'::jsonb, now())`, uuid.Must(uuid.NewV7()), cascadeID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.agent_task_event (task_id, seq, at, type, payload) VALUES ($1, 1, now(), 'note', '{}'::jsonb)`, cascadeID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.agent_checkpoint (id, task_id, turn_seq, messages, created_at) VALUES ($1, $2, 1, '[]'::jsonb, now())`, uuid.Must(uuid.NewV7()), cascadeID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.agent_blackboard (id, user_id, task_id, key, kind, value, version, created_by_task_id, created_at)
VALUES ($1, $2, $3, 'k', 'note', '{}'::jsonb, 1, $3, now())`, uuid.Must(uuid.NewV7()), user, cascadeID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM platform.agent_task WHERE id = $1`, cascadeID)
		return err
	}); err != nil {
		t.Fatalf("删除任务应可级联清理子表（created_by_task_id 指向自身）: %v", err)
	}
	for _, tb := range []string{"agent_turn_record", "agent_task_event", "agent_checkpoint", "agent_blackboard"} {
		if n := e.count(t, `SELECT count(*) FROM platform.`+tb+` WHERE task_id = $1`, cascadeID); n != 0 {
			t.Errorf("删除任务后 %s 仍有 %d 行", tb, n)
		}
	}

	// 11) 子任务把结论写进主任务黑板（created_by_task_id 指向子任务）：删除子任务不被外键挡住，引用置空（迁移 0068）
	parentID, childID, entryID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, id := range []uuid.UUID{parentID, childID} {
			if err := rawTask(ctx, tx, id, uuid.Must(uuid.NewV7()), "queued", "user_directive", `["console_input"]`, nil); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.agent_blackboard (id, user_id, task_id, key, kind, value, version, created_by_task_id, created_at)
VALUES ($1, $2, $3, 'subtask:x', 'subtask_result', '{}'::jsonb, 1, $4, now())`, entryID, user, parentID, childID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM platform.agent_task WHERE id = $1`, childID)
		return err
	}); err != nil {
		t.Fatalf("删除写过他人黑板的子任务应成功: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_blackboard WHERE id = $1 AND created_by_task_id IS NULL`, entryID); n != 1 {
		t.Errorf("黑板条目应保留且 created_by_task_id 置空，得到 %d 行", n)
	}
}

// ---- 创建、读取与输入校验 ----

func TestAgentTaskCreateGetAndValidation(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	u := e.seedUser(t, uniq("agent_u"))
	other := e.seedUser(t, uniq("agent_o"))
	conv := e.seedAgentConversation(t, u)
	otherConv := e.seedAgentConversation(t, other)
	session := uuid.Must(uuid.NewV7())
	runtimeID := e.seedAgentRuntime(t, u, session)
	parent := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	directiveMsg := uuid.Must(uuid.NewV7())
	expires := fixed.Add(2 * time.Hour)

	// 1) 完整字段创建（console_input → user_directive）
	task, err := e.svc.CreateTask(ctx, CreateTaskInput{
		ConversationID: conv,
		ParentTaskID:   &parent.ID,
		UserID:         u,
		Goal:           "  整理上季度合同并发给法务  ",
		Source:         []string{SourceConsoleInput},
		DirectiveMsg:   &directiveMsg,
		AllowedCaps:    []string{"crm.contract.list", "crm.contract.get", "file.read"},
		ToolsVersion:   7,
		Budget:         json.RawMessage(`{"maxModelCalls":8,"maxTokens":50000,"maxWrites":5,"deadlineAt":"2026-12-14T12:00:00Z"}`),
		OutputSchema:   json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string"}}}`),
		SessionID:      session,
		UserRuntimeID:  &runtimeID,
		SnapshotNo:     func() *int64 { v := int64(42); return &v }(),
		Priority:       100,
		ExpiresAt:      &expires,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if task.ID == uuid.Nil || task.State != TaskQueued || task.Origin != TaskOriginUserDirective || task.EventSeq != 0 {
		t.Fatalf("新任务字段 = %+v", task)
	}
	if task.Goal != "整理上季度合同并发给法务" {
		t.Fatalf("goal 应去除首尾空白: %q", task.Goal)
	}
	if task.ConversationID != conv || task.UserID != u || task.SessionID != session || task.Priority != 100 || task.ToolsVersion != 7 {
		t.Fatalf("任务字段未保存: %+v", task)
	}
	if task.ParentTaskID == nil || *task.ParentTaskID != parent.ID {
		t.Fatalf("parentTaskID = %v", task.ParentTaskID)
	}
	if task.DirectiveMsg == nil || *task.DirectiveMsg != directiveMsg {
		t.Fatalf("directiveMsg = %v", task.DirectiveMsg)
	}
	if task.UserRuntimeID == nil || *task.UserRuntimeID != runtimeID {
		t.Fatalf("userRuntimeID = %v", task.UserRuntimeID)
	}
	if task.SnapshotNo == nil || *task.SnapshotNo != 42 {
		t.Fatalf("snapshotNo = %v", task.SnapshotNo)
	}
	if task.ExpiresAt == nil || !task.ExpiresAt.Equal(expires) {
		t.Fatalf("expiresAt = %v", task.ExpiresAt)
	}
	if !task.CreatedAt.Equal(fixed) || !task.UpdatedAt.Equal(fixed) {
		t.Fatalf("createdAt/updatedAt = %v/%v", task.CreatedAt, task.UpdatedAt)
	}
	if !slices.Equal(task.Source, []string{SourceConsoleInput}) || !slices.Equal(task.AllowedCaps, []string{"crm.contract.list", "crm.contract.get", "file.read"}) {
		t.Fatalf("source/allowedCaps = %v/%v", task.Source, task.AllowedCaps)
	}
	agentRawEqual(t, task.Budget, `{"maxModelCalls":8,"maxTokens":50000,"maxWrites":5,"deadlineAt":"2026-12-14T12:00:00Z"}`)
	agentRawEqual(t, task.OutputSchema, `{"type":"object","properties":{"summary":{"type":"string"}}}`)
	agentRawEqual(t, task.Used, `{}`)
	if task.WaitingFor != nil || task.Error != nil || task.Result != nil || task.Artifacts != nil {
		t.Fatalf("初始可空字段应为空: waiting=%v error=%v result=%s artifacts=%s", task.WaitingFor, task.Error, task.Result, task.Artifacts)
	}
	if task.HeartbeatAt != nil || task.LeaseUntil != nil {
		t.Fatal("新任务不应有 heartbeat/lease")
	}

	// 2) GetTask 读回一致
	got, err := e.svc.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != task.ID || got.Goal != task.Goal || got.State != TaskQueued || got.Origin != task.Origin {
		t.Fatalf("GetTask = %+v", got)
	}
	if _, err := e.svc.GetTask(ctx, uuid.Must(uuid.NewV7())); err == nil {
		t.Fatal("不存在的任务应返回 not_found")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}

	// 3) origin 由来源推导：粘贴 / 混合 → autonomous；重复 console_input 去重后仍是 user_directive
	autonomous := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) { in.Source = []string{SourceConsolePaste} })
	if autonomous.Origin != TaskOriginAutonomous {
		t.Fatalf("console_paste origin = %s", autonomous.Origin)
	}
	mixed := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) { in.Source = []string{SourceConsoleInput, SourceIMMessage} })
	if mixed.Origin != TaskOriginAutonomous || !slices.Equal(mixed.Source, []string{SourceConsoleInput, SourceIMMessage}) {
		t.Fatalf("混合来源 = %s / %v", mixed.Origin, mixed.Source)
	}
	dup := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) { in.Source = []string{SourceConsoleInput, SourceConsoleInput} })
	if dup.Origin != TaskOriginUserDirective || !slices.Equal(dup.Source, []string{SourceConsoleInput}) {
		t.Fatalf("重复 console_input = %s / %v", dup.Origin, dup.Source)
	}

	// 4) 输入校验
	bad := []struct {
		name string
		mut  func(*CreateTaskInput)
	}{
		{"空 goal", func(in *CreateTaskInput) { in.Goal = "   " }},
		{"空 source", func(in *CreateTaskInput) { in.Source = nil }},
		{"未知 source", func(in *CreateTaskInput) { in.Source = []string{"web_chat"} }},
		{"缺少会话", func(in *CreateTaskInput) { in.ConversationID = uuid.Nil }},
		{"会话不存在", func(in *CreateTaskInput) { in.ConversationID = uuid.Must(uuid.NewV7()) }},
		{"他人会话", func(in *CreateTaskInput) { in.ConversationID = otherConv }},
		{"缺少用户", func(in *CreateTaskInput) { in.UserID = uuid.Nil }},
		{"缺少 session", func(in *CreateTaskInput) { in.SessionID = uuid.Nil }},
		{"budget 不是对象", func(in *CreateTaskInput) { in.Budget = json.RawMessage(`[]`) }},
		{"budget 缺省", func(in *CreateTaskInput) { in.Budget = nil }},
		{"budget 负数", func(in *CreateTaskInput) { in.Budget = json.RawMessage(`{"maxModelCalls":-1}`) }},
		{"budget deadlineAt 非法", func(in *CreateTaskInput) { in.Budget = json.RawMessage(`{"deadlineAt":"明天"}`) }},
		{"allowedCaps 含空串", func(in *CreateTaskInput) { in.AllowedCaps = []string{"crm.customer.query", " "} }},
		{"outputSchema 非法 JSON", func(in *CreateTaskInput) { in.OutputSchema = json.RawMessage(`{bad`) }},
		{"运行时不存在", func(in *CreateTaskInput) { id := uuid.Must(uuid.NewV7()); in.UserRuntimeID = &id }},
		{"运行时与 session 不匹配", func(in *CreateTaskInput) {
			rt := e.seedAgentRuntime(t, u, uuid.Must(uuid.NewV7()))
			in.UserRuntimeID = &rt
		}},
		{"运行时属于他人", func(in *CreateTaskInput) {
			rt := e.seedAgentRuntime(t, other, in.SessionID)
			in.UserRuntimeID = &rt
		}},
		{"父任务不存在", func(in *CreateTaskInput) { id := uuid.Must(uuid.NewV7()); in.ParentTaskID = &id }},
		{"父任务属于他人", func(in *CreateTaskInput) {
			otherParent := e.createAgentTask(t, other, otherConv)
			in.ParentTaskID = &otherParent.ID
		}},
	}
	for _, tc := range bad {
		t.Run("校验/"+tc.name, func(t *testing.T) {
			in := CreateTaskInput{
				ConversationID: conv, UserID: u, Goal: "g", Source: []string{SourceConsoleInput},
				AllowedCaps: []string{}, Budget: json.RawMessage(`{}`), SessionID: uuid.Must(uuid.NewV7()),
			}
			tc.mut(&in)
			_, err := e.svc.CreateTask(ctx, in)
			if err == nil {
				t.Fatalf("%s 应失败", tc.name)
			}
			wantCode(t, err, contract.CodeValidationFailed)
		})
	}

	// 5) 无父任务 / 空 allowedCaps / 空 budget 对象的默认值
	simple := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) {
		in.Goal = "简单任务"
		in.AllowedCaps = nil
		in.Budget = json.RawMessage(`{}`)
		in.Priority = 0
	})
	if simple.AllowedCaps == nil || len(simple.AllowedCaps) != 0 {
		t.Fatalf("allowedCaps 默认应为空数组: %#v", simple.AllowedCaps)
	}
	if simple.ToolsVersion != 1 {
		t.Fatalf("toolsVersion 默认应为 1: %d", simple.ToolsVersion)
	}
	agentRawEqual(t, simple.Budget, `{}`)

	// 6) CreateTaskTx：在调用方事务内创建（与助手会话/消息同事务）
	var txTaskID uuid.UUID
	err = e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		tk, err := e.svc.CreateTaskTx(ctx, tx, CreateTaskInput{
			ConversationID: conv, UserID: u, Goal: "事务内创建", Source: []string{SourceScheduled},
			AllowedCaps: []string{}, Budget: json.RawMessage(`{"maxModelCalls":1}`), SessionID: uuid.Must(uuid.NewV7()),
		})
		if err != nil {
			return err
		}
		txTaskID = tk.ID
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	txTask, err := e.svc.GetTask(ctx, txTaskID)
	if err != nil {
		t.Fatalf("事务提交后应可读取: %v", err)
	}
	if txTask.Origin != TaskOriginAutonomous {
		t.Fatalf("scheduled origin = %s", txTask.Origin)
	}

	// 7) 活跃计数与「会话是否有非终态任务」（供 Assistant 的 3 并行上限与删除会话前检查复用）
	u2 := e.seedUser(t, uniq("agent_cnt"))
	conv2 := e.seedAgentConversation(t, u2)
	if n, err := e.svc.ActiveTaskCountByUser(ctx, u2); err != nil || n != 0 {
		t.Fatalf("初始活跃数 = %d, %v", n, err)
	}
	if has, err := e.svc.ConversationHasNonTerminalTask(ctx, conv2); err != nil || has {
		t.Fatalf("空会话不应有非终态任务: %v, %v", has, err)
	}
	t1 := e.createAgentTask(t, u2, conv2)
	t2 := e.createAgentTask(t, u2, conv2)
	if has, _ := e.svc.ConversationHasNonTerminalTask(ctx, conv2); !has {
		t.Fatal("queued 任务也应算非终态任务（删除会话前须检查）")
	}
	if n, _ := e.svc.ActiveTaskCountByUser(ctx, u2); n != 0 {
		t.Fatalf("queued 不占用并行名额，活跃数 = %d", n)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: t1.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: ptrTime(fixed.Add(5 * time.Minute))}); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.svc.ActiveTaskCountByUser(ctx, u2); n != 1 {
		t.Fatalf("running 活跃数 = %d", n)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: t1.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "q"}}); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.svc.ActiveTaskCountByUser(ctx, u2); n != 1 {
		t.Fatalf("waiting 活跃数 = %d", n)
	}
	if _, err := e.svc.CancelTask(ctx, t1.ID, &u2); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.svc.ActiveTaskCountByUser(ctx, u2); n != 0 {
		t.Fatalf("取消后活跃数 = %d", n)
	}
	if has, _ := e.svc.ConversationHasNonTerminalTask(ctx, conv2); !has {
		t.Fatal("仍有 queued 任务时，会话应有非终态任务")
	}
	if _, err := e.svc.CancelTask(ctx, t2.ID, &u2); err != nil {
		t.Fatal(err)
	}
	if has, _ := e.svc.ConversationHasNonTerminalTask(ctx, conv2); has {
		t.Fatal("全部终态后，会话不应再有非终态任务")
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

// ---- 事件序号原子递增 ----

func TestAgentTaskEventSeq(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("ev_u"))
	conv := e.seedAgentConversation(t, u)
	task := e.createAgentTask(t, u, conv)

	// 1) 顺序追加：event_seq 在任务行上递增，事件与递增同事务
	for i := 1; i <= 3; i++ {
		seq, err := e.svc.AppendTaskEvent(ctx, task.ID, "progress", map[string]any{"step": i})
		if err != nil {
			t.Fatalf("AppendTaskEvent: %v", err)
		}
		if seq != int64(i) {
			t.Fatalf("第 %d 次事件 seq = %d", i, seq)
		}
	}
	got, err := e.svc.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.EventSeq != 3 {
		t.Fatalf("eventSeq = %d", got.EventSeq)
	}
	evs, err := e.svc.ListTaskEvents(ctx, task.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 3 {
		t.Fatalf("事件数 = %d", len(evs))
	}
	for i, ev := range evs {
		if ev.TaskID != task.ID || ev.Seq != int64(i+1) || ev.Type != "progress" || ev.At.IsZero() {
			t.Fatalf("事件 %d = %+v", i, ev)
		}
		var p map[string]any
		if err := json.Unmarshal(ev.Payload, &p); err != nil || int(p["step"].(float64)) != i+1 {
			t.Fatalf("事件 %d 负载 = %s, %v", i, ev.Payload, err)
		}
	}
	// since=<seq> 增量读取与 limit
	evs, _ = e.svc.ListTaskEvents(ctx, task.ID, 1, 0)
	if len(evs) != 2 || evs[0].Seq != 2 || evs[1].Seq != 3 {
		t.Fatalf("since=1 事件 = %+v", evs)
	}
	evs, _ = e.svc.ListTaskEvents(ctx, task.ID, 0, 1)
	if len(evs) != 1 || evs[0].Seq != 1 {
		t.Fatalf("limit=1 事件 = %+v", evs)
	}
	if _, err := e.svc.ListTaskEvents(ctx, uuid.Must(uuid.NewV7()), 0, 0); err == nil {
		t.Fatal("不存在的任务应返回 not_found")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}
	// 空事件类型与非法负载
	if _, err := e.svc.AppendTaskEvent(ctx, task.ID, "  ", nil); err == nil {
		t.Fatal("空事件类型应报错")
	} else {
		wantCode(t, err, contract.CodeValidationFailed)
	}
	if _, err := e.svc.AppendTaskEvent(ctx, task.ID, "bad", json.RawMessage(`{bad`)); err == nil {
		t.Fatal("非法 JSON 负载应报错")
	} else {
		wantCode(t, err, contract.CodeValidationFailed)
	}
	// 不存在的任务
	if _, err := e.svc.AppendTaskEvent(ctx, uuid.Must(uuid.NewV7()), "x", nil); err == nil {
		t.Fatal("不存在的任务应返回 not_found")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}

	// 2) 事务回滚时事件与 event_seq 一起回滚
	rollbackErr := errors.New("模拟事务回滚")
	err = e.agentTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := e.svc.AppendTaskEventTx(ctx, tx, task.ID, "rolled_back", map[string]any{"x": 1}); err != nil {
			return err
		}
		return rollbackErr
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("回滚事务错误 = %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task_event WHERE task_id = $1`, task.ID); n != 3 {
		t.Fatalf("回滚后事件数 = %d，want 3", n)
	}
	got, _ = e.svc.GetTask(ctx, task.ID)
	if got.EventSeq != 3 {
		t.Fatalf("回滚后 event_seq = %d，want 3", got.EventSeq)
	}

	// 3) 并发追加：seq 连续且不重复（UPDATE ... RETURNING 行锁串行化）
	const n = 20
	g, gctx := run.WithContext(context.Background())
	seqCh := make(chan int64, n)
	for i := 0; i < n; i++ {
		g.Go("append-event", func(ctx context.Context) error {
			seq, err := e.svc.AppendTaskEvent(ctx, task.ID, "concurrent", map[string]any{"i": i})
			if err != nil {
				return err
			}
			seqCh <- seq
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatalf("并发追加事件: %v", err)
	}
	close(seqCh)
	var seqs []int64
	for s := range seqCh {
		seqs = append(seqs, s)
	}
	slices.Sort(seqs)
	for i, s := range seqs {
		if s != int64(4+i) {
			t.Fatalf("并发事件 seq = %v，期望连续 4..%d", seqs, 3+n)
		}
	}
	if total := e.count(t, `SELECT count(*) FROM platform.agent_task_event WHERE task_id = $1`, task.ID); total != 3+n {
		t.Fatalf("并发后事件总数 = %d", total)
	}
	got, _ = e.svc.GetTask(ctx, task.ID)
	if got.EventSeq != int64(3+n) {
		t.Fatalf("并发后 event_seq = %d", got.EventSeq)
	}
	_ = gctx
}

// ---- 状态迁移、waiting_for 与同会话唯一活跃任务 ----

func TestAgentTaskTransitions(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	u := e.seedUser(t, uniq("tr_u"))
	conv := e.seedAgentConversation(t, u)
	actor := u

	// 1) 合法路径：queued → running → waiting_user → running → waiting_approval → blocked(timeout)
	//    → running(continue) → waiting_external → blocked(timeout) → running → done
	t1 := e.createAgentTask(t, u, conv)
	lease := now.Add(5 * time.Minute)
	tr, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: t1.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease, Actor: &actor,
	})
	if err != nil {
		t.Fatalf("queued→running: %v", err)
	}
	if tr.State != TaskRunning || tr.LeaseUntil == nil || !tr.LeaseUntil.Equal(lease) || tr.HeartbeatAt == nil || !tr.HeartbeatAt.Equal(now) {
		t.Fatalf("claim 后任务 = %+v", tr)
	}
	evs, _ := e.svc.ListTaskEvents(ctx, t1.ID, 0, 0)
	if len(evs) != 1 || evs[0].Type != TaskEventStateChange || evs[0].Seq != 1 {
		t.Fatalf("claim 事件 = %+v", evs)
	}
	p := mustEventPayload(t, evs[0])
	if p["from"] != "queued" || p["to"] != "running" || p["trigger"] != "claim" || p["actor"] != actor.String() {
		t.Fatalf("claim 事件负载 = %v", p)
	}

	// running → waiting_user：默认 TTL 8 小时（ADR-244）
	t2, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: t1.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "ask-1"},
	})
	if err != nil {
		t.Fatalf("running→waiting_user: %v", err)
	}
	if t2.State != TaskWaitingUser || t2.WaitingFor == nil || t2.WaitingFor.Type != WaitingUser || t2.WaitingFor.ID != "ask-1" {
		t.Fatalf("waiting_user 任务 = %+v", t2)
	}
	if !t2.WaitingFor.ExpiresAt.Equal(now.Add(8 * time.Hour)) {
		t.Fatalf("waiting_user expiresAt = %v", t2.WaitingFor.ExpiresAt)
	}
	if t2.LeaseUntil != nil || t2.HeartbeatAt != nil {
		t.Fatalf("进入 waiting 应释放租约与心跳: lease=%v heartbeat=%v", t2.LeaseUntil, t2.HeartbeatAt)
	}
	// 落库格式固定宽度（ix_task_waiting_expiry 文本比较依赖）
	rawWait := e.agentStrings(t, `SELECT coalesce(waiting_for->>'expiresAt','') FROM platform.agent_task WHERE id = $1`, t1.ID)
	if !slices.Equal(rawWait, []string{"2026-12-14T18:00:00.000000000Z"}) {
		t.Fatalf("waiting_for.expiresAt 落库 = %v", rawWait)
	}

	// waiting_user → running：清除 waiting_for
	t3, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: t1.ID, To: TaskRunning, Trigger: TriggerWaitResolved})
	if err != nil {
		t.Fatalf("waiting_user→running: %v", err)
	}
	if t3.State != TaskRunning || t3.WaitingFor != nil || t3.HeartbeatAt == nil || !t3.HeartbeatAt.Equal(now) {
		t.Fatalf("wait_resolved 后任务 = %+v", t3)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE id = $1 AND waiting_for IS NULL`, t1.ID); n != 1 {
		t.Fatal("离开 waiting_user 后 waiting_for 应清空")
	}

	// running → waiting_approval：TTL 24 小时
	t4, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: t1.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval, Waiting: &WaitingFor{Type: WaitingApproval, ID: "conf-1"},
	})
	if err != nil {
		t.Fatalf("running→waiting_approval: %v", err)
	}
	if t4.WaitingFor == nil || !t4.WaitingFor.ExpiresAt.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("waiting_approval = %+v", t4.WaitingFor)
	}

	// waiting_approval → blocked（TTL 到期）：error.reason = timeout，默认业务文案，waiting_for 清空
	t5, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: t1.ID, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: ReasonTimeout},
	})
	if err != nil {
		t.Fatalf("waiting_approval→blocked: %v", err)
	}
	if t5.State != TaskBlocked || t5.WaitingFor != nil || t5.Error == nil || t5.Error.Reason != ReasonTimeout || t5.Error.Message != "等待超时" {
		t.Fatalf("timeout blocked = %+v error=%+v", t5, t5.Error)
	}
	evs, _ = e.svc.ListTaskEvents(ctx, t1.ID, 0, 0)
	if len(evs) != 5 {
		t.Fatalf("事件数 = %d，want 5（claim / ask_user / wait_resolved / need_approval / timeout）", len(evs))
	}
	last := mustEventPayload(t, evs[4])
	if last["from"] != "waiting_approval" || last["to"] != "blocked" || last["trigger"] != "timeout" || last["reason"] != "timeout" {
		t.Fatalf("timeout 事件负载 = %v", last)
	}
	if em, _ := last["error"].(map[string]any); em == nil || em["reason"] != "timeout" || em["message"] != "等待超时" {
		t.Fatalf("timeout 事件 error = %v", last["error"])
	}

	// blocked → running（用户点继续；清 error、清租约、心跳刷新为当前时刻）
	t6, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: t1.ID, To: TaskRunning, Trigger: TriggerContinue, Actor: &actor})
	if err != nil {
		t.Fatalf("blocked→running: %v", err)
	}
	if t6.State != TaskRunning || t6.Error != nil || t6.LeaseUntil != nil || t6.HeartbeatAt == nil || !t6.HeartbeatAt.Equal(now) {
		t.Fatalf("continue 后任务 = %+v", t6)
	}

	// running → waiting_external：可覆盖 TTL（5 分钟）
	t7, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: t1.ID, To: TaskWaitingExternal, Trigger: TriggerWaitExternal,
		Waiting: &WaitingFor{Type: WaitingExternal, ID: "exec-1", TTL: 5 * time.Minute},
	})
	if err != nil {
		t.Fatalf("running→waiting_external: %v", err)
	}
	if t7.WaitingFor == nil || !t7.WaitingFor.ExpiresAt.Equal(now.Add(5*time.Minute)) {
		t.Fatalf("waiting_external = %+v", t7.WaitingFor)
	}
	// waiting_external → blocked（runtime_reset）
	t8, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: t1.ID, To: TaskBlocked, Trigger: TriggerRuntimeReset, Err: &TaskError{Reason: ReasonRuntimeReset},
	})
	if err != nil {
		t.Fatalf("waiting_external→blocked(runtime_reset): %v", err)
	}
	if t8.Error == nil || t8.Error.Reason != ReasonRuntimeReset || t8.Error.Message != "运行环境已重置，请确认后继续" {
		t.Fatalf("runtime_reset 错误 = %+v", t8.Error)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: t1.ID, To: TaskRunning, Trigger: TriggerContinue}); err != nil {
		t.Fatal(err)
	}
	// running → done：写入 result 与 artifacts
	artifacts := json.RawMessage(`[{"kind":"file","name":"contracts.xlsx","bytes":2048,"sha256":"abc"}]`)
	t9, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: t1.ID, To: TaskDone, Trigger: TriggerComplete,
		Result: json.RawMessage(`{"summary":"已整理 12 份合同"}`), Artifacts: artifacts,
	})
	if err != nil {
		t.Fatalf("running→done: %v", err)
	}
	if t9.State != TaskDone || t9.Error != nil || t9.LeaseUntil != nil || t9.HeartbeatAt != nil {
		t.Fatalf("done 任务 = %+v", t9)
	}
	agentRawEqual(t, t9.Result, `{"summary":"已整理 12 份合同"}`)
	agentRawEqual(t, t9.Artifacts, string(artifacts))
	// 终态不可逆：done 上的任何操作返回 conflict，且不产生事件
	evsDone, _ := e.svc.ListTaskEvents(ctx, t1.ID, 0, 0)
	before := len(evsDone)
	for _, to := range []TaskState{TaskCancelled, TaskRunning, TaskQueued, TaskDone, TaskFailed} {
		_, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: t1.ID, To: to})
		wantCode(t, err, contract.CodeConflict)
	}
	evsAfter, _ := e.svc.ListTaskEvents(ctx, t1.ID, 0, 0)
	if len(evsAfter) != before {
		t.Fatalf("非法迁移不应写事件: %d → %d", before, len(evsAfter))
	}
	if cur, _ := e.svc.GetTask(ctx, t1.ID); cur.State != TaskDone {
		t.Fatalf("非法迁移后状态被改动: %s", cur.State)
	}

	// 2) failed 路径：预算耗尽 → failed；error 写原因；终态不可逆
	tf := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tf.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	tfFailed, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: tf.ID, To: TaskFailed, Trigger: TriggerFail, Err: &TaskError{Reason: ReasonBudgetExhausted},
	})
	if err != nil {
		t.Fatalf("running→failed: %v", err)
	}
	if tfFailed.Error == nil || tfFailed.Error.Reason != ReasonBudgetExhausted || tfFailed.Error.Message != "已达到单次任务的上限" {
		t.Fatalf("failed error = %+v", tfFailed.Error)
	}
	_, err = e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tf.ID, To: TaskCancelled, Trigger: TriggerCancel})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tf.ID, To: TaskRunning, Trigger: TriggerContinue})
	wantCode(t, err, contract.CodeConflict)

	// 3) cancelled 路径：queued → cancelled；终态不可逆
	tc := e.createAgentTask(t, u, conv)
	tcCancelled, err := e.svc.CancelTask(ctx, tc.ID, &actor)
	if err != nil {
		t.Fatalf("取消 queued 任务: %v", err)
	}
	if tcCancelled.State != TaskCancelled {
		t.Fatalf("取消后状态 = %s", tcCancelled.State)
	}
	_, err = e.svc.CancelTask(ctx, tc.ID, &actor)
	wantCode(t, err, contract.CodeConflict)
	_, err = e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tc.ID, To: TaskRunning, Trigger: TriggerContinue})
	wantCode(t, err, contract.CodeConflict)

	// 4) 非法迁移与约束违反（domain 层与纯状态机一致；状态不变）
	ti := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: ti.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	invalid := []struct {
		name string
		in   TransitionTaskInput
		code contract.Code
	}{
		{"running→queued", TransitionTaskInput{TaskID: ti.ID, To: TaskQueued}, contract.CodeConflict},
		{"running→waiting_user 缺 waiting_for", TransitionTaskInput{TaskID: ti.ID, To: TaskWaitingUser, Trigger: TriggerAskUser}, contract.CodeConflict},
		{"running→waiting_approval 错配等待类型", TransitionTaskInput{TaskID: ti.ID, To: TaskWaitingApproval, Waiting: &WaitingFor{Type: WaitingUser, ID: "q"}}, contract.CodeConflict},
		{"running→blocked 缺 error", TransitionTaskInput{TaskID: ti.ID, To: TaskBlocked, Trigger: TriggerStalled}, contract.CodeConflict},
		{"running→blocked 原因与 trigger 不符", TransitionTaskInput{TaskID: ti.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonTimeout}}, contract.CodeConflict},
		{"trigger 与迁移不符", TransitionTaskInput{TaskID: ti.ID, To: TaskDone, Trigger: TriggerFail}, contract.CodeConflict},
		{"waiting_for 已过期", TransitionTaskInput{TaskID: ti.ID, To: TaskWaitingUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "q", ExpiresAt: now.Add(-time.Second)}}, contract.CodeValidationFailed},
		{"waiting_for TTL 超上限", TransitionTaskInput{TaskID: ti.ID, To: TaskWaitingExternal, Waiting: &WaitingFor{Type: WaitingExternal, ID: "e", ExpiresAt: now.Add(25 * time.Hour)}}, contract.CodeValidationFailed},
		{"waiting_for 同时给 expiresAt 与 ttl", TransitionTaskInput{TaskID: ti.ID, To: TaskWaitingExternal, Waiting: &WaitingFor{Type: WaitingExternal, ID: "e", ExpiresAt: now.Add(time.Minute), TTL: time.Minute}}, contract.CodeValidationFailed},
		{"done 之外的 result", TransitionTaskInput{TaskID: ti.ID, To: TaskCancelled, Trigger: TriggerCancel, Result: json.RawMessage(`{}`)}, contract.CodeValidationFailed},
		{"done 的 artifacts 不是数组", TransitionTaskInput{TaskID: ti.ID, To: TaskDone, Artifacts: json.RawMessage(`{}`)}, contract.CodeValidationFailed},
		{"done 的 result 非法 JSON", TransitionTaskInput{TaskID: ti.ID, To: TaskDone, Result: json.RawMessage(`{bad`)}, contract.CodeValidationFailed},
	}
	for _, tc := range invalid {
		t.Run("非法/"+tc.name, func(t *testing.T) {
			_, err := e.svc.TransitionTask(ctx, tc.in)
			wantCode(t, err, tc.code)
			cur, _ := e.svc.GetTask(ctx, ti.ID)
			if cur.State != TaskRunning || cur.WaitingFor != nil || cur.Error != nil {
				t.Fatalf("非法迁移后任务被改动: %+v", cur)
			}
		})
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: uuid.Must(uuid.NewV7()), To: TaskRunning}); err == nil {
		t.Fatal("不存在的任务应返回 not_found")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}

	// 5) 从 waiting 状态取消：waiting_for 一并清空
	tc2 := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tc2.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tc2.ID, To: TaskWaitingExternal, Trigger: TriggerWaitExternal, Waiting: &WaitingFor{Type: WaitingExternal, ID: "exec-2"}}); err != nil {
		t.Fatal(err)
	}
	cancelled, err := e.svc.CancelTask(ctx, tc2.ID, &actor)
	if err != nil {
		t.Fatalf("取消 waiting_external 任务: %v", err)
	}
	if cancelled.State != TaskCancelled || cancelled.WaitingFor != nil || cancelled.LeaseUntil != nil || cancelled.HeartbeatAt != nil {
		t.Fatalf("取消 waiting 后任务 = %+v", cancelled)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE id = $1 AND waiting_for IS NULL`, tc2.ID); n != 1 {
		t.Fatal("取消 waiting 任务后 waiting_for 应清空（ck_task_waiting）")
	}
}

// TestAgentTaskSessionActiveConstraint 验证 ux_task_session_executing（ADR-201）：同会话同时至多一个执行中任务
// （running 且持有租约）；第二个带租约取为 running 时返回 conflict 而不是内部错误；等待/阻塞的任务不占名额。
func TestAgentTaskSessionActiveConstraint(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	u := e.seedUser(t, uniq("sa_u"))
	conv := e.seedAgentConversation(t, u)
	session := uuid.Must(uuid.NewV7())
	mk := func() *Task {
		return e.createAgentTask(t, u, conv, func(in *CreateTaskInput) { in.SessionID = session })
	}
	lease := ptrTime(now.Add(time.Minute))

	a, b, c := mk(), mk(), mk() // 同会话多个 queued 可排队
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: a.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: lease}); err != nil {
		t.Fatalf("a 取为 running: %v", err)
	}
	// 同会话第二个执行中任务：被唯一索引拒绝 → conflict，b 保持 queued
	_, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: b.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: lease})
	wantCode(t, err, contract.CodeConflict)
	if cur, _ := e.svc.GetTask(ctx, b.ID); cur.State != TaskQueued {
		t.Fatalf("冲突后 b 应保持 queued，得到 %s", cur.State)
	}
	// a 进入等待：不再占用会话名额，b 可执行
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: a.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "q"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: b.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: lease}); err != nil {
		t.Fatalf("a 等待时 b 应可执行: %v", err)
	}
	// b 阻塞：同样不占名额，c 可执行
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: b.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: c.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: lease}); err != nil {
		t.Fatalf("b 阻塞时 c 应可执行: %v", err)
	}
	// a 收到回答回到 running（无租约，待领取）：允许
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: a.ID, To: TaskRunning, Trigger: TriggerWaitResolved}); err != nil {
		t.Fatalf("等待任务恢复为待领取 running 不应冲突: %v", err)
	}
	// 跨会话并行：不同 session 的执行中任务互不阻塞
	d := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: d.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: lease}); err != nil {
		t.Fatalf("跨会话应可并行: %v", err)
	}
}

// TestAgentTaskWaitingExpiryScan 验证 waiting TTL 到期扫描（ix_task_waiting_expiry，按固定宽度 expiresAt 文本比较）。
func TestAgentTaskWaitingExpiryScan(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	u := e.seedUser(t, uniq("we_u"))
	conv := e.seedAgentConversation(t, u)

	mkWaiter := func(w *WaitingFor) *Task {
		tk := e.createAgentTask(t, u, conv)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tk.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tk.ID, To: mustStateForWaiting(t, w.Type), Waiting: w}); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	tExternal := mkWaiter(&WaitingFor{Type: WaitingExternal, ID: "exec", TTL: 5 * time.Minute}) // 10:05
	tUser := mkWaiter(&WaitingFor{Type: WaitingUser, ID: "ask"})                                // 18:00（8 小时，ADR-244）
	tApproval := mkWaiter(&WaitingFor{Type: WaitingApproval, ID: "conf"})                       // 次日 10:00

	// 只关心本测试创建的任务（共享库中可能还有其它用例的 waiting 行）。
	mine := []uuid.UUID{tExternal.ID, tUser.ID, tApproval.ID}
	onlyMine := func(got []uuid.UUID) []uuid.UUID {
		out := []uuid.UUID{}
		for _, id := range got {
			if slices.Contains(mine, id) {
				out = append(out, id)
			}
		}
		return out
	}
	ids := func() []uuid.UUID {
		got, err := e.svc.ExpiredWaitingTaskIDs(ctx, 0)
		if err != nil {
			t.Fatalf("ExpiredWaitingTaskIDs: %v", err)
		}
		return onlyMine(got)
	}
	if got := ids(); len(got) != 0 {
		t.Fatalf("尚未到期不应返回: %v", got)
	}
	// 10:05 整：external 到期（到期时刻算到期）
	now = time.Date(2026, 12, 14, 10, 5, 0, 0, time.UTC)
	if got := ids(); !slices.Equal(got, []uuid.UUID{tExternal.ID}) {
		t.Fatalf("10:05 到期任务 = %v", got)
	}
	// 18:00 整：user 也到期；按 expiresAt 升序
	now = time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	if got := ids(); !slices.Equal(got, []uuid.UUID{tExternal.ID, tUser.ID}) {
		t.Fatalf("18:00 到期任务 = %v", got)
	}
	// limit 生效：18:00 时本测试最早的到期任务是 tExternal（10:05），全局最早也应是它
	if got, _ := e.svc.ExpiredWaitingTaskIDs(ctx, 1); len(got) != 1 || got[0] != tExternal.ID {
		t.Fatalf("limit=1 = %v", got)
	}
	// 到期转 blocked（error.reason = timeout）后不再出现在待扫描集合
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tExternal.ID, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: ReasonTimeout}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tUser.ID, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: ReasonTimeout}}); err != nil {
		t.Fatal(err)
	}
	if got := ids(); len(got) != 0 {
		t.Fatalf("转 blocked 后不应再返回: %v", got)
	}
	// 次日 10:00 整：approval 到期
	now = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if got := ids(); !slices.Equal(got, []uuid.UUID{tApproval.ID}) {
		t.Fatalf("次日 10:00 到期任务 = %v", got)
	}
}

func mustStateForWaiting(t *testing.T, typ WaitingType) TaskState {
	t.Helper()
	st, err := WaitingStateFor(typ)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// ---- 回合、检查点与恢复（20.3.4 检查点与恢复点、20.3.9） ----

func TestAgentTaskTurnsCheckpointsAndResume(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	u := e.seedUser(t, uniq("cp_u"))
	conv := e.seedAgentConversation(t, u)
	task := e.createAgentTask(t, u, conv)

	// 尚无检查点 / 回合
	if cp, err := e.svc.LatestCheckpoint(ctx, task.ID); err != nil || cp != nil {
		t.Fatalf("初始 LatestCheckpoint = %+v, %v", cp, err)
	}
	if cps, err := e.svc.ListCheckpoints(ctx, task.ID); err != nil || len(cps) != 0 {
		t.Fatalf("初始 ListCheckpoints = %+v, %v", cps, err)
	}
	if lt, err := e.svc.LatestTurn(ctx, task.ID); err != nil || lt != nil {
		t.Fatalf("初始 LatestTurn = %+v, %v", lt, err)
	}

	// 黑板写入一条，用于验证检查点自动快照
	if _, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{
		TaskID: task.ID, Key: "plan", Kind: "note", Value: json.RawMessage(`{"steps":["a","b"]}`),
	}); err != nil {
		t.Fatalf("AppendBlackboard: %v", err)
	}

	// 只有 running 任务可开始回合
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[]}`)}); err == nil {
		t.Fatal("queued 任务不应能开始回合")
	} else {
		wantCode(t, err, contract.CodeConflict)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: ptrTime(now.Add(5 * time.Minute))}); err != nil {
		t.Fatal(err)
	}
	// 请求校验
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID}); err == nil {
		t.Fatal("缺少 request 应报错")
	} else {
		wantCode(t, err, contract.CodeValidationFailed)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{bad`)}); err == nil {
		t.Fatal("非法 request 应报错")
	} else {
		wantCode(t, err, contract.CodeValidationFailed)
	}

	// 回合 1：BeginTurn → 记录工具调用 → CompleteTurn 并在同一事务写检查点
	req1 := json.RawMessage(`{"messages":[{"role":"user","content":"整理合同"}]}`)
	resp1 := json.RawMessage(`{"role":"assistant","content":"已完成查询","toolCalls":[{"id":"call-1"}]}`)
	readCall := TurnToolCall{ID: "call-1", CapabilityID: "crm.customer.query", Result: json.RawMessage(`{"rows":3}`)}
	turn1, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: req1})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	if turn1.Seq != 1 || turn1.State != TurnStreaming || !turn1.StartedAt.Equal(now) || turn1.EndedAt != nil || turn1.TaskID != task.ID || turn1.ID == uuid.Nil {
		t.Fatalf("回合 1 = %+v", turn1)
	}
	agentRawEqual(t, turn1.Request, string(req1))
	recorded, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{readCall})
	if err != nil {
		t.Fatalf("RecordTurnToolCalls: %v", err)
	}
	if recorded.State != TurnStreaming || len(recorded.ToolCalls) != 1 || recorded.ToolCalls[0].ID != "call-1" {
		t.Fatalf("记录工具调用后 = %+v", recorded)
	}
	agentRawEqual(t, recorded.ToolCalls[0].Result, `{"rows":3}`)
	// 回合未完成不能写检查点
	if _, err := e.svc.SaveCheckpoint(ctx, SaveCheckpointInput{TaskID: task.ID, TurnSeq: 1, Messages: json.RawMessage(`[]`)}); err == nil {
		t.Fatal("回合未完成不应能写检查点")
	} else {
		wantCode(t, err, contract.CodeConflict)
	}
	if cp, _ := e.svc.LatestCheckpoint(ctx, task.ID); cp != nil {
		t.Fatalf("完成前不应有检查点: %+v", cp)
	}
	cpMessages := json.RawMessage(`[{"role":"user","content":"整理合同"},{"role":"assistant","content":"已完成查询"}]`)
	done1, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{
		TaskID: task.ID, Seq: 1, Response: resp1, ToolCalls: []TurnToolCall{readCall},
		Usage: json.RawMessage(`{"inputTokens":10,"outputTokens":5}`), CheckpointMessages: cpMessages,
	})
	if err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	if done1.State != TurnDone || done1.EndedAt == nil || !done1.EndedAt.Equal(now) || done1.Seq != 1 {
		t.Fatalf("完成回合 1 = %+v", done1)
	}
	agentRawEqual(t, done1.Response, string(resp1))
	agentRawEqual(t, done1.ToolCalls[0].Result, `{"rows":3}`)
	agentRawEqual(t, done1.Usage, `{"inputTokens":10,"outputTokens":5}`)
	cp, err := e.svc.LatestCheckpoint(ctx, task.ID)
	if err != nil || cp == nil {
		t.Fatalf("CompleteTurn 应同事务写检查点: %+v, %v", cp, err)
	}
	if cp.TurnSeq != 1 || cp.TaskID != task.ID || !cp.CreatedAt.Equal(now) {
		t.Fatalf("检查点 = %+v", cp)
	}
	agentRawEqual(t, cp.Messages, string(cpMessages))
	// 检查点自动快照黑板投影
	if len(cp.Blackboard) == 0 {
		t.Fatal("检查点应自动快照黑板投影")
	}
	var snap []map[string]any
	if err := json.Unmarshal(cp.Blackboard, &snap); err != nil {
		t.Fatalf("检查点黑板快照 = %s: %v", cp.Blackboard, err)
	}
	if len(snap) != 1 || snap[0]["key"] != "plan" || snap[0]["kind"] != "note" || snap[0]["version"].(float64) != 1 {
		t.Fatalf("检查点黑板快照内容 = %v", snap)
	}
	if v, _ := snap[0]["value"].(map[string]any); v == nil || len(v["steps"].([]any)) != 2 {
		t.Fatalf("检查点黑板快照 value = %v", snap[0]["value"])
	}

	// 同一回合保存检查点幂等（更新原记录）
	cp2, err := e.svc.SaveCheckpoint(ctx, SaveCheckpointInput{TaskID: task.ID, TurnSeq: 1, Messages: json.RawMessage(`[{"role":"user","content":"hi2"}]`)})
	if err != nil {
		t.Fatalf("幂等保存检查点: %v", err)
	}
	if cp2.ID != cp.ID {
		t.Fatalf("同一回合幂等保存应复用检查点 ID: %s → %s", cp.ID, cp2.ID)
	}
	if cps, _ := e.svc.ListCheckpoints(ctx, task.ID); len(cps) != 1 {
		t.Fatalf("幂等保存后检查点数 = %d", len(cps))
	}
	cp, _ = e.svc.LatestCheckpoint(ctx, task.ID)
	agentRawEqual(t, cp.Messages, `[{"role":"user","content":"hi2"}]`)

	// 检查点校验：turnSeq、messages、blackboard、missing turn
	for _, tc := range []struct {
		name string
		in   SaveCheckpointInput
		code contract.Code
	}{
		{"turnSeq=0", SaveCheckpointInput{TaskID: task.ID, TurnSeq: 0, Messages: json.RawMessage(`[]`)}, contract.CodeValidationFailed},
		{"turnSeq 负数", SaveCheckpointInput{TaskID: task.ID, TurnSeq: -1, Messages: json.RawMessage(`[]`)}, contract.CodeValidationFailed},
		{"messages 缺省", SaveCheckpointInput{TaskID: task.ID, TurnSeq: 1}, contract.CodeValidationFailed},
		{"messages 非法 JSON", SaveCheckpointInput{TaskID: task.ID, TurnSeq: 1, Messages: json.RawMessage(`{bad`)}, contract.CodeValidationFailed},
		{"messages 为 null", SaveCheckpointInput{TaskID: task.ID, TurnSeq: 1, Messages: json.RawMessage(`null`)}, contract.CodeValidationFailed},
		{"blackboard 非法 JSON", SaveCheckpointInput{TaskID: task.ID, TurnSeq: 1, Messages: json.RawMessage(`[]`), Blackboard: json.RawMessage(`{bad`)}, contract.CodeValidationFailed},
		{"回合不存在", SaveCheckpointInput{TaskID: task.ID, TurnSeq: 99, Messages: json.RawMessage(`[]`)}, contract.CodeConflict},
	} {
		t.Run("检查点校验/"+tc.name, func(t *testing.T) {
			_, err := e.svc.SaveCheckpoint(ctx, tc.in)
			wantCode(t, err, tc.code)
		})
	}

	// 回合 2：先 BeginTurn，在 streaming 状态保存检查点 → conflict；完成后可保存
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SaveCheckpoint(ctx, SaveCheckpointInput{TaskID: task.ID, TurnSeq: 2, Messages: json.RawMessage(`[]`)}); err == nil {
		t.Fatal("streaming 回合不应能写检查点")
	} else {
		wantCode(t, err, contract.CodeConflict)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: task.ID, Seq: 2, Response: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SaveCheckpoint(ctx, SaveCheckpointInput{TaskID: task.ID, TurnSeq: 2, Messages: json.RawMessage(`[{"seq":2}]`)}); err != nil {
		t.Fatal(err)
	}
	// 回合 3、4、5（回合 4 显式指定黑板快照）
	for seq := 3; seq <= 5; seq++ {
		if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
			t.Fatalf("BeginTurn seq=%d: %v", seq, err)
		}
		if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: task.ID, Seq: seq, Response: json.RawMessage(`{}`)}); err != nil {
			t.Fatalf("CompleteTurn seq=%d: %v", seq, err)
		}
		in := SaveCheckpointInput{TaskID: task.ID, TurnSeq: seq, Messages: json.RawMessage(`[{"seq":` + string(rune('0'+seq)) + `}]`)}
		if seq == 4 {
			in.Blackboard = json.RawMessage(`{"frozen":true}`)
		}
		if _, err := e.svc.SaveCheckpoint(ctx, in); err != nil {
			t.Fatalf("SaveCheckpoint seq=%d: %v", seq, err)
		}
	}
	// 检查点只保留最近 3 个（环形覆盖）：3、4、5
	cps, err := e.svc.ListCheckpoints(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var cpsSeqs []int
	for _, c := range cps {
		cpsSeqs = append(cpsSeqs, c.TurnSeq)
	}
	if !slices.Equal(cpsSeqs, []int{3, 4, 5}) {
		t.Fatalf("检查点保留 = %v，want [3 4 5]", cpsSeqs)
	}
	agentRawEqual(t, cps[1].Blackboard, `{"frozen":true}`)
	latest, _ := e.svc.LatestCheckpoint(ctx, task.ID)
	if latest == nil || latest.TurnSeq != 5 {
		t.Fatalf("最新检查点 = %+v", latest)
	}
	// 回合列表与最新回合
	turns, err := e.svc.ListTurns(ctx, task.ID)
	if err != nil || len(turns) != 5 {
		t.Fatalf("ListTurns = %d, %v", len(turns), err)
	}
	for i, tr := range turns {
		if tr.Seq != i+1 || tr.State != TurnDone {
			t.Fatalf("回合 %d = seq %d state %s", i, tr.Seq, tr.State)
		}
	}
	if lt, _ := e.svc.LatestTurn(ctx, task.ID); lt == nil || lt.Seq != 5 {
		t.Fatalf("LatestTurn = %+v", lt)
	}
	// 已完成的回合不能再次完成/失败，已失败/完成回合不能记录工具调用
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: task.ID, Seq: 5, Response: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("已完成回合不应能再次完成")
	} else {
		wantCode(t, err, contract.CodeConflict)
	}
	if _, err := e.svc.FailTurn(ctx, FailTurnInput{TaskID: task.ID, Seq: 5}); err == nil {
		t.Fatal("已完成回合不应能标记失败")
	} else {
		wantCode(t, err, contract.CodeConflict)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 5, []TurnToolCall{readCall}); err == nil {
		t.Fatal("已完成回合不应能修改工具调用")
	} else {
		wantCode(t, err, contract.CodeConflict)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: task.ID, Seq: 99}); err == nil {
		t.Fatal("不存在的回合应返回 not_found")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}
	if _, err := e.svc.FailTurn(ctx, FailTurnInput{TaskID: task.ID, Seq: 99}); err == nil {
		t.Fatal("不存在的回合应返回 not_found")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 99, nil); err == nil {
		t.Fatal("不存在的回合应返回 not_found")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}

	// 阻塞任务：running → waiting_user → blocked(timeout)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "ask"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: ReasonTimeout}}); err != nil {
		t.Fatal(err)
	}
	blocked, _ := e.svc.GetTask(ctx, task.ID)
	if blocked.State != TaskBlocked || blocked.Error == nil || blocked.Error.Reason != ReasonTimeout {
		t.Fatalf("阻塞任务 = %+v", blocked)
	}
	evsBefore, _ := e.svc.ListTaskEvents(ctx, task.ID, 0, 0)

	// blocked → 继续：从最新检查点（回合 5）之后继续，第 6 回合
	resume, err := e.svc.ResumeTask(ctx, task.ID, &u)
	if err != nil {
		t.Fatalf("ResumeTask: %v", err)
	}
	if resume.Task.State != TaskRunning || resume.Task.Error != nil || resume.Task.WaitingFor != nil || resume.Task.LeaseUntil != nil {
		t.Fatalf("继续后任务 = %+v", resume.Task)
	}
	if resume.Task.HeartbeatAt == nil || !resume.Task.HeartbeatAt.Equal(now) {
		t.Fatalf("继续后 heartbeat = %v", resume.Task.HeartbeatAt)
	}
	if resume.Plan.To != TaskRunning || resume.Plan.CheckpointTurnSeq != 5 || resume.Plan.ResumeFromTurn != 6 || resume.Plan.Restarted {
		t.Fatalf("恢复计划 = %+v", resume.Plan)
	}
	if resume.Checkpoint == nil || resume.Checkpoint.TurnSeq != 5 {
		t.Fatalf("恢复检查点 = %+v", resume.Checkpoint)
	}
	evsAfter, _ := e.svc.ListTaskEvents(ctx, task.ID, 0, 0)
	if len(evsAfter) != len(evsBefore)+1 {
		t.Fatalf("继续应写一条 state_change 事件: %d → %d", len(evsBefore), len(evsAfter))
	}
	lastEv := evsAfter[len(evsAfter)-1]
	if lastEv.Type != TaskEventStateChange {
		t.Fatalf("继续事件类型 = %s", lastEv.Type)
	}
	pl := mustEventPayload(t, lastEv)
	if pl["from"] != "blocked" || pl["to"] != "running" || pl["trigger"] != "continue" || pl["actor"] != u.String() {
		t.Fatalf("继续事件负载 = %v", pl)
	}
	if pl["checkpointTurnSeq"].(float64) != 5 || pl["resumeFromTurn"].(float64) != 6 || pl["restarted"] != nil {
		t.Fatalf("继续事件恢复点 = %v", pl)
	}
	// 继续后从第 6 回合开始
	if turn6, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil || turn6.Seq != 6 {
		t.Fatalf("继续后下一回合 = %+v, %v", turn6, err)
	}
	// 非 blocked 状态不可继续
	if _, err := e.svc.ResumeTask(ctx, task.ID, &u); err == nil {
		t.Fatal("running 任务不应能继续")
	} else {
		wantCode(t, err, contract.CodeConflict)
	}

	// 无检查点：blocked → queued 重头开始
	tNoCP := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tNoCP.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tNoCP.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.ResumeTask(ctx, tNoCP.ID, &u)
	if err != nil {
		t.Fatalf("无检查点继续: %v", err)
	}
	if res.Task.State != TaskQueued || res.Plan.To != TaskQueued || !res.Plan.Restarted || res.Plan.ResumeFromTurn != 1 || res.Plan.CheckpointTurnSeq != 0 || res.Checkpoint != nil {
		t.Fatalf("无检查点恢复 = %+v / %+v", res.Task, res.Plan)
	}
	if res.Task.Error != nil || res.Task.LeaseUntil != nil || res.Task.HeartbeatAt != nil {
		t.Fatalf("退回 queued 应清 error/lease/heartbeat: %+v", res.Task)
	}
	evsNoCP, _ := e.svc.ListTaskEvents(ctx, tNoCP.ID, 0, 0)
	pl = mustEventPayload(t, evsNoCP[len(evsNoCP)-1])
	if pl["from"] != "blocked" || pl["to"] != "queued" || pl["trigger"] != "continue" || pl["restarted"] != true || pl["checkpointTurnSeq"].(float64) != 0 || pl["resumeFromTurn"].(float64) != 1 {
		t.Fatalf("退回 queued 事件负载 = %v", pl)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tNoCP.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatalf("退回 queued 后应可重新领取: %v", err)
	}

	// 不能自动重做有副作用无结果的回合
	tSide := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tSide.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tSide.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, tSide.ID, 1, []TurnToolCall{{ID: "call-side", CapabilityID: "crm.customer.create", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tSide.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	evsSide, _ := e.svc.ListTaskEvents(ctx, tSide.ID, 0, 0)
	_, err = e.svc.ResumeTask(ctx, tSide.ID, &u)
	wantCode(t, err, contract.CodeConflict)
	curSide, _ := e.svc.GetTask(ctx, tSide.ID)
	if curSide.State != TaskBlocked || curSide.Error == nil || curSide.Error.Reason != ReasonStalled {
		t.Fatalf("拒绝继续后任务应保持 blocked/stalled: %+v", curSide)
	}
	if evs, _ := e.svc.ListTaskEvents(ctx, tSide.ID, 0, 0); len(evs) != len(evsSide) {
		t.Fatalf("拒绝继续不应写事件: %d → %d", len(evsSide), len(evs))
	}
	// 有检查点、后续回合有副作用无结果：同样拒绝
	tSide2 := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tSide2.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tSide2.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: tSide2.ID, Seq: 1, Response: json.RawMessage(`{}`), CheckpointMessages: json.RawMessage(`[{"turn":1}]`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tSide2.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, tSide2.ID, 2, []TurnToolCall{{ID: "call-side-2", CapabilityID: "mail.send", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tSide2.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.ResumeTask(ctx, tSide2.ID, &u)
	wantCode(t, err, contract.CodeConflict)

	// 终态不可继续
	if _, err := e.svc.CancelTask(ctx, tSide2.ID, &u); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.ResumeTask(ctx, tSide2.ID, &u)
	wantCode(t, err, contract.CodeConflict)

	// 回合失败路径：FailTurn；失败回合无副作用时允许从检查点重做（PlanResume）
	tFail := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tFail.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tFail.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	failed, err := e.svc.FailTurn(ctx, FailTurnInput{TaskID: tFail.ID, Seq: 1, Response: json.RawMessage(`{"error":"模型超时"}`)})
	if err != nil {
		t.Fatalf("FailTurn: %v", err)
	}
	if failed.State != TurnFailed || failed.EndedAt == nil || failed.Response == nil {
		t.Fatalf("失败回合 = %+v", failed)
	}
	// CompleteTurn 携带非法检查点 → 整事务回滚，回合保持 streaming
	tRollback := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tRollback.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tRollback.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: tRollback.ID, Seq: 1, Response: json.RawMessage(`{}`), CheckpointMessages: json.RawMessage(`{bad`)}); err == nil {
		t.Fatal("非法检查点消息应失败")
	} else {
		wantCode(t, err, contract.CodeValidationFailed)
	}
	if lt, _ := e.svc.LatestTurn(ctx, tRollback.ID); lt == nil || lt.State != TurnStreaming || lt.EndedAt != nil {
		t.Fatalf("检查点写入失败应回滚回合完成: %+v", lt)
	}
	if cp, _ := e.svc.LatestCheckpoint(ctx, tRollback.ID); cp != nil {
		t.Fatalf("回滚后不应有检查点: %+v", cp)
	}

	// CompleteTurn 的 ToolCalls 为 nil 时保留已记录的工具调用（完成回合不能丢掉副作用记录）：
	// 先 RecordTurnToolCalls 记录有副作用调用（结果未落库），再 CompleteTurn 不传 ToolCalls，记录仍在；
	// 之后 blocked → resume 必须因「有副作用无结果」被拒绝。
	tKeep := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tKeep.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tKeep.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, tKeep.ID, 1, []TurnToolCall{{ID: "call-keep", CapabilityID: "crm.customer.create", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: tKeep.ID, Seq: 1, Response: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("CompleteTurn 不带 ToolCalls: %v", err)
	}
	kept, _ := e.svc.LatestTurn(ctx, tKeep.ID)
	if kept == nil || len(kept.ToolCalls) != 1 || kept.ToolCalls[0].ID != "call-keep" || !kept.ToolCalls[0].SideEffect || kept.ToolCalls[0].HasResult() {
		t.Fatalf("CompleteTurn 丢弃了已记录的工具调用: %+v", kept)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tKeep.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.ResumeTask(ctx, tKeep.ID, &u)
	wantCode(t, err, contract.CodeConflict)

	// 并发 BeginTurn：同一任务同一时刻只允许一个未完成回合；其余请求 conflict，序号连续递增。
	tConcurrent := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tConcurrent.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	const nTurns = 8
	g, _ := run.WithContext(context.Background())
	type beginResult struct {
		seq int
		err error
	}
	resCh := make(chan beginResult, nTurns)
	for i := 0; i < nTurns; i++ {
		g.Go("begin-turn", func(ctx context.Context) error {
			tr, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tConcurrent.ID, Request: json.RawMessage(`{"messages":[]}`)})
			if err != nil {
				resCh <- beginResult{err: err}
				return nil
			}
			resCh <- beginResult{seq: tr.Seq}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatalf("并发 BeginTurn: %v", err)
	}
	close(resCh)
	var okCount, conflictCount int
	for r := range resCh {
		if r.err == nil {
			okCount++
			if r.seq != 1 {
				t.Fatalf("并发开始成功的回合 seq = %d，want 1", r.seq)
			}
			continue
		}
		var ce *contract.Error
		if !errors.As(r.err, &ce) || ce.Code != contract.CodeConflict {
			t.Fatalf("并发 BeginTurn 失败应为 conflict: %v", r.err)
		}
		conflictCount++
	}
	if okCount != 1 || conflictCount != nTurns-1 {
		t.Fatalf("并发 BeginTurn 成功 %d / conflict %d，want 1 / %d", okCount, conflictCount, nTurns-1)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: tConcurrent.ID, Seq: 1, Response: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("完成回合 1: %v", err)
	}
	tr2, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tConcurrent.ID, Request: json.RawMessage(`{"messages":[]}`)})
	if err != nil || tr2.Seq != 2 {
		t.Fatalf("完成回合 1 后开始下一回合 = %+v, %v", tr2, err)
	}
}

// ---- 黑板：只增、版本化读取、条目/任务大小上限 ----

func TestAgentTaskBlackboard(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("bb_u"))
	other := e.seedUser(t, uniq("bb_o"))
	conv := e.seedAgentConversation(t, u)
	otherConv := e.seedAgentConversation(t, other)
	task := e.createAgentTask(t, u, conv)
	child := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) { in.ParentTaskID = &task.ID })

	// 1) 追加 v1 / v2：只增不改，旧版本被新版本 superseded，user_id 取黑板所属任务的所有者
	v1, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{
		TaskID: task.ID, Key: "plan", Kind: "note", Value: json.RawMessage(`{"steps":[1,2]}`),
	})
	if err != nil {
		t.Fatalf("AppendBlackboard v1: %v", err)
	}
	if v1.Version != 1 || v1.Key != "plan" || v1.Kind != "note" || v1.UserID != u || v1.TaskID != task.ID || v1.SupersededBy != nil {
		t.Fatalf("黑板 v1 = %+v", v1)
	}
	if v1.CreatedByTaskID == nil || *v1.CreatedByTaskID != task.ID {
		t.Fatalf("createdByTaskID 默认应为任务自身: %v", v1.CreatedByTaskID)
	}
	v2, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{
		TaskID: task.ID, Key: "plan", Kind: "note", Value: json.RawMessage(`{"steps":[1,2,3]}`),
	})
	if err != nil {
		t.Fatalf("AppendBlackboard v2: %v", err)
	}
	if v2.Version != 2 || v2.ID == v1.ID {
		t.Fatalf("黑板 v2 = %+v", v2)
	}
	// 旧版本内容不变，只把 superseded_by 指向新版本
	old, err := e.svc.ReadBlackboard(ctx, task.ID, "plan", 1)
	if err != nil {
		t.Fatalf("ReadBlackboard v1: %v", err)
	}
	if old.Version != 1 || old.SupersededBy == nil || *old.SupersededBy != v2.ID {
		t.Fatalf("旧版本 superseded_by = %+v", old)
	}
	agentRawEqual(t, old.Value, `{"steps":[1,2]}`)

	// 2) 其他 key 与子任务写入（created_by_task_id 可为写入方任务）
	decision, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{
		TaskID: task.ID, Key: "decision", Kind: "text", Value: json.RawMessage(`"批准"`),
	})
	if err != nil || decision.Version != 1 {
		t.Fatalf("decision = %+v, %v", decision, err)
	}
	sub, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{
		TaskID: task.ID, Key: "sub", Kind: "note", Value: json.RawMessage(`{"by":"child"}`), CreatedByTaskID: &child.ID,
	})
	if err != nil {
		t.Fatalf("子任务写黑板: %v", err)
	}
	if sub.CreatedByTaskID == nil || *sub.CreatedByTaskID != child.ID || sub.UserID != u {
		t.Fatalf("子任务写入 = %+v", sub)
	}

	// 3) 版本化读取：version=0 取最新；显式版本；不存在报 not_found
	latest, err := e.svc.ReadBlackboard(ctx, task.ID, "plan", 0)
	if err != nil || latest.Version != 2 {
		t.Fatalf("最新版本 = %+v, %v", latest, err)
	}
	agentRawEqual(t, latest.Value, `{"steps":[1,2,3]}`)
	if got, _ := e.svc.ReadBlackboard(ctx, task.ID, "plan", 2); got.ID != v2.ID {
		t.Fatalf("显式版本 2 = %+v", got)
	}
	if _, err := e.svc.ReadBlackboard(ctx, task.ID, "plan", 3); err == nil {
		t.Fatal("不存在的版本应报 not_found")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}
	if _, err := e.svc.ReadBlackboard(ctx, task.ID, "missing", 0); err == nil {
		t.Fatal("不存在的 key 应报 not_found")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}
	// 只读投影：每个 key 只返回最新版本，按 key 排序
	proj, err := e.svc.ListBlackboard(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, it := range proj {
		keys = append(keys, it.Key)
		if it.SupersededBy != nil {
			t.Fatalf("投影不应包含旧版本: %+v", it)
		}
	}
	if !slices.Equal(keys, []string{"decision", "plan", "sub"}) {
		t.Fatalf("黑板投影 keys = %v", keys)
	}
	for _, it := range proj {
		if it.Key == "plan" && it.Version != 2 {
			t.Fatalf("plan 投影版本 = %d", it.Version)
		}
	}
	// 历史：某 key 全部版本，按版本升序
	hist, err := e.svc.BlackboardHistory(ctx, task.ID, "plan")
	if err != nil || len(hist) != 2 || hist[0].Version != 1 || hist[1].Version != 2 {
		t.Fatalf("plan 历史 = %+v, %v", hist, err)
	}

	// 4) 校验与限制
	if _, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{TaskID: uuid.Must(uuid.NewV7()), Key: "k", Kind: "note", Value: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("不存在的任务应报 not_found")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}
	bad := []struct {
		name string
		in   BlackboardAppendInput
	}{
		{"空 key", BlackboardAppendInput{TaskID: task.ID, Key: "  ", Kind: "note", Value: json.RawMessage(`{}`)}},
		{"key 过长", BlackboardAppendInput{TaskID: task.ID, Key: strings.Repeat("k", 129), Kind: "note", Value: json.RawMessage(`{}`)}},
		{"空 kind", BlackboardAppendInput{TaskID: task.ID, Key: "k", Kind: "", Value: json.RawMessage(`{}`)}},
		{"kind 过长", BlackboardAppendInput{TaskID: task.ID, Key: "k", Kind: strings.Repeat("t", 65), Value: json.RawMessage(`{}`)}},
		{"缺少 value", BlackboardAppendInput{TaskID: task.ID, Key: "k", Kind: "note"}},
		{"value 非法 JSON", BlackboardAppendInput{TaskID: task.ID, Key: "k", Kind: "note", Value: json.RawMessage(`{bad`)}},
		{"createdByTaskId 不存在", BlackboardAppendInput{TaskID: task.ID, Key: "k", Kind: "note", Value: json.RawMessage(`{}`), CreatedByTaskID: func() *uuid.UUID { id := uuid.Must(uuid.NewV7()); return &id }()}},
		{"createdByTaskId 属于他人", BlackboardAppendInput{TaskID: task.ID, Key: "k", Kind: "note", Value: json.RawMessage(`{}`), CreatedByTaskID: func() *uuid.UUID { id := e.createAgentTask(t, other, otherConv).ID; return &id }()}},
	}
	for _, tc := range bad {
		t.Run("黑板校验/"+tc.name, func(t *testing.T) {
			_, err := e.svc.AppendBlackboard(ctx, tc.in)
			wantCode(t, err, contract.CodeValidationFailed)
		})
	}

	// 条目上限 64KB：JSON 字符串 65534 字符 → value::text 恰为 65536 字节，允许；65535 → 65537，拒绝
	bTask := e.createAgentTask(t, u, conv)
	exact, _ := json.Marshal(strings.Repeat("a", 65534))
	if _, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{TaskID: bTask.ID, Key: "edge", Kind: "note", Value: exact}); err != nil {
		t.Fatalf("恰为 64KB 的条目应允许: %v", err)
	}
	over, _ := json.Marshal(strings.Repeat("a", 65535))
	if _, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{TaskID: bTask.ID, Key: "over", Kind: "note", Value: over}); err == nil {
		t.Fatal("超过 64KB 的条目应拒绝")
	} else {
		wantCode(t, err, contract.CodeValidationFailed)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_blackboard WHERE task_id = $1`, bTask.ID); n != 1 {
		t.Fatalf("被拒绝的条目不应落库，当前 %d 行", n)
	}

	// 任务总量上限 1MB：17 条 60000 字符（每条 value::text 60002 字节）≈ 1.02MB 允许，第 18 条超限拒绝
	cTask := e.createAgentTask(t, u, conv)
	big, _ := json.Marshal(strings.Repeat("b", 60000))
	for i := 0; i < 17; i++ {
		key := "big-" + string(rune('a'+i))
		if _, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{TaskID: cTask.ID, Key: key, Kind: "note", Value: big}); err != nil {
			t.Fatalf("第 %d 条 60KB 条目应允许: %v", i+1, err)
		}
	}
	if _, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{TaskID: cTask.ID, Key: "big-r", Kind: "note", Value: big}); err == nil {
		t.Fatal("超过单任务 1MB 上限的条目应拒绝")
	} else {
		wantCode(t, err, contract.CodeValidationFailed)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_blackboard WHERE task_id = $1`, cTask.ID); n != 17 {
		t.Fatalf("超限条目不应落库，当前 %d 行", n)
	}

	// 5) 并发追加同一 key：版本号在任务行锁内分配，1..N 不重复，旧版本链式 superseded
	cTask2 := e.createAgentTask(t, u, conv)
	const n = 8
	g, _ := run.WithContext(context.Background())
	ch := make(chan *BlackboardEntry, n)
	for i := 0; i < n; i++ {
		g.Go("append-blackboard", func(ctx context.Context) error {
			ent, err := e.svc.AppendBlackboard(ctx, BlackboardAppendInput{
				TaskID: cTask2.ID, Key: "shared", Kind: "note", Value: json.RawMessage(`{"v":` + string(rune('0'+i)) + `}`),
			})
			if err != nil {
				return err
			}
			ch <- ent
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatalf("并发写黑板: %v", err)
	}
	close(ch)
	var versions []int
	for ent := range ch {
		versions = append(versions, ent.Version)
	}
	slices.Sort(versions)
	for i, v := range versions {
		if v != i+1 {
			t.Fatalf("并发黑板版本 = %v，期望 1..%d", versions, n)
		}
	}
	hist2, err := e.svc.BlackboardHistory(ctx, cTask2.ID, "shared")
	if err != nil || len(hist2) != n {
		t.Fatalf("并发后历史 = %d, %v", len(hist2), err)
	}
	for i, ent := range hist2 {
		if ent.Version != i+1 {
			t.Fatalf("历史顺序 = %+v", hist2)
		}
		if i < n-1 {
			if ent.SupersededBy == nil || *ent.SupersededBy != hist2[i+1].ID {
				t.Fatalf("版本 %d 的 superseded_by 应指向版本 %d: %+v", ent.Version, ent.Version+1, ent)
			}
		} else if ent.SupersededBy != nil {
			t.Fatalf("最新版本不应有 superseded_by: %+v", ent)
		}
	}
	if proj2, _ := e.svc.ListBlackboard(ctx, cTask2.ID); len(proj2) != 1 || proj2[0].Version != n {
		t.Fatalf("并发后投影 = %+v", proj2)
	}
}

// ---- 能力 platform.agent.task.list / get / cancel / resume 与权限 ----

func TestAgentTaskCapabilities(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	uA := e.seedUser(t, uniq("cap_a"))
	uB := e.seedUser(t, uniq("cap_b"))
	convA := e.seedAgentConversation(t, uA)
	convB := e.seedAgentConversation(t, uB)
	pA, pB := principal(uA), principal(uB)
	adminID := e.admin.UserID

	mkRunning := func(user, conv uuid.UUID, opts ...func(*CreateTaskInput)) *Task {
		tk := e.createAgentTask(t, user, conv, opts...)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tk.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: ptrTime(now.Add(5 * time.Minute))}); err != nil {
			t.Fatalf("claim: %v", err)
		}
		return tk
	}
	completeTurn := func(tk *Task, withCheckpoint bool) {
		if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tk.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
			t.Fatalf("BeginTurn: %v", err)
		}
		in := CompleteTurnInput{TaskID: tk.ID, Seq: 1, Response: json.RawMessage(`{"role":"assistant","content":"ok"}`)}
		if withCheckpoint {
			in.CheckpointMessages = json.RawMessage(`[{"role":"user","content":"hi"}]`)
		}
		if _, err := e.svc.CompleteTurn(ctx, in); err != nil {
			t.Fatalf("CompleteTurn: %v", err)
		}
	}

	// A 的任务
	tDone := mkRunning(uA, convA, func(in *CreateTaskInput) { in.Goal = "整理上季度合同并发给法务" })
	completeTurn(tDone, true)
	artifacts := `[{"kind":"file","name":"contracts.xlsx","bytes":2048,"sha256":"abc123"}]`
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tDone.ID, To: TaskDone, Trigger: TriggerComplete,
		Result: json.RawMessage(`{"summary":"已整理 12 份合同"}`), Artifacts: json.RawMessage(artifacts)}); err != nil {
		t.Fatalf("done: %v", err)
	}
	e.seedAgentEgress(t, tDone, "api.example.com", 443, 100, 50)
	e.seedAgentEgress(t, tDone, "api.example.com", 8443, 200, 60)
	e.seedAgentEgress(t, tDone, "files.example.com", 443, 10, 20)

	tBlocked := mkRunning(uA, convA, func(in *CreateTaskInput) { in.Goal = "阻塞任务" })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tBlocked.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatalf("blocked: %v", err)
	}
	tQueued := e.createAgentTask(t, uA, convA, func(in *CreateTaskInput) { in.Goal = "排队任务" })
	tWaiting := mkRunning(uA, convA, func(in *CreateTaskInput) { in.Goal = "等待任务" })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tWaiting.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "ask"}}); err != nil {
		t.Fatalf("waiting: %v", err)
	}
	tResume := mkRunning(uA, convA, func(in *CreateTaskInput) { in.Goal = "可继续任务" })
	completeTurn(tResume, true)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tResume.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatalf("resume blocked: %v", err)
	}
	tSide := mkRunning(uA, convA, func(in *CreateTaskInput) { in.Goal = "副作用未知任务" })
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tSide.ID, Request: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, tSide.ID, 1, []TurnToolCall{{ID: "c1", CapabilityID: "crm.customer.create", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tSide.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	tNoCP := mkRunning(uA, convA, func(in *CreateTaskInput) { in.Goal = "无检查点任务" })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tNoCP.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	// B 的任务
	tBQueued := e.createAgentTask(t, uB, convB, func(in *CreateTaskInput) { in.Goal = "B 的排队任务" })
	tBBlocked := mkRunning(uB, convB, func(in *CreateTaskInput) { in.Goal = "B 的可继续任务" })
	completeTurn(tBBlocked, true)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tBBlocked.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}

	// ---- list：本人 / 管理员 / 过滤 / 分页 ----
	itemsOf := func(out map[string]any) []map[string]any {
		raw, _ := out["items"].([]any)
		res := make([]map[string]any, 0, len(raw))
		for _, it := range raw {
			res = append(res, it.(map[string]any))
		}
		return res
	}
	idSet := func(items []map[string]any) map[string]bool {
		m := map[string]bool{}
		for _, it := range items {
			m[it["id"].(string)] = true
		}
		return m
	}

	aList := e.mustInvokeAgent(t, pA, "platform.agent.task.list", map[string]any{})
	aItems := itemsOf(aList)
	if len(aItems) != 7 {
		t.Fatalf("A 的任务数 = %d，want 7", len(aItems))
	}
	aIDs := idSet(aItems)
	for _, want := range []uuid.UUID{tDone.ID, tBlocked.ID, tQueued.ID, tWaiting.ID, tResume.ID, tSide.ID, tNoCP.ID} {
		if !aIDs[want.String()] {
			t.Errorf("A 的列表缺少 %s", want)
		}
	}
	for _, it := range aItems {
		for _, f := range []string{"id", "conversationId", "goal", "state", "origin", "createdAt", "updatedAt", "error"} {
			if _, ok := it[f]; !ok {
				t.Fatalf("列表项缺少字段 %s: %v", f, it)
			}
		}
		if it["conversationId"] != convA.String() {
			t.Fatalf("列表项会话 = %v", it["conversationId"])
		}
		if it["id"] == tBlocked.ID.String() {
			em, ok := it["error"].(map[string]any)
			if !ok || em["reason"] != "stalled" || em["message"] != "任务心跳超时" {
				t.Fatalf("阻塞任务 error = %v", it["error"])
			}
		}
	}

	bItems := itemsOf(e.mustInvokeAgent(t, pB, "platform.agent.task.list", map[string]any{}))
	if len(bItems) != 2 || !idSet(bItems)[tBQueued.ID.String()] || !idSet(bItems)[tBBlocked.ID.String()] || idSet(bItems)[tDone.ID.String()] {
		t.Fatalf("B 的列表 = %v", bItems)
	}
	// 管理员看全部，可按 userId 过滤
	// 管理员看全部（共享库中还有其它用例的任务，用 limit=100 并核对包含本用例的全部 9 个任务）
	adminAll := itemsOf(e.mustInvokeAgent(t, e.admin, "platform.agent.task.list", map[string]any{"limit": 100}))
	adminIDs := idSet(adminAll)
	for _, want := range []uuid.UUID{tDone.ID, tBlocked.ID, tQueued.ID, tWaiting.ID, tResume.ID, tSide.ID, tNoCP.ID, tBQueued.ID, tBBlocked.ID} {
		if !adminIDs[want.String()] {
			t.Errorf("管理员列表缺少任务 %s", want)
		}
	}
	adminB := itemsOf(e.mustInvokeAgent(t, e.admin, "platform.agent.task.list", map[string]any{"userId": uB.String()}))
	if len(adminB) != 2 || !idSet(adminB)[tBBlocked.ID.String()] {
		t.Fatalf("管理员按 userId 过滤 = %v", adminB)
	}
	// 普通用户传他人 userId → forbidden；传本人 userId 合法
	_, err := e.invokeAgent(t, pA, "platform.agent.task.list", map[string]any{"userId": uB.String()})
	wantCode(t, err, contract.CodeForbidden)
	if items := itemsOf(e.mustInvokeAgent(t, pA, "platform.agent.task.list", map[string]any{"userId": uA.String()})); len(items) != 7 {
		t.Fatalf("A 按本人 userId 过滤 = %d", len(items))
	}
	// 按 state / conversationId 过滤
	blockedItems := itemsOf(e.mustInvokeAgent(t, pA, "platform.agent.task.list", map[string]any{"state": "blocked"}))
	if len(blockedItems) != 4 {
		t.Fatalf("A blocked 任务数 = %d，want 4", len(blockedItems))
	}
	for _, it := range blockedItems {
		if it["state"] != "blocked" {
			t.Fatalf("state 过滤混入 %v", it["state"])
		}
	}
	if items := itemsOf(e.mustInvokeAgent(t, pA, "platform.agent.task.list", map[string]any{"conversationId": convA.String()})); len(items) != 7 {
		t.Fatalf("按会话过滤 = %d", len(items))
	}
	if items := itemsOf(e.mustInvokeAgent(t, pA, "platform.agent.task.list", map[string]any{"conversationId": convB.String()})); len(items) != 0 {
		t.Fatalf("他人会话不应返回任务: %v", items)
	}
	// 分页：limit=2 逐页取完且不重不漏
	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		args := map[string]any{"limit": 2}
		if cursor != "" {
			args["cursor"] = cursor
		}
		out := e.mustInvokeAgent(t, pA, "platform.agent.task.list", args)
		items := itemsOf(out)
		pages++
		for _, it := range items {
			id := it["id"].(string)
			if seen[id] {
				t.Fatalf("分页返回重复任务 %s", id)
			}
			seen[id] = true
		}
		next, _ := out["nextCursor"].(string)
		if next == "" {
			break
		}
		cursor = next
		if pages > 10 {
			t.Fatal("分页未收敛")
		}
	}
	if len(seen) != 7 || pages != 4 {
		t.Fatalf("分页结果数 = %d，页数 = %d（want 7 / 4）", len(seen), pages)
	}
	if items := itemsOf(e.mustInvokeAgent(t, pB, "platform.agent.task.list", map[string]any{"conversationId": convB.String(), "state": "blocked"})); len(items) != 1 || items[0]["id"] != tBBlocked.ID.String() {
		t.Fatalf("B 组合过滤 = %v", items)
	}

	// ---- get：字段、turns、artifacts、egress 聚合与权限 ----
	doneOut := e.mustInvokeAgent(t, pA, "platform.agent.task.get", map[string]any{"taskId": tDone.ID.String()})
	if doneOut["id"] != tDone.ID.String() || doneOut["conversationId"] != convA.String() || doneOut["goal"] != "整理上季度合同并发给法务" ||
		doneOut["state"] != "done" || doneOut["origin"] != "user_directive" || doneOut["error"] != nil {
		t.Fatalf("get done = %v", doneOut)
	}
	if _, ok := doneOut["createdAt"].(string); !ok {
		t.Fatalf("createdAt 应为 RFC3339 字符串: %v", doneOut["createdAt"])
	}
	turnsOut, _ := doneOut["turns"].([]any)
	if len(turnsOut) != 1 {
		t.Fatalf("turns = %v", doneOut["turns"])
	}
	turnOut := turnsOut[0].(map[string]any)
	if turnOut["seq"].(float64) != 1 || turnOut["state"] != "done" {
		t.Fatalf("turns[0] = %v", turnOut)
	}
	if _, ok := turnOut["startedAt"].(string); !ok {
		t.Fatalf("startedAt = %v", turnOut["startedAt"])
	}
	if _, ok := turnOut["endedAt"].(string); !ok {
		t.Fatalf("endedAt = %v", turnOut["endedAt"])
	}
	arts, _ := doneOut["artifacts"].([]any)
	if len(arts) != 1 || arts[0].(map[string]any)["name"] != "contracts.xlsx" {
		t.Fatalf("artifacts = %v", doneOut["artifacts"])
	}
	egressOut, _ := doneOut["egress"].([]any)
	eg := map[string][2]float64{}
	for _, raw := range egressOut {
		m := raw.(map[string]any)
		eg[m["host"].(string)] = [2]float64{m["bytesOut"].(float64), m["bytesIn"].(float64)}
	}
	if len(eg) != 2 || eg["api.example.com"] != [2]float64{300, 110} || eg["files.example.com"] != [2]float64{10, 20} {
		t.Fatalf("egress 聚合 = %v", eg)
	}

	// 阻塞任务：error 对象、turns/artifacts/egress 为空；B 读 A 的任务 → not_found；管理员可读
	blockedOut := e.mustInvokeAgent(t, pA, "platform.agent.task.get", map[string]any{"taskId": tBlocked.ID.String()})
	if em, ok := blockedOut["error"].(map[string]any); !ok || em["reason"] != "stalled" || em["message"] != "任务心跳超时" {
		t.Fatalf("get blocked error = %v", blockedOut["error"])
	}
	if ts, _ := blockedOut["turns"].([]any); ts == nil || len(ts) != 0 {
		t.Fatalf("blocked turns = %v", blockedOut["turns"])
	}
	if blockedOut["artifacts"] != nil {
		t.Fatalf("无产物 artifacts 应为 null: %v", blockedOut["artifacts"])
	}
	if es, _ := blockedOut["egress"].([]any); es == nil || len(es) != 0 {
		t.Fatalf("无流量 egress = %v", blockedOut["egress"])
	}
	_, err = e.invokeAgent(t, pB, "platform.agent.task.get", map[string]any{"taskId": tDone.ID.String()})
	wantCode(t, err, contract.CodeNotFound)
	if adminOut := e.mustInvokeAgent(t, e.admin, "platform.agent.task.get", map[string]any{"taskId": tDone.ID.String()}); adminOut["id"] != tDone.ID.String() {
		t.Fatalf("管理员 get = %v", adminOut)
	}
	_, err = e.invokeAgent(t, pA, "platform.agent.task.get", map[string]any{"taskId": uuid.Must(uuid.NewV7()).String()})
	wantCode(t, err, contract.CodeNotFound)

	// ---- cancel：本人/管理员、终态 conflicts、事件 actor、清空 waiting_for、写审计 ----
	cancelOut := e.mustInvokeAgent(t, pA, "platform.agent.task.cancel", map[string]any{"taskId": tQueued.ID.String()})
	if cancelOut["taskId"] != tQueued.ID.String() || cancelOut["state"] != "cancelled" || len(cancelOut) != 2 {
		t.Fatalf("cancel 输出 = %v", cancelOut)
	}
	if cur, _ := e.svc.GetTask(ctx, tQueued.ID); cur.State != TaskCancelled {
		t.Fatalf("取消后状态 = %s", cur.State)
	}
	evsQ, _ := e.svc.ListTaskEvents(ctx, tQueued.ID, 0, 0)
	if len(evsQ) != 1 || evsQ[0].Type != TaskEventStateChange {
		t.Fatalf("取消事件 = %+v", evsQ)
	}
	pl := mustEventPayload(t, evsQ[0])
	if pl["from"] != "queued" || pl["to"] != "cancelled" || pl["trigger"] != "cancel" || pl["actor"] != uA.String() {
		t.Fatalf("取消事件负载 = %v", pl)
	}
	// 终态取消 → conflict；B 取消 A 的任务 → not_found（不泄露存在性）
	_, err = e.invokeAgent(t, pA, "platform.agent.task.cancel", map[string]any{"taskId": tQueued.ID.String()})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.invokeAgent(t, pB, "platform.agent.task.cancel", map[string]any{"taskId": tWaiting.ID.String()})
	wantCode(t, err, contract.CodeNotFound)
	if cur, _ := e.svc.GetTask(ctx, tWaiting.ID); cur.State != TaskWaitingUser {
		t.Fatalf("越权取消不应改变任务: %s", cur.State)
	}
	// 管理员可取消他人任务，且清空 waiting_for
	adminCancel := e.mustInvokeAgent(t, e.admin, "platform.agent.task.cancel", map[string]any{"taskId": tWaiting.ID.String()})
	if adminCancel["state"] != "cancelled" {
		t.Fatalf("管理员取消 = %v", adminCancel)
	}
	curWaiting, _ := e.svc.GetTask(ctx, tWaiting.ID)
	if curWaiting.State != TaskCancelled || curWaiting.WaitingFor != nil {
		t.Fatalf("取消 waiting 后 = %+v", curWaiting)
	}
	evsW, _ := e.svc.ListTaskEvents(ctx, tWaiting.ID, 0, 0)
	if pl := mustEventPayload(t, evsW[len(evsW)-1]); pl["actor"] != adminID.String() {
		t.Fatalf("管理员取消事件 actor = %v", pl["actor"])
	}
	// done 任务取消 → conflict；B 取消 A 的 done 任务 → not_found（先判存在性）
	_, err = e.invokeAgent(t, pA, "platform.agent.task.cancel", map[string]any{"taskId": tDone.ID.String()})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.invokeAgent(t, pB, "platform.agent.task.cancel", map[string]any{"taskId": tDone.ID.String()})
	wantCode(t, err, contract.CodeNotFound)

	// ---- resume：仅 blocked；本人/管理员；从最新检查点；有副作用无结果拒绝；写审计 ----
	// B 继续 A 的任务 → not_found；任务保持 blocked
	_, err = e.invokeAgent(t, pB, "platform.agent.task.resume", map[string]any{"taskId": tResume.ID.String()})
	wantCode(t, err, contract.CodeNotFound)
	if cur, _ := e.svc.GetTask(ctx, tResume.ID); cur.State != TaskBlocked {
		t.Fatalf("越权 continue 不应改变任务: %s", cur.State)
	}
	resumeOut := e.mustInvokeAgent(t, pA, "platform.agent.task.resume", map[string]any{"taskId": tResume.ID.String()})
	if resumeOut["taskId"] != tResume.ID.String() || resumeOut["state"] != "running" || len(resumeOut) != 2 {
		t.Fatalf("resume 输出 = %v", resumeOut)
	}
	curResume, _ := e.svc.GetTask(ctx, tResume.ID)
	if curResume.State != TaskRunning || curResume.Error != nil || curResume.LeaseUntil != nil {
		t.Fatalf("继续后任务 = %+v", curResume)
	}
	evsR, _ := e.svc.ListTaskEvents(ctx, tResume.ID, 0, 0)
	pl = mustEventPayload(t, evsR[len(evsR)-1])
	if pl["from"] != "blocked" || pl["to"] != "running" || pl["trigger"] != "continue" || pl["actor"] != uA.String() ||
		pl["checkpointTurnSeq"].(float64) != 1 || pl["resumeFromTurn"].(float64) != 2 || pl["restarted"] != nil {
		t.Fatalf("resume 事件负载 = %v", pl)
	}
	// 再次继续（running）→ conflict
	_, err = e.invokeAgent(t, pA, "platform.agent.task.resume", map[string]any{"taskId": tResume.ID.String()})
	wantCode(t, err, contract.CodeConflict)
	// 有副作用无结果 → conflict，保持 blocked
	_, err = e.invokeAgent(t, pA, "platform.agent.task.resume", map[string]any{"taskId": tSide.ID.String()})
	wantCode(t, err, contract.CodeConflict)
	if cur, _ := e.svc.GetTask(ctx, tSide.ID); cur.State != TaskBlocked || cur.Error == nil || cur.Error.Reason != ReasonStalled {
		t.Fatalf("拒绝继续后任务 = %+v", cur)
	}
	// 无检查点 → 退回 queued
	noCPOut := e.mustInvokeAgent(t, pA, "platform.agent.task.resume", map[string]any{"taskId": tNoCP.ID.String()})
	if noCPOut["state"] != "queued" {
		t.Fatalf("无检查点 resume 输出 = %v", noCPOut)
	}
	// 非 blocked（done / queued / waiting / cancelled）→ conflict
	_, err = e.invokeAgent(t, pA, "platform.agent.task.resume", map[string]any{"taskId": tDone.ID.String()})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.invokeAgent(t, pA, "platform.agent.task.resume", map[string]any{"taskId": tQueued.ID.String()})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.invokeAgent(t, pA, "platform.agent.task.resume", map[string]any{"taskId": tWaiting.ID.String()})
	wantCode(t, err, contract.CodeConflict)
	// 管理员可继续他人任务
	adminResume := e.mustInvokeAgent(t, e.admin, "platform.agent.task.resume", map[string]any{"taskId": tBBlocked.ID.String()})
	if adminResume["state"] != "running" {
		t.Fatalf("管理员 resume = %v", adminResume)
	}
	evsBR, _ := e.svc.ListTaskEvents(ctx, tBBlocked.ID, 0, 0)
	if pl := mustEventPayload(t, evsBR[len(evsBR)-1]); pl["actor"] != adminID.String() || pl["to"] != "running" {
		t.Fatalf("管理员 resume 事件 = %v", pl)
	}
	// 缺失任务
	_, err = e.invokeAgent(t, pA, "platform.agent.task.resume", map[string]any{"taskId": uuid.Must(uuid.NewV7()).String()})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invokeAgent(t, pA, "platform.agent.task.cancel", map[string]any{"taskId": uuid.Must(uuid.NewV7()).String()})
	wantCode(t, err, contract.CodeNotFound)

	// 写能力调用成功进平台审计（第 10.8 节）
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.agent.task.cancel' AND user_id = $1 AND outcome = 'ok'`, uA); n == 0 {
		t.Error("cancel 成功调用应写 platform.audit")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.agent.task.resume' AND user_id = $1 AND outcome = 'ok'`, uA); n == 0 {
		t.Error("resume 成功调用应写 platform.audit")
	}
}

// ---- 崩溃恢复（20.3.9）：孤儿扫描、有副作用无结果转 blocked、幂等结果补写 ----

func TestAgentTaskCrashRecovery(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	u := e.seedUser(t, uniq("rc_u"))
	conv := e.seedAgentConversation(t, u)

	expired := func(tk *Task) *Task {
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tk.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: ptrTime(now.Add(-time.Minute))}); err != nil {
			t.Fatalf("claim expired: %v", err)
		}
		return tk
	}
	info := func(t *testing.T) []uuid.UUID {
		t.Helper()
		got, err := e.svc.OrphanTaskIDs(ctx, 0)
		if err != nil {
			t.Fatalf("OrphanTaskIDs: %v", err)
		}
		return got
	}

	// 1) 没有回合的孤儿 → 退回 queued
	tNoTurn := expired(e.createAgentTask(t, u, conv))
	// 2) 租约未过期的 running 不是孤儿
	tActive := e.createAgentTask(t, u, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tActive.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: ptrTime(now.Add(5 * time.Minute))}); err != nil {
		t.Fatal(err)
	}
	// 3) 有副作用无结果的 streaming 回合（崩溃在工具调用后、结果落库前）
	tSide := expired(e.createAgentTask(t, u, conv))
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tSide.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, tSide.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.customer.create", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	// 4) 同上有幂等结果可补写
	tResolved := expired(e.createAgentTask(t, u, conv))
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tResolved.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, tResolved.ID, 1, []TurnToolCall{{ID: "call-r", CapabilityID: "crm.customer.create", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	// 5) streaming 且只有只读调用 → 无副作用
	tRead := expired(e.createAgentTask(t, u, conv))
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tRead.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, tRead.ID, 1, []TurnToolCall{{ID: "call-q", CapabilityID: "crm.customer.query"}}); err != nil {
		t.Fatal(err)
	}
	// 6) 最后一回合 failed → running
	tFailed := expired(e.createAgentTask(t, u, conv))
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tFailed.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.FailTurn(ctx, FailTurnInput{TaskID: tFailed.ID, Seq: 1}); err != nil {
		t.Fatal(err)
	}
	// 7) 最后一回合 done（检查点尚未写）→ running
	tDone := expired(e.createAgentTask(t, u, conv))
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tDone.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: tDone.ID, Seq: 1, Response: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	// 8) queued 任务不是孤儿
	tQueued := e.createAgentTask(t, u, conv)

	orphans := info(t)
	for _, want := range []uuid.UUID{tNoTurn.ID, tSide.ID, tResolved.ID, tRead.ID, tFailed.ID, tDone.ID} {
		if !slices.Contains(orphans, want) {
			t.Errorf("孤儿列表缺少 %s", want)
		}
	}
	for _, not := range []uuid.UUID{tActive.ID, tQueued.ID} {
		if slices.Contains(orphans, not) {
			t.Errorf("孤儿列表不应包含 %s", not)
		}
	}

	// 1) 无回合：退回 queued，写 state_change(recover_restart)
	rec, err := e.svc.RecoverOrphanTask(ctx, tNoTurn.ID, nil)
	if err != nil {
		t.Fatalf("恢复无回合孤儿: %v", err)
	}
	if rec.Plan.Action != OrphanRecoverToQueued || rec.Task.State != TaskQueued || rec.Task.Error != nil || rec.Task.LeaseUntil != nil || rec.Task.HeartbeatAt != nil {
		t.Fatalf("无回合恢复 = %+v / %+v", rec.Plan, rec.Task)
	}
	evs, _ := e.svc.ListTaskEvents(ctx, tNoTurn.ID, 0, 0)
	if len(evs) != 2 || evs[1].Type != TaskEventStateChange {
		t.Fatalf("无回合恢复事件 = %+v", evs)
	}
	pl := mustEventPayload(t, evs[1])
	if pl["from"] != "running" || pl["to"] != "queued" || pl["trigger"] != "recover_restart" {
		t.Fatalf("无回合恢复事件负载 = %v", pl)
	}
	if slices.Contains(info(t), tNoTurn.ID) {
		t.Fatal("恢复后不应仍在孤儿列表")
	}

	// 2) 有副作用无结果、查不到幂等结果 → blocked(incomplete_effect)，不自动重做
	rec, err = e.svc.RecoverOrphanTask(ctx, tSide.ID, nil)
	if err != nil {
		t.Fatalf("恢复有副作用孤儿: %v", err)
	}
	if rec.Plan.Action != OrphanRecoverToBlocked || rec.Plan.Err == nil || rec.Plan.Err.Reason != ReasonIncompleteEffect {
		t.Fatalf("有副作用恢复计划 = %+v", rec.Plan)
	}
	if rec.Task.State != TaskBlocked || rec.Task.Error == nil || rec.Task.Error.Reason != ReasonIncompleteEffect || rec.Task.Error.Message == "" {
		t.Fatalf("有副作用恢复任务 = %+v error=%+v", rec.Task, rec.Task.Error)
	}
	if rec.Task.LeaseUntil != nil || rec.Task.HeartbeatAt != nil || rec.Task.WaitingFor != nil {
		t.Fatalf("有副作用恢复应清 lease/heartbeat/waiting: %+v", rec.Task)
	}
	evs, _ = e.svc.ListTaskEvents(ctx, tSide.ID, 0, 0)
	if len(evs) != 2 || evs[1].Type != TaskEventStateChange {
		t.Fatalf("有副作用恢复事件 = %+v", evs)
	}
	pl = mustEventPayload(t, evs[1])
	if pl["from"] != "running" || pl["to"] != "blocked" || pl["trigger"] != "incomplete_effect" {
		t.Fatalf("有副作用恢复事件负载 = %v", pl)
	}
	if em, _ := pl["error"].(map[string]any); em == nil || em["reason"] != "incomplete_effect" {
		t.Fatalf("有副作用恢复事件 error = %v", pl["error"])
	}
	// 此后用户点继续：不能自动重做有副作用的回合 → conflict
	_, err = e.svc.ResumeTask(ctx, tSide.ID, &u)
	wantCode(t, err, contract.CodeConflict)
	if cur, _ := e.svc.GetTask(ctx, tSide.ID); cur.State != TaskBlocked || cur.Error == nil || cur.Error.Reason != ReasonIncompleteEffect {
		t.Fatalf("拒绝继续后任务 = %+v", cur)
	}

	// 3) 查到幂等结果 → 补写结果并保持 running
	rec, err = e.svc.RecoverOrphanTask(ctx, tResolved.ID, json.RawMessage(`{"id":"c-1"}`))
	if err != nil {
		t.Fatalf("补幂等结果恢复: %v", err)
	}
	if rec.Plan.Action != OrphanRecoverToRunning || rec.Plan.ResolvedCallIndex != 0 || rec.Plan.ResolvedCallID != "call-r" {
		t.Fatalf("补结果恢复计划 = %+v", rec.Plan)
	}
	if rec.Task.State != TaskRunning || rec.Task.LeaseUntil != nil || rec.Task.HeartbeatAt != nil || rec.Task.Error != nil {
		t.Fatalf("补结果恢复任务 = %+v", rec.Task)
	}
	lt, _ := e.svc.LatestTurn(ctx, tResolved.ID)
	if lt == nil || len(lt.ToolCalls) != 1 || lt.State != TurnStreaming {
		t.Fatalf("补结果后回合 = %+v", lt)
	}
	agentRawEqual(t, lt.ToolCalls[0].Result, `{"id":"c-1"}`)
	evs, _ = e.svc.ListTaskEvents(ctx, tResolved.ID, 0, 0)
	if len(evs) != 2 || evs[1].Type != TaskEventRecovered {
		t.Fatalf("补结果恢复事件 = %+v", evs)
	}
	pl = mustEventPayload(t, evs[1])
	if pl["from"] != "running" || pl["to"] != "running" || pl["resolvedCallId"] != "call-r" {
		t.Fatalf("补结果恢复事件负载 = %v", pl)
	}
	if slices.Contains(info(t), tResolved.ID) {
		t.Fatal("恢复后 lease 已清空，不应仍在孤儿列表")
	}
	// 幂等：再次恢复（已非孤儿）→ conflict
	_, err = e.svc.RecoverOrphanTask(ctx, tResolved.ID, json.RawMessage(`{"id":"c-1"}`))
	wantCode(t, err, contract.CodeConflict)
	// 恢复为 running 后，原 streaming 回合仍占用执行中槽位：先完成它，再开始下一回合（序号接续）
	btr, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tResolved.ID, Request: json.RawMessage(`{"messages":[]}`)})
	wantCode(t, err, contract.CodeConflict)
	if btr != nil {
		t.Fatalf("存在进行中回合时不应开始新回合: %+v", btr)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: tResolved.ID, Seq: 1, Response: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("完成补写后的回合 1: %v", err)
	}
	if tr, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tResolved.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil || tr.Seq != 2 {
		t.Fatalf("恢复后新回合 = %+v, %v", tr, err)
	}

	// 4) 无副作用的 streaming → running（记录 recovered 事件，不补结果）
	rec, err = e.svc.RecoverOrphanTask(ctx, tRead.ID, nil)
	if err != nil {
		t.Fatalf("无副作用恢复: %v", err)
	}
	if rec.Plan.Action != OrphanRecoverToRunning || rec.Plan.ResolvedCallIndex != -1 || rec.Task.State != TaskRunning || rec.Task.LeaseUntil != nil {
		t.Fatalf("无副作用恢复 = %+v / %+v", rec.Plan, rec.Task)
	}
	if lt, _ := e.svc.LatestTurn(ctx, tRead.ID); lt == nil || lt.ToolCalls[0].HasResult() {
		t.Fatalf("无副作用恢复不应补写结果: %+v", lt)
	}
	evs, _ = e.svc.ListTaskEvents(ctx, tRead.ID, 0, 0)
	if len(evs) != 2 || evs[1].Type != TaskEventRecovered {
		t.Fatalf("无副作用恢复事件 = %+v", evs)
	}

	// 5) 最后一回合 failed → running
	rec, err = e.svc.RecoverOrphanTask(ctx, tFailed.ID, nil)
	if err != nil {
		t.Fatalf("failed 回合恢复: %v", err)
	}
	if rec.Plan.Action != OrphanRecoverToRunning || rec.Task.State != TaskRunning {
		t.Fatalf("failed 回合恢复 = %+v / %+v", rec.Plan, rec.Task)
	}
	if lt, _ := e.svc.LatestTurn(ctx, tFailed.ID); lt == nil || lt.State != TurnFailed {
		t.Fatalf("failed 回合不应被改写: %+v", lt)
	}

	// 6) 最后一回合 done → running
	rec, err = e.svc.RecoverOrphanTask(ctx, tDone.ID, nil)
	if err != nil {
		t.Fatalf("done 回合恢复: %v", err)
	}
	if rec.Plan.Action != OrphanRecoverToRunning || rec.Task.State != TaskRunning {
		t.Fatalf("done 回合恢复 = %+v / %+v", rec.Plan, rec.Task)
	}
	// 恢复后若再次 blocked，从最新检查点（无）与已完成回合可判定：done 回合在检查点 0 之后 → 拒绝继续（避免已完成回合重跑）
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tDone.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.ResumeTask(ctx, tDone.ID, &u)
	wantCode(t, err, contract.CodeConflict)

	// 7) 非孤儿 / 状态不符 / 非法 resolved
	_, err = e.svc.RecoverOrphanTask(ctx, tActive.ID, nil)
	wantCode(t, err, contract.CodeConflict)
	_, err = e.svc.RecoverOrphanTask(ctx, tQueued.ID, nil)
	wantCode(t, err, contract.CodeConflict)
	_, err = e.svc.RecoverOrphanTask(ctx, uuid.Must(uuid.NewV7()), nil)
	wantCode(t, err, contract.CodeNotFound)
	tBad := expired(e.createAgentTask(t, u, conv))
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: tBad.ID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, tBad.ID, 1, []TurnToolCall{{ID: "c", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.RecoverOrphanTask(ctx, tBad.ID, json.RawMessage(`{bad`))
	wantCode(t, err, contract.CodeValidationFailed)
	if cur, _ := e.svc.GetTask(ctx, tBad.ID); cur.State != TaskRunning || cur.LeaseUntil == nil {
		t.Fatalf("非法 resolved 不应改变任务: %+v", cur)
	}
	// 清掉 tBad 的租约过期，避免影响后续：直接恢复为 blocked 即可
	if _, err := e.svc.RecoverOrphanTask(ctx, tBad.ID, nil); err != nil {
		t.Fatalf("恢复 tBad: %v", err)
	}
}

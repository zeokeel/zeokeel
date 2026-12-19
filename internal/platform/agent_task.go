package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Agent 任务核心的领域操作（第 20.3 节、ADR-153/154/165）。本文件操作 platform.agent_task /
// agent_turn_record / agent_task_event / agent_checkpoint / agent_blackboard（迁移 0015）。
//
// 供后续调度器与个人助理复用的约定：
//   - 任务行是所有并发竞争的锁：事件序号（event_seq）、回合序号（agent_turn_record.seq）、黑板版本、
//     检查点保存与状态迁移都在事务内先锁定 agent_task 行（SELECT ... FOR UPDATE），同事务落库。
//   - running 且 lease_until 为 NULL 表示「待调度器领取」（resume 或崩溃恢复后）；孤儿任务是
//     state = running 且 lease_until 非空且已过期（OrphanTaskIDs / RecoverOrphanTask）。
//   - 回合（BeginTurn）先记录为 streaming 再执行；工具调用及其结果通过 RecordTurnToolCalls 增量记录；
//     回合完成时用 CompleteTurn，并可把检查点与回合完成放在同一事务（CheckpointMessages），
//     消除「回合已落库但检查点未写」的崩溃窗口。检查点只允许在回合 done 之后写，仅保留最近 3 个。
//   - 有副作用无结果 → blocked，不自动重做：ResumeTask 对检查点之后存在「有副作用且结果未记录」
//     的回合返回 conflict；崩溃恢复由 PlanOrphanRecovery / RecoverOrphanTask 转 blocked 或补写幂等结果。

// 任务事件类型（写入 agent_task_event.type；除 state_change / recovered 外由调用方自行扩展）。
const (
	TaskEventStateChange  = "state_change"  // 状态迁移（含 actor、trigger、waitingFor、error 等负载）
	TaskEventRecovered    = "recovered"     // 崩溃恢复保持 running（含补写的幂等结果调用）
	TaskEventSkillLoaded  = "skill_loaded"  // 任务加载 Skill（负载：name/version/loadedAtTurn/effectiveCaps）
	TaskEventSkillRevoked = "skill_revoked" // Skill 中途被撤回/停用/删除（负载：names/turnSeq）
	TaskEventClaimed      = "claimed"       // 调度器领取 running+lease NULL 的任务（恢复/继续后重新领取）
)

const (
	maxTaskGoalLen       = 4000
	maxTaskAllowedCaps   = 1000 // 任务卡 allowedCaps 上限；个人助理入口会把用户全部可调能力写入 allowedCaps（按个人助理 scope 上限 1000 计）
	maxTaskCapLen        = 128
	maxTaskEventTypeLen  = 64
	maxTaskEventPayload  = 64 * 1024
	defaultTaskListLimit = 20
	maxTaskListLimit     = 100
	defaultTaskEventPage = 200
	maxTaskEventPage     = 1000
	defaultOrphanScan    = 100
	maxOrphanScan        = 500
	maxBlackboardKeyLen  = 128
	maxBlackboardKindLen = 64
	blackboardMaxEntry   = 65536   // 20.3.10：单条目 ≤ 64KB（与 ck_blackboard_entry_size 一致）
	blackboardMaxTask    = 1 << 20 // 20.3.10：单任务 ≤ 1MB
)

// Task 是 agent_task 的领域视图（第 20.3.5 节）。
type Task struct {
	ID             uuid.UUID
	ConversationID uuid.UUID
	ParentTaskID   *uuid.UUID
	UserID         uuid.UUID
	Goal           string
	Origin         TaskOrigin
	Source         []string
	DirectiveMsg   *uuid.UUID
	AllowedCaps    []string
	ToolsVersion   int
	Budget         json.RawMessage
	Used           json.RawMessage
	OutputSchema   json.RawMessage
	State          TaskState
	WaitingFor     *WaitingFor
	Error          *TaskError
	Result         json.RawMessage
	Artifacts      json.RawMessage
	SessionID      uuid.UUID
	UserRuntimeID  *uuid.UUID
	SnapshotNo     *int64
	Priority       int
	HeartbeatAt    *time.Time
	LeaseUntil     *time.Time
	EventSeq       int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
	ExpiresAt      *time.Time
}

// TaskEvent 是 agent_task_event 的一行（SSE 与时间线数据源）。
type TaskEvent struct {
	TaskID  uuid.UUID
	Seq     int64
	At      time.Time
	Type    string
	Payload json.RawMessage
}

// Checkpoint 是 agent_checkpoint 的一行：只保存可安全恢复的位置（回合 done 之后）。
type Checkpoint struct {
	ID         uuid.UUID
	TaskID     uuid.UUID
	TurnSeq    int
	Messages   json.RawMessage
	Blackboard json.RawMessage
	CreatedAt  time.Time
}

// BlackboardEntry 是 agent_blackboard 的一行（只增不改；version 递增，旧版本 superseded_by 指向新版本）。
type BlackboardEntry struct {
	ID              uuid.UUID
	UserID          uuid.UUID
	TaskID          uuid.UUID
	Key             string
	Kind            string
	Value           json.RawMessage
	Version         int
	CreatedByTaskID *uuid.UUID
	CreatedAt       time.Time
	SupersededBy    *uuid.UUID
}

// TaskTurnSummary、TaskEgressSummary 与 TaskDetail 是任务详情（platform.agent.task.get）的领域查询结果。
type TaskTurnSummary struct {
	Seq       int
	State     TurnState
	StartedAt time.Time
	EndedAt   *time.Time
}

type TaskEgressSummary struct {
	Host     string
	BytesOut int64
	BytesIn  int64
}

type TaskDetail struct {
	Task   *Task
	Turns  []TaskTurnSummary
	Egress []TaskEgressSummary
}

// CreateTaskInput 是内部创建任务（Assistant / 调度器）的输入。Origin 不由调用方给出：
// 按 Source（MessageSource 枚举）由服务端推导（只有唯一 console_input 才是 user_directive）。
// SessionID 指向运行时会话（第 20.3.2 节）：调用方若该对话已有未过期的活跃运行时则沿用其 session_id，
// 否则先创建运行时；UserRuntimeID 可选，给出时须与该用户、session_id 一致。
type CreateTaskInput struct {
	ConversationID uuid.UUID
	ParentTaskID   *uuid.UUID
	UserID         uuid.UUID
	Goal           string
	Source         []string
	DirectiveMsg   *uuid.UUID
	AllowedCaps    []string
	ToolsVersion   int
	Budget         json.RawMessage
	OutputSchema   json.RawMessage
	SessionID      uuid.UUID
	UserRuntimeID  *uuid.UUID
	SnapshotNo     *int64
	Priority       int
	ExpiresAt      *time.Time
}

// TransitionTaskInput 是一次状态迁移的输入（第 20.3.4 节）。
// LeaseUntil 仅用于 queued → running（调度器取到 + 拿到 lease）；Result / Artifacts 仅用于 → done。
type TransitionTaskInput struct {
	TaskID     uuid.UUID
	To         TaskState
	Trigger    TaskTrigger
	Reason     string
	Waiting    *WaitingFor
	Err        *TaskError
	Actor      *uuid.UUID
	LeaseUntil *time.Time
	Result     json.RawMessage
	Artifacts  json.RawMessage
}

// ResumeResult 是 blocked → 继续（ResumeTask）的结果：新任务状态、恢复计划与所用检查点。
type ResumeResult struct {
	Task       *Task
	Plan       ResumePlan
	Checkpoint *Checkpoint
}

// OrphanRecoveryResult 是崩溃恢复（RecoverOrphanTask）的结果。
type OrphanRecoveryResult struct {
	Task *Task
	Plan OrphanRecovery
}

// BeginTurnInput 开始一个回合：先记录（streaming）再执行（第 20.3.3、20.3.7 节）。
type BeginTurnInput struct {
	TaskID  uuid.UUID
	Request json.RawMessage
}

// CompleteTurnInput 完成一个回合。CheckpointMessages 非空时在同一事务中保存检查点（turn_seq = Seq），
// 保证「回合完成且结果已落库之后」才出现可恢复点；CheckpointBlackboard 为空时自动快照黑板投影。
type CompleteTurnInput struct {
	TaskID               uuid.UUID
	Seq                  int
	Response             json.RawMessage
	ToolCalls            []TurnToolCall
	Usage                json.RawMessage
	CheckpointMessages   json.RawMessage
	CheckpointBlackboard json.RawMessage
}

// FailTurnInput 把执行中的回合标记为 failed（模型调用失败等；无检查点）。
type FailTurnInput struct {
	TaskID    uuid.UUID
	Seq       int
	Response  json.RawMessage
	ToolCalls []TurnToolCall
	Usage     json.RawMessage
}

// SaveCheckpointInput 保存检查点；Blackboard 为空时自动快照当前黑板投影。
type SaveCheckpointInput struct {
	TaskID     uuid.UUID
	TurnSeq    int
	Messages   json.RawMessage
	Blackboard json.RawMessage
}

// BlackboardAppendInput 追加一条黑板条目（只增不改，版本自动递增）。
type BlackboardAppendInput struct {
	TaskID          uuid.UUID
	Key             string
	Kind            string
	Value           json.RawMessage
	CreatedByTaskID *uuid.UUID
}

// TaskListFilter 是任务列表过滤条件（调用方负责收窄 UserID：普通用户只能传本人）。
type TaskListFilter struct {
	UserID         *uuid.UUID
	ConversationID *uuid.UUID
	// ParentTaskID 给出时只列该任务的子任务；省略时只列主任务（子任务不单独出现在任务列表，ADR-469）。
	ParentTaskID *uuid.UUID
	State        TaskState
	Limit        int
	Cursor       string
}

// TaskListResult 是任务列表结果（created_at DESC, id DESC 分页）。
type TaskListResult struct {
	Items      []*Task
	NextCursor string
}

// 事件负载（agent_task_event.payload）。
type taskStateChangePayload struct {
	From    TaskState   `json:"from"`
	To      TaskState   `json:"to"`
	Trigger TaskTrigger `json:"trigger,omitempty"`
	// Result 仅在 → done 时给出（{summary}），供 SSE/时间线直接展示最终答复（审计/前端对齐）。
	Result            json.RawMessage `json:"result,omitempty"`
	Actor             *uuid.UUID      `json:"actor,omitempty"`
	Reason            string          `json:"reason,omitempty"`
	WaitingFor        *WaitingFor     `json:"waitingFor,omitempty"`
	Error             *TaskError      `json:"error,omitempty"`
	CheckpointTurnSeq *int            `json:"checkpointTurnSeq,omitempty"`
	ResumeFromTurn    *int            `json:"resumeFromTurn,omitempty"`
	Restarted         bool            `json:"restarted,omitempty"`
}

func (p *taskStateChangePayload) merge(extra *taskStateChangePayload) {
	if extra == nil {
		return
	}
	p.CheckpointTurnSeq = extra.CheckpointTurnSeq
	p.ResumeFromTurn = extra.ResumeFromTurn
	p.Restarted = extra.Restarted
}

type taskRecoveredPayload struct {
	From              TaskState `json:"from"`
	To                TaskState `json:"to"`
	ResolvedTurnSeq   int       `json:"resolvedTurnSeq,omitempty"`
	ResolvedCallIndex *int      `json:"resolvedCallIndex,omitempty"`
	ResolvedCallID    string    `json:"resolvedCallId,omitempty"`
}

// ---- 扫描与编码辅助 ----

func rawJSON(b []byte) json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	return json.RawMessage(append([]byte(nil), b...))
}

// jsonArg 把可空 jsonb 字段转为 SQL 参数（nil → NULL，否则以文本 + ::jsonb 写入）。
func jsonArg(raw json.RawMessage) any {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return string(raw)
}

// agentWrapErr 包装基础设施错误；对外错误（*contract.Error）原样返回，避免被 fmt.Errorf 包一层后丢失错误码。
func agentWrapErr(err error, format string, args ...any) error {
	if err == nil {
		return nil
	}
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce
	}
	return fmt.Errorf(format+": %w", append(args, err)...)
}

// mapTaskUniqueViolation 把 ux_task_session_executing 冲突映射为 conflict（第 20.3.6 节、ADR-201：同会话同时至多一个执行中任务）。
func mapTaskUniqueViolation(err error) error {
	if err == nil {
		return nil
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == pgerrcode.UniqueViolation && pe.ConstraintName == "ux_task_session_executing" {
		return contract.Errorf(contract.CodeConflict, "该会话已有任务正在执行，请稍候")
	}
	return err
}

const taskCols = `id, conversation_id, parent_task_id, user_id, goal, origin, source, directive_msg, allowed_caps,
tools_version, budget, used, output_schema, state, waiting_for, error, result, artifacts, session_id, user_runtime_id,
snapshot_no, priority, heartbeat_at, lease_until, event_seq, created_at, updated_at, expires_at`

func scanTask(row pgx.Row) (*Task, error) {
	var t Task
	var origin, state string
	var source, caps, budget, used, outputSchema, waiting, errRaw, result, artifacts []byte
	if err := row.Scan(&t.ID, &t.ConversationID, &t.ParentTaskID, &t.UserID, &t.Goal, &origin, &source, &t.DirectiveMsg,
		&caps, &t.ToolsVersion, &budget, &used, &outputSchema, &state, &waiting, &errRaw, &result, &artifacts,
		&t.SessionID, &t.UserRuntimeID, &t.SnapshotNo, &t.Priority, &t.HeartbeatAt, &t.LeaseUntil, &t.EventSeq,
		&t.CreatedAt, &t.UpdatedAt, &t.ExpiresAt); err != nil {
		return nil, err
	}
	t.Origin, t.State = TaskOrigin(origin), TaskState(state)
	t.Source, t.AllowedCaps = []string{}, []string{}
	if len(source) > 0 {
		if err := json.Unmarshal(source, &t.Source); err != nil {
			return nil, &taskCorruptError{fmt.Errorf("解析任务 source: %w", err)}
		}
	}
	if len(caps) > 0 {
		if err := json.Unmarshal(caps, &t.AllowedCaps); err != nil {
			return nil, &taskCorruptError{fmt.Errorf("解析任务 allowed_caps: %w", err)}
		}
	}
	t.Budget = rawJSON(budget)
	t.Used = rawJSON(used)
	t.OutputSchema = rawJSON(outputSchema)
	t.Result = rawJSON(result)
	t.Artifacts = rawJSON(artifacts)
	if len(waiting) > 0 {
		var w WaitingFor
		if err := json.Unmarshal(waiting, &w); err != nil {
			return nil, &taskCorruptError{fmt.Errorf("解析任务 waiting_for: %w", err)}
		}
		t.WaitingFor = &w
	}
	if len(errRaw) > 0 {
		var te TaskError
		if err := json.Unmarshal(errRaw, &te); err != nil {
			return nil, &taskCorruptError{fmt.Errorf("解析任务 error: %w", err)}
		}
		t.Error = &te
	}
	return &t, nil
}

// validateTaskBudget 校验 budget 为 JSON 对象，且已知字段类型/范围正确（未知字段保留，便于前向扩展）。
func validateTaskBudget(raw json.RawMessage) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return validationf("budget", reasonRequired, "budget 必填（如 {\"maxModelCalls\":8}）")
	}
	if !json.Valid(raw) {
		return validationf("budget", reasonInvalid, "budget 必须是合法 JSON")
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return validationf("budget", reasonInvalid, "budget 必须是 JSON 对象")
	}
	for _, k := range []string{"maxModelCalls", "maxTokens", "maxWrites"} {
		v, ok := m[k]
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			continue
		}
		var n int64
		if err := json.Unmarshal(v, &n); err != nil {
			return validationf("budget."+k, reasonInvalid, "budget.%s 必须是非负整数", k)
		}
		if n < 0 {
			return validationf("budget."+k, reasonInvalid, "budget.%s 不能为负", k)
		}
	}
	if v, ok := m["deadlineAt"]; ok && !bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return validationf("budget.deadlineAt", reasonInvalid, "budget.deadlineAt 必须是 RFC3339 时间")
		}
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return validationf("budget.deadlineAt", reasonInvalid, "budget.deadlineAt 必须是 RFC3339 时间")
		}
	}
	return nil
}

// normalize 校验并规整创建任务的输入（纯函数，不访问数据库）。
func (in *CreateTaskInput) normalize() error {
	if in.UserID == uuid.Nil {
		return validationf("userId", reasonRequired, "userId 必填")
	}
	if in.ConversationID == uuid.Nil {
		return validationf("conversationId", reasonRequired, "conversationId 必填")
	}
	if in.SessionID == uuid.Nil {
		return validationf("sessionId", reasonRequired, "sessionId 必填")
	}
	in.Goal = strings.TrimSpace(in.Goal)
	if in.Goal == "" {
		return validationf("goal", reasonRequired, "goal 不能为空")
	}
	if utf8.RuneCountInString(in.Goal) > maxTaskGoalLen {
		return validationf("goal", reasonInvalid, "goal 不得超过 %d 个字符", maxTaskGoalLen)
	}
	src, err := NormalizeSources(in.Source)
	if err != nil {
		return err
	}
	in.Source = src
	if _, err := DeriveOrigin(src); err != nil {
		return err
	}
	caps := make([]string, 0, len(in.AllowedCaps))
	for _, capID := range in.AllowedCaps {
		capID = strings.TrimSpace(capID)
		if capID == "" {
			return validationf("allowedCaps", reasonInvalid, "allowedCaps 不能包含空能力 ID")
		}
		if utf8.RuneCountInString(capID) > maxTaskCapLen {
			return validationf("allowedCaps", reasonInvalid, "allowedCaps 中的能力 ID 不得超过 %d 个字符", maxTaskCapLen)
		}
		if !slices.Contains(caps, capID) {
			caps = append(caps, capID)
		}
	}
	if len(caps) > maxTaskAllowedCaps {
		return validationf("allowedCaps", reasonInvalid, "allowedCaps 不得超过 %d 项", maxTaskAllowedCaps)
	}
	in.AllowedCaps = caps
	if in.ToolsVersion == 0 {
		in.ToolsVersion = 1
	}
	if in.ToolsVersion < 1 {
		return validationf("toolsVersion", reasonInvalid, "toolsVersion 必须 ≥ 1")
	}
	if err := validateTaskBudget(in.Budget); err != nil {
		return err
	}
	if len(in.OutputSchema) > 0 && !json.Valid(in.OutputSchema) {
		return validationf("outputSchema", reasonInvalid, "outputSchema 必须是合法 JSON")
	}
	if in.ParentTaskID != nil && *in.ParentTaskID == uuid.Nil {
		return validationf("parentTaskId", reasonInvalid, "parentTaskId 无效")
	}
	if in.DirectiveMsg != nil && *in.DirectiveMsg == uuid.Nil {
		return validationf("directiveMsg", reasonInvalid, "directiveMsg 无效")
	}
	if in.UserRuntimeID != nil && *in.UserRuntimeID == uuid.Nil {
		return validationf("userRuntimeId", reasonInvalid, "userRuntimeId 无效")
	}
	if in.SnapshotNo != nil && *in.SnapshotNo < 0 {
		return validationf("snapshotNo", reasonInvalid, "snapshotNo 不能为负")
	}
	return nil
}

// loadTaskTx 读取（并可锁定）任务；不存在返回 not_found。
func (s *Service) loadTaskTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*Task, error) {
	q := `SELECT ` + taskCols + ` FROM platform.agent_task WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	t, err := scanTask(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("任务")
	}
	if err != nil {
		return nil, fmt.Errorf("读取任务: %w", err)
	}
	return t, nil
}

const insertTaskSQL = `INSERT INTO platform.agent_task
(id, conversation_id, parent_task_id, user_id, goal, origin, source, directive_msg, allowed_caps, tools_version,
 budget, used, output_schema, state, session_id, user_runtime_id, snapshot_no, priority, event_seq, created_at, updated_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9::jsonb, $10, $11::jsonb, '{}'::jsonb, $12::jsonb, 'queued',
        $13, $14, $15, $16, 0, $17, $17, $18)`

// CreateTaskTx 在调用方事务中创建任务（供个人助理把会话消息与任务卡同事务写入，或测试准备）。
func (s *Service) CreateTaskTx(ctx context.Context, tx pgx.Tx, in CreateTaskInput) (*Task, error) {
	if err := in.normalize(); err != nil {
		return nil, err
	}
	now := s.d.Now()
	var convUser uuid.UUID
	err := tx.QueryRow(ctx, `SELECT user_id FROM platform.assistant_conversation WHERE id = $1`, in.ConversationID).Scan(&convUser)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, validationf("conversationId", reasonNotFound, "会话不存在")
	}
	if err != nil {
		return nil, fmt.Errorf("读取会话: %w", err)
	}
	if convUser != in.UserID {
		return nil, validationf("conversationId", reasonInvalid, "会话不属于该用户")
	}
	if in.ParentTaskID != nil {
		var parentUser uuid.UUID
		err := tx.QueryRow(ctx, `SELECT user_id FROM platform.agent_task WHERE id = $1`, *in.ParentTaskID).Scan(&parentUser)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, validationf("parentTaskId", reasonNotFound, "父任务不存在")
		}
		if err != nil {
			return nil, fmt.Errorf("读取父任务: %w", err)
		}
		if parentUser != in.UserID {
			return nil, validationf("parentTaskId", reasonInvalid, "父任务不属于该用户")
		}
	}
	if in.UserRuntimeID != nil {
		var rtUser, rtSession uuid.UUID
		err := tx.QueryRow(ctx, `SELECT user_id, session_id FROM platform.user_runtime WHERE id = $1`, *in.UserRuntimeID).Scan(&rtUser, &rtSession)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, validationf("userRuntimeId", reasonNotFound, "运行时不存在")
		}
		if err != nil {
			return nil, fmt.Errorf("读取运行时: %w", err)
		}
		if rtUser != in.UserID {
			return nil, validationf("userRuntimeId", reasonInvalid, "运行时属于其他用户")
		}
		if rtSession != in.SessionID {
			return nil, validationf("userRuntimeId", reasonInvalid, "运行时与任务的 sessionId 不一致")
		}
	}
	origin, err := DeriveOrigin(in.Source)
	if err != nil {
		return nil, err
	}
	sourceJSON, err := json.Marshal(in.Source)
	if err != nil {
		return nil, fmt.Errorf("编码 source: %w", err)
	}
	capsJSON, err := json.Marshal(in.AllowedCaps)
	if err != nil {
		return nil, fmt.Errorf("编码 allowed_caps: %w", err)
	}
	id := s.d.NewID()
	if _, err := tx.Exec(ctx, insertTaskSQL, id, in.ConversationID, in.ParentTaskID, in.UserID, in.Goal, string(origin),
		string(sourceJSON), in.DirectiveMsg, string(capsJSON), in.ToolsVersion, string(in.Budget), jsonArg(in.OutputSchema),
		in.SessionID, in.UserRuntimeID, in.SnapshotNo, in.Priority, now, in.ExpiresAt); err != nil {
		return nil, fmt.Errorf("写入任务: %w", err)
	}
	if origin == TaskOriginUserDirective { // 员工指令任务签发 GrantToken；子任务沿用主任务的令牌（第 20.4.5 节，ADR-476）
		if in.ParentTaskID != nil {
			if _, err := tx.Exec(ctx, agentGrantQ("grant_inherit"), id, *in.ParentTaskID); err != nil {
				return nil, fmt.Errorf("沿用主任务的授权令牌: %w", err)
			}
		} else if _, err := s.issueAgentGrantTx(ctx, tx, id, in.UserID, in.AllowedCaps, now); err != nil {
			return nil, err
		}
	}
	created, err := s.loadTaskTx(ctx, tx, id, false)
	if err != nil {
		return nil, err
	}
	if err := recordTaskStartTx(ctx, tx, created); err != nil { // 助理行为记录（21.17.2，ADR-476）
		return nil, err
	}
	return created, nil
}

// CreateTask 在独立平台事务中创建任务（第 20.3.2 节：state 初始为 queued，不写事件）。
func (s *Service) CreateTask(ctx context.Context, in CreateTaskInput) (*Task, error) {
	var out *Task
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.CreateTaskTx(ctx, tx, in)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// GetTask 读取任务；不存在返回 not_found。
func (s *Service) GetTask(ctx context.Context, taskID uuid.UUID) (*Task, error) {
	var out *Task
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.loadTaskTx(ctx, tx, taskID, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListTasks 按创建时间倒序分页列出任务（第 20.3 节）。过滤条件由调用方收窄（普通用户只能查本人）。
func (s *Service) ListTasks(ctx context.Context, f TaskListFilter) (*TaskListResult, error) {
	limit := f.Limit
	if limit == 0 {
		limit = defaultTaskListLimit
	}
	if limit < 1 || limit > maxTaskListLimit {
		return nil, validationf("limit", reasonInvalid, "limit 必须在 1–%d 之间", maxTaskListLimit)
	}
	if f.State != "" && !f.State.Valid() {
		return nil, validationf("state", reasonInvalid, "未知的任务状态 %q", f.State)
	}
	var curAt *time.Time
	var curID *uuid.UUID
	if f.Cursor != "" {
		t, id, err := decodeTimeCursor(f.Cursor)
		if err != nil {
			return nil, validationf("cursor", reasonInvalid, "cursor 无效")
		}
		curAt, curID = &t, &id
	}
	var stateArg any
	if f.State != "" {
		stateArg = string(f.State)
	} else {
		stateArg = ""
	}
	items := []*Task{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+taskCols+` FROM platform.agent_task
WHERE ($1::uuid IS NULL OR user_id = $1) AND ($2::uuid IS NULL OR conversation_id = $2) AND ($3 = '' OR state = $3)
  AND ($4::timestamptz IS NULL OR (created_at, id) < ($4, $5::uuid))
  AND (($7::uuid IS NULL AND parent_task_id IS NULL) OR parent_task_id = $7)
ORDER BY created_at DESC, id DESC LIMIT $6`, f.UserID, f.ConversationID, stateArg, curAt, curID, limit+1, f.ParentTaskID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanTask(rows)
			if err != nil {
				return err
			}
			items = append(items, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, agentWrapErr(err, "列出任务")
	}
	out := &TaskListResult{Items: items}
	if len(items) > limit {
		out.Items = items[:limit]
		last := out.Items[len(out.Items)-1]
		out.NextCursor = encodeTimeCursor(last.CreatedAt, last.ID)
	}
	return out, nil
}

// TaskDetail 读取任务的时间线回合摘要与按主机聚合的出网流量（第 10.13 节 get 的附加字段）。
func (s *Service) TaskDetail(ctx context.Context, taskID uuid.UUID) (*TaskDetail, error) {
	var out *TaskDetail
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, false)
		if err != nil {
			return err
		}
		turns := []TaskTurnSummary{}
		rows, err := tx.Query(ctx, `SELECT seq, state, started_at, ended_at FROM platform.agent_turn_record WHERE task_id = $1 ORDER BY seq ASC`, taskID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var ts TaskTurnSummary
			var st string
			if err := rows.Scan(&ts.Seq, &st, &ts.StartedAt, &ts.EndedAt); err != nil {
				rows.Close()
				return err
			}
			ts.State = TurnState(st)
			turns = append(turns, ts)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		egress := []TaskEgressSummary{}
		erows, err := tx.Query(ctx, `SELECT host, COALESCE(SUM(bytes_out), 0)::bigint, COALESCE(SUM(bytes_in), 0)::bigint
FROM platform.sandbox_egress WHERE task_id = $1 GROUP BY host ORDER BY host ASC`, taskID)
		if err != nil {
			return err
		}
		for erows.Next() {
			var eg TaskEgressSummary
			if err := erows.Scan(&eg.Host, &eg.BytesOut, &eg.BytesIn); err != nil {
				erows.Close()
				return err
			}
			egress = append(egress, eg)
		}
		erows.Close()
		if err := erows.Err(); err != nil {
			return err
		}
		out = &TaskDetail{Task: task, Turns: turns, Egress: egress}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ActiveTaskCountByUser 统计用户处于活跃执行状态（running / waiting_*）的任务数，与每用户 3 并行上限同口径；
// blocked 任务与定时唤醒等待（wait_until，ADR-473）不占并行执行槽位，也不阻塞同会话的新任务（ADR-201）。
// 供个人助理判定「已有 3 个运行中任务」的并行上限（第 20.3.4 节）。
func (s *Service) ActiveTaskCountByUser(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.agent_task
WHERE user_id = $1 AND parent_task_id IS NULL AND state IN ('running', 'waiting_user', 'waiting_approval', 'waiting_external')
  AND NOT (state = 'waiting_external' AND waiting_for->>'id' = 'timer')`, userID).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("统计活跃任务: %w", err)
	}
	return n, nil
}

// ConversationHasNonTerminalTask 报告会话是否还有非终态任务（state NOT IN done/failed/cancelled）。
// 删除 assistant_conversation 前必须检查（第 20.3.2 节：否则 ON DELETE CASCADE 会删掉运行中的任务）。
func (s *Service) ConversationHasNonTerminalTask(ctx context.Context, conversationID uuid.UUID) (bool, error) {
	var has bool
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM platform.agent_task
WHERE conversation_id = $1 AND state NOT IN ('done', 'failed', 'cancelled'))`, conversationID).Scan(&has)
	})
	if err != nil {
		return false, fmt.Errorf("检查会话的非终态任务: %w", err)
	}
	return has, nil
}

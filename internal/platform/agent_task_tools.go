package platform

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 任务工具（第 21.8.1 节，ADR-473）：
//   - spawn_task：派出一个独立的后台任务（同一对话、独立会话、priority 50 与定时任务相同）。它不是子任务：
//     不继承本任务的对话历史，不随本任务结束而取消，结果照常写回对话并通知员工；来源追加 scheduled，
//     写操作一律弹确认卡（第 21.8.2 节第三行）。派出的后台任务不能再派（只派一层），每个任务同时最多 3 个未结束的后台任务。
//   - task_status：查询本任务派出的后台任务或本任务子任务的状态与结论。
//   - wait_until：定时唤醒。任务进入 waiting_external（waiting_for.id = "timer"），到点由 ExpireWaitingTasks
//     追加【定时唤醒】消息并回到 running（无租约，等待领取）；最短 1 分钟，最长 7 天。定时等待不占员工的并行名额。
// 子任务（只读，ADR-469）不能使用这三个工具。

//go:embed agent_task_tools.sql
var agentTaskToolsSQLText string

var agentTaskToolsSQL = parseNamedSQL(agentTaskToolsSQLText)

func taskToolsQ(name string) string { return namedQ(agentTaskToolsSQL, "agent_task_tools.sql", name) }

const (
	AgentToolSpawnTask  = "spawn_task"
	AgentToolTaskStatus = "task_status"
	AgentToolWaitUntil  = "wait_until"

	// agentTimerWaitID 是定时唤醒时 waiting_for.id 的取值（waiting_external 的一种）。
	agentTimerWaitID = "timer"
	// MaxTimerWaitTTL 是 wait_until 的最长等待（第 21.8.1 节：≤ 7 天）。
	MaxTimerWaitTTL = 7 * 24 * time.Hour
	// minTimerWait 是 wait_until 的最短等待（维护扫描按秒级轮询，过短没有意义）。
	minTimerWait = time.Minute

	maxAgentSpawnedOpen  = 3
	maxAgentWaitReason   = 200
	agentTimerWakeMarker = "【定时唤醒】"
)

const (
	agentSpawnTaskSchema = `{"type":"object","additionalProperties":false,"required":["goal"],"properties":{` +
		`"title":{"type":"string","maxLength":40,"description":"给员工看的简短标题"},` +
		`"goal":{"type":"string","maxLength":4000,"description":"后台任务要完成的事，写完整：它看不到当前对话"}}}`
	agentTaskStatusSchema = `{"type":"object","additionalProperties":false,"required":["taskId"],"properties":{` +
		`"taskId":{"type":"string","format":"uuid","description":"spawn_task 返回的 taskId，或本任务子任务的 ID"}}}`
	agentWaitUntilSchema = `{"type":"object","additionalProperties":false,"properties":{` +
		`"at":{"type":"string","format":"date-time","description":"唤醒时间，带时区的 RFC 3339，例如 2026-12-20T09:00:00+08:00"},` +
		`"delaySeconds":{"type":"integer","minimum":60,"maximum":604800,"description":"多少秒后唤醒（60 秒到 7 天），与 at 二选一"},` +
		`"reason":{"type":"string","maxLength":200,"description":"在等什么，员工在任务卡上看到"}}}`
)

func agentTaskToolDefs() []AgentToolDef {
	return []AgentToolDef{
		{Name: AgentToolSpawnTask, Title: "派出后台任务", InputSchema: json.RawMessage(agentSpawnTaskSchema),
			Description: "把一件不需要马上得到结果、可以独立完成的事派成后台任务（例如整理一份长报表）。后台任务单独排队执行，" +
				"看不到当前对话，结果会写回对话并通知员工；它的写操作都要员工确认。返回 taskId，可用 task_status 查看进度。"},
		{Name: AgentToolTaskStatus, Title: "查看任务进度", InputSchema: json.RawMessage(agentTaskStatusSchema),
			Description: "查看 spawn_task 派出的后台任务（或本任务子任务）的状态与结论。"},
		{Name: AgentToolWaitUntil, Title: "定时等待", InputSchema: json.RawMessage(agentWaitUntilSchema),
			Description: "需要过一段时间再继续时调用（例如等对方回复、等数据更新）：本任务暂停，到点自动唤醒继续；最短 1 分钟，最长 7 天。" +
				"等待期间不占用员工的并行任务名额。"},
	}
}

const agentTaskToolsPrompt = "\n【后台与定时】不需要马上完成的独立工作可以用 spawn_task 派成后台任务，用 task_status 查看进度；" +
	"要等一段时间再继续时用 wait_until，到点会自动唤醒你。\n"

// agentSpawnSpec 是 spawn_task 的参数。
type agentSpawnSpec struct {
	Title string
	Goal  string
}

func agentParseSpawnTask(raw json.RawMessage) (agentSpawnSpec, error) {
	var in struct {
		Title string `json:"title"`
		Goal  string `json:"goal"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return agentSpawnSpec{}, validationf("goal", reasonInvalid, "参数不合法：%v", err)
	}
	sp := agentSpawnSpec{Title: strings.TrimSpace(in.Title), Goal: strings.TrimSpace(in.Goal)}
	if sp.Goal == "" {
		return agentSpawnSpec{}, validationf("goal", reasonRequired, "goal 不能为空")
	}
	if utf8.RuneCountInString(sp.Goal) > maxAgentSubtaskGoal {
		return agentSpawnSpec{}, validationf("goal", reasonInvalid, "goal 不得超过 %d 个字", maxAgentSubtaskGoal)
	}
	if sp.Title == "" {
		sp.Title = strings.SplitN(sp.Goal, "\n", 2)[0]
	}
	sp.Title = truncateAgentRunes(sp.Title, maxAgentSubtaskTitle)
	return sp, nil
}

// agentWaitSpec 是 wait_until 的参数（已换算为绝对时间）。
type agentWaitSpec struct {
	At     time.Time
	Reason string
}

func agentParseWaitUntil(raw json.RawMessage, now time.Time) (agentWaitSpec, error) {
	var in struct {
		At           string `json:"at"`
		DelaySeconds *int64 `json:"delaySeconds"`
		Reason       string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return agentWaitSpec{}, validationf("at", reasonInvalid, "参数不合法：%v", err)
	}
	in.At = strings.TrimSpace(in.At)
	var at time.Time
	switch {
	case in.At == "" && in.DelaySeconds == nil:
		return agentWaitSpec{}, validationf("at", reasonRequired, "at 或 delaySeconds 必须给出一个")
	case in.At != "" && in.DelaySeconds != nil:
		return agentWaitSpec{}, validationf("at", reasonInvalid, "at 与 delaySeconds 只能给出一个")
	case in.At != "":
		t, err := time.Parse(time.RFC3339, in.At)
		if err != nil {
			return agentWaitSpec{}, validationf("at", reasonInvalid, "at 必须是带时区的 RFC 3339 时间，例如 2026-12-20T09:00:00+08:00")
		}
		at = t.UTC()
	default:
		if *in.DelaySeconds > int64(MaxTimerWaitTTL/time.Second) {
			return agentWaitSpec{}, validationf("delaySeconds", reasonInvalid, "等待时间不能超过 7 天")
		}
		at = now.Add(time.Duration(*in.DelaySeconds) * time.Second)
	}
	if at.Sub(now) < minTimerWait {
		return agentWaitSpec{}, validationf("at", reasonInvalid, "等待时间至少 1 分钟")
	}
	if at.Sub(now) > MaxTimerWaitTTL {
		return agentWaitSpec{}, validationf("at", reasonInvalid, "等待时间不能超过 7 天")
	}
	return agentWaitSpec{At: at, Reason: truncateAgentRunes(strings.TrimSpace(in.Reason), maxAgentWaitReason)}, nil
}

func isAgentTaskTool(name string) bool {
	return name == AgentToolSpawnTask || name == AgentToolTaskStatus || name == AgentToolWaitUntil
}

// isContractErr 报告 err 是否为对外业务错误（可回灌模型）；其他错误按内部错误交给调用方。
func isContractErr(err error) bool {
	var ce *contract.Error
	return errors.As(err, &ce)
}

// agentTaskToolErr 把错误转成工具结果（业务语言，回灌模型）。
func agentTaskToolErr(err error) []byte {
	ce := contract.AsError(err)
	if ce == nil {
		ce = contract.Errorf(contract.CodeInternal, "操作失败，请稍后重试")
	}
	raw, _ := json.Marshal(map[string]any{"error": map[string]any{"code": string(ce.Code), "message": ce.Message}})
	return raw
}

// agentRunTaskTool 执行三个任务工具之一；wait 非 nil 表示本回合结束后进入定时等待。
// pos 是本回合检查点上下文的消息数（spawn_task 幂等键的位置部分）。
func (s *Service) agentRunTaskTool(ctx context.Context, cur *Task, call agentToolCall, pos int) (raw []byte, isErr bool, wait *WaitingFor, err error) {
	if call.InputError != "" {
		return agentTaskToolErr(validationf("input", reasonInvalid, "参数不合法：%s", call.InputError)), true, nil, nil
	}
	switch call.Name {
	case AgentToolSpawnTask:
		sp, perr := agentParseSpawnTask(call.Input)
		if perr != nil {
			return agentTaskToolErr(perr), true, nil, nil
		}
		t, serr := s.agentSpawnTask(ctx, cur, sp, agentSpawnKey(pos, sp))
		if serr != nil {
			if !isContractErr(serr) {
				return nil, false, nil, serr
			}
			return agentTaskToolErr(serr), true, nil, nil
		}
		raw, _ = json.Marshal(map[string]any{"taskId": t.ID.String(), "title": sp.Title, "state": t.State,
			"message": "已派出后台任务，它会单独排队执行，结果会写回对话并通知员工；需要时用 task_status 查看进度。"})
		return raw, false, nil, nil
	case AgentToolTaskStatus:
		var in struct {
			TaskID string `json:"taskId"`
		}
		_ = json.Unmarshal(call.Input, &in)
		out, serr := s.agentTaskStatus(ctx, cur, in.TaskID)
		if serr != nil {
			if !isContractErr(serr) {
				return nil, false, nil, serr
			}
			return agentTaskToolErr(serr), true, nil, nil
		}
		raw, _ = json.Marshal(out)
		return raw, false, nil, nil
	case AgentToolWaitUntil:
		now := s.d.Now()
		ws, perr := agentParseWaitUntil(call.Input, now)
		if perr != nil {
			return agentTaskToolErr(perr), true, nil, nil
		}
		raw, _ = json.Marshal(map[string]any{"status": "waiting", "wakeAt": ws.At.Format(time.RFC3339), "reason": ws.Reason,
			"message": "任务将暂停，到点后自动唤醒继续；在此之前不需要做别的。"})
		return raw, false, &WaitingFor{Type: WaitingExternal, ID: agentTimerWaitID, ExpiresAt: ws.At}, nil
	}
	return nil, false, nil, fmt.Errorf("未知的任务工具 %q", call.Name)
}

// agentSpawnKey 是 spawn_task 的幂等键（ADR-481）：派出位置 pos（本回合检查点上下文的消息数）+ 标题与目标的摘要。
// 派出事务提交后、工具结果落库前崩溃时，恢复从同一检查点重跑本回合，模型重新生成的工具调用 ID 不同，
// 但位置与目标相同：据此返回已派出的任务，不重复派出。同一回合内重复的同一派出也只派一次。
func agentSpawnKey(pos int, sp agentSpawnSpec) string {
	h := sha256.Sum256([]byte(sp.Title + "\x00" + sp.Goal))
	return strconv.Itoa(pos) + ":" + hex.EncodeToString(h[:16])
}

// agentSpawnTask 创建 spawn_task 的后台任务并记下派出关系（同一事务）；key 非空时按幂等键去重（ADR-481）。
func (s *Service) agentSpawnTask(ctx context.Context, parent *Task, sp agentSpawnSpec, key string) (*Task, error) {
	if isAgentSubtask(parent) {
		return nil, contract.Errorf(contract.CodeForbidden, "子任务不能派出后台任务")
	}
	sources, err := NormalizeSources(append(append([]string{}, parent.Source...), SourceScheduled))
	if err != nil {
		return nil, err
	}
	goal := sp.Goal
	if !strings.HasPrefix(goal, sp.Title) {
		goal = sp.Title + "\n" + goal
	}
	var out *Task
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var by *uuid.UUID
		if err := tx.QueryRow(ctx, taskToolsQ("task_spawned_by"), parent.ID).Scan(&by); err != nil {
			return fmt.Errorf("读取任务派出关系: %w", err)
		}
		if by != nil {
			return contract.Errorf(contract.CodeConflict, "后台任务不能再派出后台任务")
		}
		if key != "" {
			var prev uuid.UUID
			switch err := tx.QueryRow(ctx, taskToolsQ("task_spawn_by_key"), parent.ID, key).Scan(&prev); {
			case err == nil:
				t, err := s.loadTaskTx(ctx, tx, prev, false)
				if err != nil {
					return err
				}
				out = t
				return nil
			case !errors.Is(err, pgx.ErrNoRows):
				return fmt.Errorf("读取已派出的后台任务: %w", err)
			}
		}
		var open int
		if err := tx.QueryRow(ctx, taskToolsQ("task_spawned_open_count"), parent.ID).Scan(&open); err != nil {
			return fmt.Errorf("统计未结束的后台任务: %w", err)
		}
		if open >= maxAgentSpawnedOpen {
			return contract.Errorf(contract.CodeConflict, "本任务派出的后台任务还有 %d 个没有结束，最多同时 %d 个", open, maxAgentSpawnedOpen)
		}
		t, err := s.CreateTaskTx(ctx, tx, CreateTaskInput{
			ConversationID: parent.ConversationID, UserID: parent.UserID, Goal: goal, Source: sources,
			AllowedCaps: parent.AllowedCaps, ToolsVersion: parent.ToolsVersion, Budget: json.RawMessage(`{}`),
			SessionID: s.d.NewID(), Priority: routineTaskPriority,
		})
		if err != nil {
			return fmt.Errorf("创建后台任务: %w", err)
		}
		if _, err := tx.Exec(ctx, taskToolsQ("task_set_spawned_by"), t.ID, parent.ID, key); err != nil {
			return fmt.Errorf("记录派出关系: %w", err)
		}
		out = t
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// agentTaskStatus 返回本任务派出的后台任务 / 本任务子任务的状态；其他任务一律 not_found。
func (s *Service) agentTaskStatus(ctx context.Context, cur *Task, rawID string) (map[string]any, error) {
	id, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		return nil, validationf("taskId", reasonInvalid, "taskId 必须是 spawn_task 返回的任务 ID")
	}
	var visible bool
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, taskToolsQ("task_status_visible"), id, cur.UserID, cur.ID).Scan(&visible)
	}); err != nil {
		return nil, fmt.Errorf("检查任务可见性: %w", err)
	}
	if !visible {
		return nil, notFound("任务")
	}
	t, err := s.GetTask(ctx, id)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"taskId": t.ID.String(), "title": agentSubtaskTitle(t.Goal), "state": t.State,
		"updatedAt": t.UpdatedAt.UTC().Format(time.RFC3339)}
	if t.State.IsTerminal() || t.State == TaskBlocked {
		_, out["summary"] = agentSubtaskSummary(t)
	}
	if t.WaitingFor != nil {
		out["waiting"] = map[string]any{"type": t.WaitingFor.Type, "until": t.WaitingFor.ExpiresAt.UTC().Format(time.RFC3339)}
	}
	return out, nil
}

// agentSpawnedTaskOut 是任务详情中的一个派出的后台任务。
type agentSpawnedTaskOut struct {
	ID    uuid.UUID `json:"id"`
	Title string    `json:"title"`
	State TaskState `json:"state"`
}

// agentSpawnInfo 返回任务的派出方与它派出的后台任务（任务详情用）。
func (s *Service) agentSpawnInfo(ctx context.Context, taskID uuid.UUID) (*uuid.UUID, []agentSpawnedTaskOut, error) {
	var by *uuid.UUID
	var kids []agentSpawnedTaskOut
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, taskToolsQ("task_spawned_by"), taskID).Scan(&by); err != nil {
			return fmt.Errorf("读取任务派出关系: %w", err)
		}
		rows, err := tx.Query(ctx, taskToolsQ("task_spawned_list"), taskID)
		if err != nil {
			return fmt.Errorf("读取派出的后台任务: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var k agentSpawnedTaskOut
			var goal string
			if err := rows.Scan(&k.ID, &goal, &k.State); err != nil {
				return fmt.Errorf("读取派出的后台任务: %w", err)
			}
			k.Title = agentSubtaskTitle(goal)
			kids = append(kids, k)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	return by, kids, nil
}

// agentTaskIsSpawned 报告任务是否由 spawn_task 派出（这类任务不再下发 spawn_task）。
func (s *Service) agentTaskIsSpawned(ctx context.Context, taskID uuid.UUID) (bool, error) {
	var by *uuid.UUID
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, taskToolsQ("task_spawned_by"), taskID).Scan(&by)
	})
	if err != nil {
		return false, fmt.Errorf("读取任务派出关系: %w", err)
	}
	return by != nil, nil
}

// resumeWaitingWithMessageTx 在已锁定的等待任务上：把 text 作为用户消息追加到最新检查点，
// 顺延默认墙钟，并 waiting_* → running（wait_resolved，无租约，等待 worker 领取）。
func (s *Service) resumeWaitingWithMessageTx(ctx context.Context, tx pgx.Tx, task *Task, text string) error {
	cp, err := s.latestCheckpointTx(ctx, tx, task.ID)
	if err != nil {
		return err
	}
	if cp == nil {
		return contract.Errorf(contract.CodeConflict, "任务没有检查点，无法继续")
	}
	msgs, err := decodeAgentMessages(cp.Messages)
	if err != nil {
		return err
	}
	msgs = append(msgs, AgentMessage{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: text}}})
	now := s.d.Now()
	if _, err := s.saveCheckpointTx(ctx, tx, SaveCheckpointInput{TaskID: task.ID, TurnSeq: cp.TurnSeq, Messages: encodeAgentMessages(msgs)}, now); err != nil {
		return err
	}
	if err := s.extendDefaultAgentDeadlineTx(ctx, tx, task, now); err != nil {
		return err
	}
	_, err = s.transitionTaskTx(ctx, tx, task, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerWaitResolved}, nil)
	return err
}

// wakeTimerTaskTx 定时唤醒到点：追加【定时唤醒】消息并回到 running（由 expireWaitingTask 在行锁下调用）。
func (s *Service) wakeTimerTaskTx(ctx context.Context, tx pgx.Tx, task *Task) error {
	now := s.d.Now()
	text := agentTimerWakeMarker + "已到 wait_until 设定的时间（现在是 " + now.UTC().Format(time.RFC3339) + "），请继续任务。"
	return s.resumeWaitingWithMessageTx(ctx, tx, task, text)
}

// isTimerWait 报告任务是否在定时等待。
func isTimerWait(t *Task) bool {
	return t != nil && t.State == TaskWaitingExternal && t.WaitingFor != nil && t.WaitingFor.ID == agentTimerWaitID
}

// agentTaskToolDefsFor 返回本任务可用的任务工具定义（子任务不调用本函数）。
func (s *Service) agentTaskToolDefsFor(ctx context.Context, task *Task) ([]AgentToolDef, error) {
	defs := agentTaskToolDefs()
	spawned, err := s.agentTaskIsSpawned(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	if !spawned {
		return defs, nil
	}
	out := defs[:0:0]
	for _, d := range defs {
		if d.Name != AgentToolSpawnTask {
			out = append(out, d)
		}
	}
	return out, nil
}

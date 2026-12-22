package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 多智能体（第 20.3.10 节，ADR-155、ADR-469）：主助理用 spawn_subtasks 把可以并行的调查拆给子任务。
//   - 子任务只读：只带主任务允许能力中的查询类能力，以及查询、联网、读文件、知识库、记忆检索等只读元工具；
//     不能执行命令、写数据、询问员工、再派子任务。写操作仍由主任务按原有确认流程完成，子任务之间不会产生写冲突。
//   - 子任务不继承主任务的对话历史，只拿到 goal；彼此不对话。结论写入主任务的黑板（key = subtask:<子任务 ID>）。
//   - 主任务派出后进入 waiting_external（waiting_for.id = "subtasks"），全部子任务结束（完成 / 失败 / 取消 / 阻塞）后，
//     结论汇总为一条【子任务结果】消息追加到主任务检查点，主任务回到 running 等待领取。
//   - 子任务不占员工的并行任务名额（MaxActiveTasksPerUser），每个子任务用独立的 session_id，因此彼此并行；
//     总并发仍受 worker 并发上限约束。主任务进入终态时取消未结束的子任务。

const (
	// AgentToolSpawnSubtasks 是派出子任务的元工具。
	AgentToolSpawnSubtasks = "spawn_subtasks"
	// agentSubtasksWaitID 是主任务等待子任务时 waiting_for.id 的取值。
	agentSubtasksWaitID = "subtasks"
	// agentSubtasksWaitTTL 是主任务等待子任务的上限（子任务自身受单任务时长上限约束，通常远早于此结束）。
	agentSubtasksWaitTTL = 12 * time.Hour

	maxAgentSubtasks        = 5
	maxAgentSubtaskTitle    = 40
	maxAgentSubtaskGoal     = 4000
	maxAgentSubtaskSummary  = 8000
	agentSubtaskBlackboardK = "subtask_result"

	agentSubtaskMarker = "【子任务】"
	agentSubtaskResult = "【子任务结果】"
)

// agentSubtaskSpec 是 spawn_subtasks 的一项。
type agentSubtaskSpec struct {
	Title string `json:"title"`
	Goal  string `json:"goal"`
}

const agentSpawnSubtasksSchema = `{"type":"object","additionalProperties":false,"required":["tasks"],"properties":{` +
	`"tasks":{"type":"array","minItems":1,"maxItems":5,"items":{"type":"object","additionalProperties":false,"required":["goal"],"properties":{` +
	`"title":{"type":"string","maxLength":40,"description":"给员工看的简短标题，例如“查 A 公司回款”"},` +
	`"goal":{"type":"string","maxLength":4000,"description":"子任务要完成的事：写清楚要查什么、范围、需要带回哪些数字或结论。子任务看不到当前对话"}}}}}}`

func agentSpawnSubtasksToolDef() AgentToolDef {
	return AgentToolDef{
		Name:  AgentToolSpawnSubtasks,
		Title: "派出子任务",
		Description: "把可以同时进行、彼此独立的调查拆成 1–5 个子任务并行执行（例如分别查几家公司、几个系统、几份资料）。" +
			"子任务只能查询和阅读，不能修改数据、执行命令或询问员工；它们看不到当前对话，goal 要写完整。" +
			"派出后本任务会等待，全部子任务结束后它们的结论会以【子任务结果】交给你，再由你汇总或继续操作。只有一件事或步骤之间有先后依赖时不要用。",
		InputSchema: json.RawMessage(agentSpawnSubtasksSchema),
	}
}

const agentSpawnSubtasksPrompt = "\n【并行调查】任务里有两件以上互不依赖的查询或阅读（例如分别查几家客户、几个系统、几份资料、网上几个来源）时，" +
	"主动用 spawn_subtasks 一次派出最多 5 个只读子任务并行执行，不必等员工要求；每个子任务的 goal 写完整，并说明要用哪些工具。" +
	"结论会自动交回给你；修改数据、执行命令和询问员工仍由你自己完成。只有一件事或步骤之间有先后依赖时不要派。\n"

const agentSubtaskSystemPrompt = "\n" + agentSubtaskMarker + "你是主助理派出的子任务，只负责下面这一件调查：只能查询和阅读，不能修改数据、执行命令或询问员工。" +
	"查清楚后调用 finish，summary 写结论（关键数字、来源、查不到的部分）；结论会交给主助理，不会直接发给员工。\n"

// agentParseSpawnSubtasks 校验并规整 spawn_subtasks 的参数。
func agentParseSpawnSubtasks(raw json.RawMessage) ([]agentSubtaskSpec, error) {
	var in struct {
		Tasks []agentSubtaskSpec `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("参数不合法: %w", err)
	}
	if len(in.Tasks) < 1 || len(in.Tasks) > maxAgentSubtasks {
		return nil, fmt.Errorf("tasks 必须是 1–%d 个子任务", maxAgentSubtasks)
	}
	out := make([]agentSubtaskSpec, 0, len(in.Tasks))
	for i, t := range in.Tasks {
		t.Goal = strings.TrimSpace(t.Goal)
		t.Title = strings.TrimSpace(t.Title)
		if t.Goal == "" {
			return nil, fmt.Errorf("第 %d 个子任务的 goal 不能为空", i+1)
		}
		if utf8.RuneCountInString(t.Goal) > maxAgentSubtaskGoal {
			return nil, fmt.Errorf("第 %d 个子任务的 goal 不得超过 %d 个字", i+1, maxAgentSubtaskGoal)
		}
		if t.Title == "" {
			t.Title = truncateAgentRunes(strings.SplitN(t.Goal, "\n", 2)[0], maxAgentSubtaskTitle)
		}
		t.Title = truncateAgentRunes(t.Title, maxAgentSubtaskTitle)
		out = append(out, t)
	}
	return out, nil
}

// isAgentSubtask 报告任务是否为子任务。
func isAgentSubtask(t *Task) bool { return t != nil && t.ParentTaskID != nil }

// agentSubtaskMetaTools 是子任务可用的元工具（只读）。能力工具另由 allowed_caps（只含查询类）约束。
// bounded: 只读常量表，初始化后不再写入。
var agentSubtaskMetaTools = map[string]bool{
	AgentToolFinish: true, AgentToolLoadSkill: true, AgentToolUpdatePlan: true,
	AgentToolSearchCaps: true, AgentToolDescribeCap: true, AgentToolInvokeCap: true,
	AgentToolMemorySearch: true, AgentToolWebSearch: true, AgentToolWebFetch: true,
	AgentToolReadFile: true, AgentToolListFiles: true, AgentToolSearchFiles: true,
	AgentToolKBList: true, AgentToolKBSearch: true, AgentToolKBReadPage: true,
	// 浏览器只读工具（ADR-471）：查看标签页、读取、截图、等待；打开 / 点击 / 输入 / 选择 / 按键 / 滚动 / 后退 / 关闭与脚本不给子任务。
	AgentToolBrowserTabs: true, AgentToolBrowserRead: true, AgentToolBrowserScreenshot: true, AgentToolBrowserWait: true,
}

// agentSubtaskQueryInfos 只保留查询类能力：子任务的工具目录（直接下发与 search_capabilities / invoke_capability）都从这里来，
// 写操作因此既不可见也调不到（ADR-501）。
func agentSubtaskQueryInfos(infos []AgentToolInfo) []AgentToolInfo {
	out := make([]AgentToolInfo, 0, len(infos))
	for _, info := range infos {
		if info.Kind == contract.KindQuery {
			out = append(out, info)
		}
	}
	return out
}

// agentSubtaskToolAllowed 报告子任务能否调用该工具：只读元工具，或本回合可调用的能力（registry 再按 allowed_caps 校验）。
func agentSubtaskToolAllowed(name string, known map[string]AgentToolInfo) bool {
	if agentSubtaskMetaTools[name] {
		return true
	}
	info, ok := known[name]
	return ok && info.Kind == contract.KindQuery
}

// agentFilterSubtaskTools 去掉子任务不能用的工具定义。
func agentFilterSubtaskTools(defs []AgentToolDef, known map[string]AgentToolInfo) []AgentToolDef {
	out := defs[:0:0]
	for _, d := range defs {
		name := d.Name
		if d.CapabilityID != "" {
			name = d.CapabilityID
		}
		if agentSubtaskToolAllowed(name, known) || agentSubtaskToolAllowed(d.Name, known) {
			out = append(out, d)
		}
	}
	return out
}

// agentSubtaskGoal 把标题与目标合成子任务的 goal（标题放第一行，供汇总时显示）。
func agentSubtaskGoal(sp agentSubtaskSpec) string {
	return agentSubtaskMarker + sp.Title + "\n" + sp.Goal
}

// agentSubtaskTitle 从子任务 goal 取标题。
func agentSubtaskTitle(goal string) string {
	first := strings.SplitN(goal, "\n", 2)[0]
	return strings.TrimPrefix(first, agentSubtaskMarker)
}

// agentSpawnSubtasks 为主任务创建子任务（同一事务）：只带查询类能力，各用独立 session_id，状态 queued。
func (s *Service) agentSpawnSubtasks(ctx context.Context, parent *Task, specs []agentSubtaskSpec, known map[string]AgentToolInfo) ([]*Task, error) {
	caps := make([]string, 0, len(parent.AllowedCaps))
	for _, id := range parent.AllowedCaps {
		if id == "*" {
			// 主任务不限定范围（ADR-195）：子任务也不限定，运行时只给查询类能力（agentSubtaskQueryInfos，ADR-501）
			caps = []string{"*"}
			break
		}
		if info, ok := known[id]; ok && info.Kind == contract.KindQuery {
			caps = append(caps, id)
		}
	}
	out := make([]*Task, 0, len(specs))
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// 阻塞的子任务没有人会去继续，已按结束交回过（agentSubtaskSettled）：不挡下一轮，派下一轮时取消（ADR-507）。
		var running int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.agent_task WHERE parent_task_id = $1
AND state NOT IN ('done','failed','cancelled','blocked')`, parent.ID).Scan(&running); err != nil {
			return fmt.Errorf("统计未结束的子任务: %w", err)
		}
		if running > 0 {
			return contract.Errorf(contract.CodeConflict, "还有 %d 个子任务没有结束，不能再派", running)
		}
		if err := s.cancelChildrenTx(ctx, tx, parent.ID, `state = 'blocked'`, "已派出下一轮子任务"); err != nil {
			return err
		}
		round := s.d.Now() // 同一轮的子任务 created_at 相同：交回结论时只看最新一轮（ADR-507）
		var ids []uuid.UUID
		for _, sp := range specs {
			pid := parent.ID
			t, err := s.CreateTaskTx(ctx, tx, CreateTaskInput{
				ConversationID: parent.ConversationID, ParentTaskID: &pid, UserID: parent.UserID,
				Goal: agentSubtaskGoal(sp), Source: parent.Source, AllowedCaps: caps, ToolsVersion: parent.ToolsVersion,
				Budget: json.RawMessage(`{}`), SessionID: s.d.NewID(), Priority: parent.Priority,
			})
			if err != nil {
				return fmt.Errorf("创建子任务: %w", err)
			}
			out = append(out, t)
			ids = append(ids, t.ID)
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET created_at = $2 WHERE id = ANY($1)`, ids, round); err != nil {
			return fmt.Errorf("标记子任务轮次: %w", err)
		}
		for _, t := range out {
			t.CreatedAt = round
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// agentSubtaskSummary 取子任务的结论文本（done 取 result.summary；其他终态取错误说明）。
func agentSubtaskSummary(t *Task) (string, string) {
	switch t.State {
	case TaskDone:
		var r struct {
			Summary string `json:"summary"`
		}
		_ = json.Unmarshal(t.Result, &r)
		if strings.TrimSpace(r.Summary) == "" {
			return "完成", "（没有写结论）"
		}
		return "完成", truncateAgentRunes(r.Summary, maxAgentSubtaskSummary)
	case TaskCancelled:
		return "已取消", "子任务被取消，没有结论"
	default:
		msg := "子任务没有完成"
		if t.Error != nil && t.Error.Message != "" {
			msg = t.Error.Message
		}
		return "失败", msg
	}
}

// agentSubtaskSettled 报告子任务是否已结束（终态或阻塞：阻塞的子任务没有人会去继续，按失败交回主任务）。
func agentSubtaskSettled(st TaskState) bool {
	return st.IsTerminal() || st == TaskBlocked
}

// afterSubtaskStateTx 在子任务状态变化的同一事务内：结束时把结论写入主任务黑板；本轮全部结束且主任务在等时唤醒主任务。
// 主任务已结束或阻塞而子任务还没结束时（取消主任务时子任务行正被别的事务锁着而跳过，ADR-507），取消子任务自己。
func (s *Service) afterSubtaskStateTx(ctx context.Context, tx pgx.Tx, child *Task) error {
	if !isAgentSubtask(child) {
		return nil
	}
	if !agentSubtaskSettled(child.State) {
		var pst TaskState
		err := tx.QueryRow(ctx, `SELECT state FROM platform.agent_task WHERE id = $1`, *child.ParentTaskID).Scan(&pst)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取主任务状态: %w", err)
		}
		if pst.IsTerminal() || pst == TaskBlocked {
			_, err := s.transitionTaskTx(ctx, tx, child, TransitionTaskInput{TaskID: child.ID, To: TaskCancelled, Trigger: TriggerCancel,
				Reason: "主任务已结束"}, nil)
			return err
		}
		return nil
	}
	parent, err := s.loadTaskTx(ctx, tx, *child.ParentTaskID, true)
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
			return nil
		}
		return err
	}
	status, summary := agentSubtaskSummary(child)
	val, _ := json.Marshal(map[string]any{"taskId": child.ID.String(), "title": agentSubtaskTitle(child.Goal), "status": status, "summary": summary})
	cid := child.ID
	if _, err := s.appendBlackboardTx(ctx, tx, BlackboardAppendInput{TaskID: parent.ID, Key: "subtask:" + child.ID.String(),
		Kind: agentSubtaskBlackboardK, Value: val, CreatedByTaskID: &cid}); err != nil {
		return fmt.Errorf("写子任务结论: %w", err)
	}
	return s.deliverSubtaskResultsTx(ctx, tx, parent)
}

// agentSubtasksAfterWait 在主任务因派出子任务转入等待之后补查（ADR-507）：子任务在独立事务里创建，可能在主任务
// 进入等待之前就全部结束（同一回合里还有较慢的工具调用），那时没有人唤醒主任务。
func (s *Service) agentSubtasksAfterWait(ctx context.Context, taskID uuid.UUID) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		parent, err := s.loadTaskTx(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		return s.deliverSubtaskResultsTx(ctx, tx, parent)
	})
}

// deliverSubtaskResultsTx 在已锁定主任务行的事务内：主任务正在等子任务、且最新一轮子任务都已结束时，
// 把本轮结论作为【子任务结果】交给主任务并唤醒它。只交回最新一轮（同一轮 created_at 相同），旧轮次的结论已经交回过。
func (s *Service) deliverSubtaskResultsTx(ctx context.Context, tx pgx.Tx, parent *Task) error {
	if parent.State != TaskWaitingExternal || parent.WaitingFor == nil || parent.WaitingFor.ID != agentSubtasksWaitID {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT `+taskCols+` FROM platform.agent_task WHERE parent_task_id = $1
AND created_at = (SELECT max(created_at) FROM platform.agent_task WHERE parent_task_id = $1) ORDER BY id`, parent.ID)
	if err != nil {
		return fmt.Errorf("读取子任务: %w", err)
	}
	var kids []*Task
	for rows.Next() {
		k, err := scanTask(rows)
		if err != nil {
			rows.Close()
			return err
		}
		kids = append(kids, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(kids) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString(agentSubtaskResult + "全部子任务已结束，结论如下（子任务只做了查询；需要修改数据请你自己完成）：\n")
	for i, k := range kids {
		if !agentSubtaskSettled(k.State) {
			return nil // 还有子任务在跑
		}
		st, sum := agentSubtaskSummary(k)
		fmt.Fprintf(&b, "\n%d. %s（%s）\n%s\n", i+1, agentSubtaskTitle(k.Goal), st, sum)
	}
	cp, err := s.latestCheckpointTx(ctx, tx, parent.ID)
	if err != nil {
		return err
	}
	if cp == nil {
		return contract.Errorf(contract.CodeConflict, "主任务没有检查点，无法交回子任务结果")
	}
	msgs, err := decodeAgentMessages(cp.Messages)
	if err != nil {
		return err
	}
	msgs = append(msgs, AgentMessage{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: b.String()}}})
	now := s.d.Now()
	if _, err := s.saveCheckpointTx(ctx, tx, SaveCheckpointInput{TaskID: parent.ID, TurnSeq: cp.TurnSeq, Messages: encodeAgentMessages(msgs)}, now); err != nil {
		return err
	}
	if err := s.extendDefaultAgentDeadlineTx(ctx, tx, parent, now); err != nil {
		return err
	}
	_, err = s.transitionTaskTx(ctx, tx, parent, TransitionTaskInput{TaskID: parent.ID, To: TaskRunning, Trigger: TriggerWaitResolved}, nil)
	return err
}

// cancelSubtasksTx 在主任务进入终态或阻塞的同一事务内取消未结束的子任务（阻塞：主任务不会再收子任务结论，
// 子任务继续跑只会消耗额度，ADR-507）。
func (s *Service) cancelSubtasksTx(ctx context.Context, tx pgx.Tx, parent *Task) error {
	reason := "主任务已结束"
	if parent.State == TaskBlocked {
		reason = "主任务已停下"
	}
	return s.cancelChildrenTx(ctx, tx, parent.ID, `state NOT IN ('done','failed','cancelled')`, reason)
}

// cancelChildrenTx 取消符合条件的子任务。子任务行用 SKIP LOCKED 加锁（ADR-507）：本事务已锁着主任务，子任务结束时
// 先锁子任务再锁主任务，等子任务的锁会互相等待而死锁；被跳过的子任务在它自己的流转里发现主任务已结束而取消自己
// （afterSubtaskStateTx）。
func (s *Service) cancelChildrenTx(ctx context.Context, tx pgx.Tx, parentID uuid.UUID, cond, reason string) error {
	rows, err := tx.Query(ctx, `SELECT id FROM platform.agent_task WHERE parent_task_id = $1
AND `+cond+` ORDER BY id FOR UPDATE SKIP LOCKED`, parentID)
	if err != nil {
		return fmt.Errorf("查找要取消的子任务: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return fmt.Errorf("读取要取消的子任务: %w", err)
	}
	for _, id := range ids {
		k, err := s.loadTaskTx(ctx, tx, id, false)
		if err != nil {
			return err
		}
		if _, err := s.transitionTaskTx(ctx, tx, k, TransitionTaskInput{TaskID: id, To: TaskCancelled, Trigger: TriggerCancel,
			Reason: reason}, nil); err != nil {
			return fmt.Errorf("取消子任务: %w", err)
		}
		// 子任务不执行命令，没有需要在提交后终止的进程（afterTaskCancelled 不必调用）。
	}
	return nil
}

package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Agent 任务能力（第 10.13 节 platform.agent.task.list / get / cancel / resume，第 20.3 节）与示例。
// 任务创建能力尚未在 10.13 设计，不对外暴露：由内部领域 API CreateTask / CreateTaskTx 承担
// （个人助理在 platform.assistant.personal.chat 中创建任务，本文件不提供 platform.agent.task.create）。
//
// 已接入：platform/specs.go 的 Specs() 加入 s.agentTaskSpecs()；platform/authz.go 的 requirements
// 为四个能力登记 RequireLoggedIn（本人数据在 handler 收窄）；契约测试 seedExamples 调用
// e.seedAgentTaskExamples(t)（agent_task_examples_test.go）。

// 示例使用的固定任务 ID（与 agent_task_examples_test.go 的种子数据对应）。
const (
	agentTaskExampleConversation = "0193a5c0-0000-7000-8000-00000000e010"
	agentTaskExampleDone         = "0193a5c0-0000-7000-8000-00000000e001"
	agentTaskExampleBlocked      = "0193a5c0-0000-7000-8000-00000000e002"
	agentTaskExampleQueued       = "0193a5c0-0000-7000-8000-00000000e003"
	agentTaskExampleWaiting      = "0193a5c0-0000-7000-8000-00000000e004"
	agentTaskExampleEffect       = "0193a5c0-0000-7000-8000-00000000e005" // blocked：沙箱命令执行中断、结果未知
)

const (
	agentTaskStateEnum     = `{"type":"string","enum":["queued","running","waiting_user","waiting_approval","waiting_external","blocked","done","failed","cancelled"]}`
	agentTaskOriginEnum    = `{"type":"string","enum":["user_directive","autonomous"]}`
	agentTaskTurnStateEnum = `{"type":"string","enum":["pending","streaming","done","failed"]}`
	agentTaskErrorSchema   = `{"type":["object","null"],"properties":{"reason":{"type":"string"},"message":{"type":"string"}},"required":["reason"]}`
)

// agentTaskItemOut 是 platform.agent.task.list 的项（10.13 行字段）。
type agentTaskItemOut struct {
	ID             uuid.UUID   `json:"id"`
	ConversationID uuid.UUID   `json:"conversationId"`
	Goal           string      `json:"goal"`
	State          TaskState   `json:"state"`
	Origin         TaskOrigin  `json:"origin"`
	CreatedAt      time.Time   `json:"createdAt"`
	UpdatedAt      time.Time   `json:"updatedAt"`
	Error          *TaskError  `json:"error"`
	WaitingFor     *WaitingFor `json:"-"`
	// WaitKind 是等待中任务在等什么（U12，ADR-366）：question 回答问题 / command 允许命令 / browser 允许网站 /
	// form 填表 / confirm 确认操作 / approval 等他人审批 / external 等外部结果；不在等待时省略。
	WaitKind string `json:"waitKind,omitempty"`
	// ContentHidden：平台管理员查看他人任务时为 true，只给元数据（21.17.1，ADR-476）。
	ContentHidden bool `json:"contentHidden,omitempty"`
}

// agentTaskTurnOut 是 get 的 turns 项：{seq, state, startedAt, endedAt}。
type agentTaskTurnOut struct {
	Seq       int        `json:"seq"`
	State     TurnState  `json:"state"`
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt"`
}

// agentTaskEgressOut 是 get 的 egress 项：按主机聚合的沙箱出网流量（第 20.2.6 节）。
type agentTaskEgressOut struct {
	Host     string `json:"host"`
	BytesOut int64  `json:"bytesOut"`
	BytesIn  int64  `json:"bytesIn"`
}

// agentTaskDetailOut 是 platform.agent.task.get 的输出：list 项 + turns、artifacts、egress。
type agentTaskDetailOut struct {
	agentTaskItemOut
	Turns     []agentTaskTurnOut   `json:"turns"`
	Artifacts json.RawMessage      `json:"artifacts"`
	Egress    []agentTaskEgressOut `json:"egress"`
	// Result 是任务终态结果（done 时含 summary；其他状态为 null）；WaitingFor 仅等待中任务给出（含 expiresAt/ttl）。
	Result     json.RawMessage `json:"result"`
	WaitingFor *WaitingFor     `json:"waitingFor,omitempty"`
	// PendingEffects 仅 blocked 任务给出：执行中断、结果未知的操作（命令原文与中断前已记录的输出），
	// 员工经 platform.agent.task.resolve_effect 选择重新执行或跳过（ADR-199）。
	PendingEffects []PendingEffect `json:"pendingEffects,omitempty"`
	// Subtasks 是本任务派出的子任务（ADR-469）：标题、状态与结论；没有子任务时省略。
	Subtasks []agentSubtaskOut `json:"subtasks,omitempty"`
	// SpawnedBy / SpawnedTasks 是 spawn_task 的派出关系（ADR-473）：派出本任务的任务 ID、本任务派出的后台任务。
	SpawnedBy    *uuid.UUID            `json:"spawnedBy,omitempty"`
	SpawnedTasks []agentSpawnedTaskOut `json:"spawnedTasks,omitempty"`
	// Grant / ShellJobs 是任务卡的附加信息（ADR-481）：操作授权状态（没有令牌时省略）与后台命令（没有时省略）。
	Grant     *agentTaskGrantOut `json:"grant,omitempty"`
	ShellJobs []agentShellJobOut `json:"shellJobs,omitempty"`
}

// agentSubtaskOut 是 get 输出中的一个子任务。
type agentSubtaskOut struct {
	ID      uuid.UUID `json:"id"`
	Title   string    `json:"title"`
	State   TaskState `json:"state"`
	Summary string    `json:"summary,omitempty"`
}

// agentTaskTransitionOut 是 cancel / resume 的输出：{taskId, state}。
type agentTaskTransitionOut struct {
	TaskID uuid.UUID `json:"taskId"`
	State  TaskState `json:"state"`
}

func agentTaskItemOf(t *Task) agentTaskItemOut {
	return agentTaskItemOut{
		ID: t.ID, ConversationID: t.ConversationID, Goal: t.Goal, State: t.State, Origin: t.Origin,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, Error: t.Error, WaitKind: agentTaskWaitKind(t),
	}
}

// agentTaskItemMetadata 去掉列表项中的内容（目标原文、错误说明），只留元数据（21.17.1，ADR-476）。
func agentTaskItemMetadata(it agentTaskItemOut) agentTaskItemOut {
	it.Goal, it.ContentHidden = "", true
	if it.Error != nil {
		it.Error = &TaskError{Reason: it.Error.Reason} // 原因键是元数据；说明可能引用任务内容
	}
	return it
}

// agentTaskDetailMetadata 是管理员读他人任务时的详情：状态、来源、时间、回合摘要与出网主机；
// 目标、结果、产物、等待内容、中断的操作与子任务标题都不返回（21.17.1，ADR-476）。
func agentTaskDetailMetadata(detail *TaskDetail) agentTaskDetailOut {
	out := agentTaskDetailOut{
		agentTaskItemOut: agentTaskItemMetadata(agentTaskItemOf(detail.Task)),
		Turns:            make([]agentTaskTurnOut, 0, len(detail.Turns)),
		Egress:           make([]agentTaskEgressOut, 0, len(detail.Egress)),
	}
	for _, t := range detail.Turns {
		out.Turns = append(out.Turns, agentTaskTurnOut(t))
	}
	for _, e := range detail.Egress {
		out.Egress = append(out.Egress, agentTaskEgressOut(e))
	}
	return out
}

// agentTaskWaitKind 按等待对象区分等待类型（任务中心据此显示 "等你回答" / "等你允许命令" 等，U12）。
func agentTaskWaitKind(t *Task) string {
	if !t.State.IsWaiting() {
		return ""
	}
	w := t.WaitingFor
	if w == nil {
		if t.State == TaskWaitingUser {
			return "question"
		}
		if t.State == TaskWaitingApproval {
			return "confirm"
		}
		return "external"
	}
	switch w.Type {
	case WaitingUser:
		switch {
		case strings.HasPrefix(w.ID, agentBashApprovePrefix):
			return "command"
		case strings.HasPrefix(w.ID, agentBrowserGrantPrefix):
			return "browser"
		case strings.HasPrefix(w.ID, "form_"):
			return "form"
		}
		return "question"
	case WaitingConfirmation:
		return "confirm"
	case WaitingApproval:
		if w.ID == "pending" {
			return "confirm"
		}
		return "approval"
	}
	return "external"
}

func (s *Service) agentTaskSpecs() []contract.CapabilitySpec {
	itemProps := `"id":` + uuidType + `,"conversationId":` + uuidType + `,"goal":{"type":"string"},"state":` + agentTaskStateEnum +
		`,"origin":` + agentTaskOriginEnum + `,"createdAt":` + dateTime + `,"updatedAt":` + dateTime + `,"error":` + agentTaskErrorSchema +
		`,"waitKind":{"type":"string","enum":["question","command","browser","form","confirm","approval","external"]}` +
		`,"contentHidden":{"type":"boolean","description":"true=平台管理员查看他人任务，只给元数据（目标、结果、产物、等待内容不返回，ADR-476）"}`
	itemOut := outSchema(itemProps, "id", "conversationId", "goal", "state", "origin", "createdAt", "updatedAt")
	turnOut := outSchema(`"seq":{"type":"integer"},"state":`+agentTaskTurnStateEnum+`,"startedAt":`+dateTime+`,"endedAt":`+nullDateStr,
		"seq", "state", "startedAt")
	egressOut := outSchema(`"host":{"type":"string"},"bytesOut":{"type":"integer"},"bytesIn":{"type":"integer"}`, "host", "bytesOut", "bytesIn")
	detailOut := outSchema(itemProps+`,"turns":{"type":"array","items":`+turnOut+`},`+
		`"artifacts":{"type":["array","null"],"items":{"type":"object"}},`+
		`"egress":{"type":"array","items":`+egressOut+`},`+
		`"result":{"type":["object","null"]},"waitingFor":{"type":["object","null"]},`+
		`"subtasks":{"type":"array","description":"派出的子任务（ADR-469）","items":{"type":"object","properties":{"id":{"type":"string"},"title":{"type":"string"},"state":{"type":"string"},"summary":{"type":"string"}},"required":["id","title","state"]}},`+
		`"spawnedBy":{"type":"string","description":"派出本任务的任务 ID（spawn_task，ADR-473）"},`+
		`"spawnedTasks":{"type":"array","description":"本任务派出的后台任务（ADR-473）","items":{"type":"object","properties":{"id":{"type":"string"},"title":{"type":"string"},"state":{"type":"string"}},"required":["id","title","state"]}},`+
		`"grant":{"type":"object","description":"操作授权（GrantToken，ADR-476/481）：active=未撤销且未过期；没有令牌时省略","properties":{"active":{"type":"boolean"},"expiresAt":`+dateTime+`,"revokedAt":`+dateTime+`},"required":["active","expiresAt"]},`+
		`"shellJobs":{"type":"array","description":"后台命令（shell_exec，ADR-473/481），按启动顺序最近 20 个","items":{"type":"object","properties":{"execId":{"type":"string"},"command":{"type":"string"},"description":{"type":"string"},"wait":{"type":"boolean"},"status":{"type":"string","enum":["running","done","killed","lost"]},"startedAt":`+dateTime+`,"deadlineAt":`+dateTime+`,"endedAt":`+dateTime+`},"required":["execId","command","wait","status","startedAt","deadlineAt"]}}`,
		"id", "conversationId", "goal", "state", "origin", "createdAt", "updatedAt", "turns", "egress", "result")

	list := querySpec("platform.agent.task.list", "我的任务",
		"列出任务卡（Agent 任务），新的在前。普通用户只能看到本人的任务；平台管理员可查看全部，并用 userId 筛选，"+
			"他人的任务只有元数据（goal 为空、contentHidden=true，ADR-476）。"+
			"可按会话 conversationId 与状态 state 过滤，用 nextCursor 翻页。",
		prop("userId", uuidType)+","+prop("conversationId", uuidType)+","+prop("state", agentTaskStateEnum)+","+
			prop("limit", `{"type":"integer","minimum":1,"maximum":100,"default":20}`)+","+prop("cursor", `{"type":"string","maxLength":200}`),
		outSchema(`"items":{"type":"array","items":`+itemOut+`},"nextCursor":{"type":"string"}`, "items"), s.agentTaskList,
		ex("我的任务", `{}`, `{"items":[{"id":"`+agentTaskExampleDone+`","conversationId":"`+agentTaskExampleConversation+
			`","goal":"整理上季度合同并发给法务","state":"done","origin":"user_directive","createdAt":"2026-12-14T09:00:00Z","updatedAt":"2026-12-14T09:05:00Z","error":null}]}`),
		ex("已阻塞的任务", `{"state":"blocked"}`, ""))

	get := querySpec("platform.agent.task.get", "任务详情",
		"读取任务卡的状态、时间线与产出物：turns 为回合摘要（seq / state / startedAt / endedAt），artifacts 为任务产物，"+
			"egress 为按主机聚合的沙箱出网流量与字节数，result 为终态结果（done 时含 summary），waitingFor 为等待信息（仅等待中）。"+
			"只能读取本人的任务；平台管理员读他人任务只得到元数据（状态、来源、时间、回合摘要、出网主机；goal 为空、"+
			"result / artifacts / waitingFor / 子任务不返回，contentHidden=true，ADR-476）。",
		prop("taskId", uuidType), detailOut, s.agentTaskGet,
		ex("查看已完成任务", `{"taskId":"`+agentTaskExampleDone+`"}`,
			`{"id":"`+agentTaskExampleDone+`","conversationId":"`+agentTaskExampleConversation+
				`","goal":"整理上季度合同并发给法务","state":"done","origin":"user_directive","createdAt":"2026-12-14T09:00:00Z","updatedAt":"2026-12-14T09:05:00Z","error":null,`+
				`"turns":[{"seq":1,"state":"done","startedAt":"2026-12-14T09:00:00Z","endedAt":"2026-12-14T09:01:00Z"},{"seq":2,"state":"done","startedAt":"2026-12-14T09:01:00Z","endedAt":"2026-12-14T09:05:00Z"}],`+
				`"artifacts":[{"kind":"file","name":"contracts.xlsx","bytes":2048,"sha256":"abc123"}],"egress":[{"host":"api.example.com","bytesOut":300,"bytesIn":110}],"result":{"summary":"已整理 12 份合同并发给法务"}}`))
	get.Input = json.RawMessage(objSchema(prop("taskId", uuidType), "taskId"))

	transitionOut := outSchema(`"taskId":`+uuidType+`,"state":`+agentTaskStateEnum, "taskId", "state")
	cancel := mutationSpec("platform.agent.task.cancel", "取消任务",
		"停止任务卡：任意非终态（queued / running / waiting_* / blocked）→ cancelled；沙箱进程组回收由调度器/运行时完成。"+
			"终态（done / failed / cancelled）不可逆，返回 conflict。只能取消本人的任务（平台管理员不限）。",
		contract.RiskMedium, true, prop("taskId", uuidType), transitionOut, []string{"taskId"}, s.agentTaskCancel,
		ex("取消排队中的任务", `{"taskId":"`+agentTaskExampleQueued+`"}`, `{"taskId":"`+agentTaskExampleQueued+`","state":"cancelled"}`))
	cancel.Scopes = []string{"platform:write"} // 自助类（第 8.2 节）
	// 任务控制（取消/继续/回答）只能由人发起：AI/自动化通道不得代替用户控制同用户任务（审计第十轮 H2）。
	cancel.Authorize = agentTaskHumanControlAuthorize("AI 或自动化通道不能代替用户取消任务")

	resume := mutationSpec("platform.agent.task.resume", "继续任务",
		"继续已阻塞（blocked）的任务：取最新检查点，从下一回合继续；尚无检查点时退回队列重头开始。"+
			"若存在有副作用且结果未记录的回合，不会自动重做并返回 conflict。"+
			"acknowledgeEffects=true 用于用户确认“已记录的副作用结果无误后继续”：把检查点之后未完成但副作用结果已记录的回合写入检查点（assistant tool_use 与 tool_result 成对）后继续；仍有未决副作用或缺少模型响应时返回 conflict。"+
			"仅 blocked 可继续；只能继续本人的任务（平台管理员不限）。",
		contract.RiskLow, false, prop("taskId", uuidType)+","+
			prop("acknowledgeEffects", `{"type":"boolean","description":"true=用户已确认检查点之后已记录的副作用结果，允许写入检查点后继续（默认 false）"}`),
		transitionOut, []string{"taskId"}, s.agentTaskResume,
		ex("继续阻塞的任务", `{"taskId":"`+agentTaskExampleBlocked+`"}`, `{"taskId":"`+agentTaskExampleBlocked+`","state":"running"}`))
	resume.Scopes = []string{"platform:write"} // 自助类（第 8.2 节）
	// 审计第十轮 H2：Agent 可经工具集找到本人 blocked 任务并自行 acknowledgeEffects（绕过用户确认）；仅人工通道可 resume。
	resume.Authorize = agentTaskHumanControlAuthorize("AI 或自动化通道不能代替用户继续任务（acknowledgeEffects 必须由用户确认）")

	answer := mutationSpec("platform.agent.task.answer", "回答任务提问",
		"提交 waiting_user 任务（ask_user 追问）的用户回答：把回答写入检查点并恢复 running，模型下一回合可看到【用户回答】。"+
			"仅 waiting_user 可提交；只能回答本人的任务（平台管理员不限）。",
		contract.RiskLow, false, prop("taskId", uuidType)+","+
			prop("answers", `{"type":"object","description":"问题 ID → 回答值（字符串或字符串数组/选项）","minProperties":1}`),
		transitionOut, []string{"taskId", "answers"}, s.agentTaskAnswer,
		ex("回答追问", `{"taskId":"`+agentTaskExampleWaiting+`","answers":{"q1":"Q4"}}`, `{"taskId":"`+agentTaskExampleWaiting+`","state":"running"}`))
	answer.Scopes = []string{"platform:write"} // 自助类（第 8.2 节）
	// Agent 通道不能调用 answer：运行中的任务不得代替用户回答同用户另一个 waiting_user 任务（审计 H4-2/ask_user）。
	answer.Authorize = func(_ context.Context, p *contract.Principal, _ json.RawMessage) error {
		if p != nil {
			switch p.Channel {
			case contract.ChannelAgent, contract.ChannelAssistant, contract.ChannelWorkflow:
				// AI/自动化通道不得代替用户回答追问（人工输入语义）；仅界面/用户令牌（MCP/API）可答本人任务。
				return contract.Errorf(contract.CodeForbidden, "AI 或自动化通道不能代替用户回答提问")
			}
		}
		return nil
	}

	return []contract.CapabilitySpec{cancel, get, list, resume, answer}
}

// agentTaskHumanControlAuthorize 拒绝 AI/自动化通道调用任务人工控制能力（answer/resume/cancel）。
// 人工输入/确认语义只能由界面、用户令牌（MCP/API）或流程人工节点发起；Agent 工具集也不应包含这些能力。
func agentTaskHumanControlAuthorize(msg string) func(context.Context, *contract.Principal, json.RawMessage) error {
	return func(_ context.Context, p *contract.Principal, _ json.RawMessage) error {
		if p != nil {
			switch p.Channel {
			case contract.ChannelAgent, contract.ChannelAssistant, contract.ChannelWorkflow:
				return contract.Errorf(contract.CodeForbidden, "%s", msg)
			}
		}
		return nil
	}
}

func (s *Service) agentTaskAnswer(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		TaskID  uuid.UUID       `json:"taskId"`
		Answers json.RawMessage `json:"answers"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	admin, err := s.isPlatformAdmin(ctx, me)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		task, err := s.loadTaskTx(ctx, tx, in.TaskID, true)
		if err != nil {
			return nil, err
		}
		if !admin && task.UserID != me {
			return nil, notFound("任务")
		}
		if task.State != TaskWaitingUser || task.WaitingFor == nil {
			return nil, contract.Errorf(contract.CodeConflict, "任务当前不在等待用户回答（%s）", task.State)
		}
		if task.WaitingFor.ExpiresAt.IsZero() || !task.WaitingFor.ExpiresAt.After(s.d.Now()) {
			return nil, contract.Errorf(contract.CodeConflict, "任务等待回答已超时，不能提交回答")
		}
		// 直接在同一事务内完成回答写入与迁移（复用内部逻辑；避免嵌套平台写事务）。
		raw := bytes.TrimSpace(in.Answers)
		if len(raw) == 0 || !json.Valid(raw) || bytes.Equal(raw, []byte("null")) {
			return nil, validationf("answers", reasonInvalid, "answers 必须是合法 JSON 对象")
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil || len(obj) == 0 {
			return nil, validationf("answers", reasonInvalid, "answers 必须是非空 JSON 对象（如 {\"q1\":\"Q4\"}）")
		}
		if len(raw) > 8000 {
			return nil, validationf("answers", reasonInvalid, "answers 不得超过 8000 字节")
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return nil, validationf("answers", reasonInvalid, "answers 必须是合法 JSON")
		}
		cp, err := s.latestCheckpointTx(ctx, tx, task.ID)
		if err != nil {
			return nil, err
		}
		if cp == nil || cp.TurnSeq < 1 {
			return nil, contract.Errorf(contract.CodeConflict, "任务没有可恢复的检查点，无法提交回答")
		}
		msgs, err := decodeAgentMessages(cp.Messages)
		if err != nil {
			return nil, err
		}
		msgs = stripAgentExternalMessages(msgs)
		msgs = append(msgs, AgentMessage{Role: AgentRoleUser, Content: []AgentContentBlock{{
			Type: AgentBlockText, Text: "【用户回答】" + compact.String(),
		}}})
		now := s.d.Now()
		if _, err := s.saveCheckpointTx(ctx, tx, SaveCheckpointInput{
			TaskID: task.ID, TurnSeq: cp.TurnSeq, Messages: encodeAgentMessages(msgs),
		}, now); err != nil {
			return nil, err
		}
		if err := s.extendDefaultAgentDeadlineTx(ctx, tx, task, now); err != nil {
			return nil, err
		}
		// 与 AnswerAgentUserQuestion 一致：记录命令许可与站点授权，否则重做时会再问一遍（ADR-499）。
		if err := recordBashApprovalTx(ctx, tx, task, obj); err != nil {
			return nil, err
		}
		if err := s.recordBrowserGrantTx(ctx, tx, task, obj); err != nil {
			return nil, err
		}
		updated, err := s.transitionTaskTx(ctx, tx, task, TransitionTaskInput{
			TaskID: task.ID, To: TaskRunning, Trigger: TriggerWaitResolved, Actor: &me,
		}, nil)
		if err != nil {
			return nil, err
		}
		// 审计只记摘要（问题 ID / 字节数），不把回答正文写入审计（隐私）。
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		auditArgs, _ := json.Marshal(map[string]any{"taskId": task.ID, "answerKeys": keys, "answerBytes": len(raw)})
		summary, _ := json.Marshal(map[string]any{"taskId": task.ID, "answerKeys": keys})
		return &outcome{
			Value:     agentTaskTransitionOut{TaskID: updated.ID, State: updated.State},
			AuditArgs: auditArgs, Summary: summary,
		}, nil
	})
}

func (s *Service) agentTaskList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID         *uuid.UUID `json:"userId"`
		ConversationID *uuid.UUID `json:"conversationId"`
		State          string     `json:"state"`
		Limit          int        `json:"limit"`
		Cursor         string     `json:"cursor"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	admin, err := s.isPlatformAdmin(ctx, me)
	if err != nil {
		return nil, err
	}
	filter := TaskListFilter{ConversationID: in.ConversationID, Limit: in.Limit, Cursor: in.Cursor}
	if in.State != "" {
		st := TaskState(in.State)
		if !st.Valid() {
			return nil, validationf("state", reasonInvalid, "未知的任务状态 %q", in.State)
		}
		filter.State = st
	}
	if admin {
		filter.UserID = in.UserID
	} else {
		if in.UserID != nil && *in.UserID != me {
			return nil, contract.Errorf(contract.CodeForbidden, "只能查看本人的任务")
		}
		filter.UserID = &me
	}
	res, err := s.ListTasks(ctx, filter)
	if err != nil {
		return nil, err
	}
	items := make([]agentTaskItemOut, 0, len(res.Items))
	for _, t := range res.Items {
		it := agentTaskItemOf(t)
		if t.UserID != me {
			it = agentTaskItemMetadata(it) // 管理员看他人任务：只给元数据（ADR-476）
		}
		items = append(items, it)
	}
	out := map[string]any{"items": items}
	if res.NextCursor != "" {
		out["nextCursor"] = res.NextCursor
	}
	return result(out), nil
}

func (s *Service) agentTaskGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		TaskID uuid.UUID `json:"taskId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	detail, err := s.TaskDetail(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if detail.Task.UserID != c.Principal.UserID {
		admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		if !admin {
			return nil, notFound("任务") // 不泄露他人任务是否存在
		}
		return result(agentTaskDetailMetadata(detail)), nil // 管理员看他人任务：只给元数据（21.17.1，ADR-476）
	}
	out := agentTaskDetailOut{
		agentTaskItemOut: agentTaskItemOf(detail.Task),
		Turns:            make([]agentTaskTurnOut, 0, len(detail.Turns)),
		Artifacts:        detail.Task.Artifacts,
		Egress:           make([]agentTaskEgressOut, 0, len(detail.Egress)),
		Result:           agentJSONObjectOrNil(detail.Task.Result),
		WaitingFor:       detail.Task.WaitingFor,
	}
	for _, t := range detail.Turns {
		out.Turns = append(out.Turns, agentTaskTurnOut(t))
	}
	for _, e := range detail.Egress {
		out.Egress = append(out.Egress, agentTaskEgressOut(e))
	}
	if !isAgentSubtask(detail.Task) {
		pid, uid := detail.Task.ID, detail.Task.UserID
		kids, err := s.ListTasks(ctx, TaskListFilter{UserID: &uid, ParentTaskID: &pid, Limit: 50})
		if err != nil {
			return nil, err
		}
		for i := len(kids.Items) - 1; i >= 0; i-- { // 按派出顺序
			k := kids.Items[i]
			so := agentSubtaskOut{ID: k.ID, Title: agentSubtaskTitle(k.Goal), State: k.State}
			if agentSubtaskSettled(k.State) {
				_, so.Summary = agentSubtaskSummary(k)
			}
			out.Subtasks = append(out.Subtasks, so)
		}
		by, spawned, err := s.agentSpawnInfo(ctx, detail.Task.ID) // spawn_task 派出关系（ADR-473）
		if err != nil {
			return nil, err
		}
		out.SpawnedBy, out.SpawnedTasks = by, spawned
	}
	grant, jobs, err := s.agentTaskCardInfo(ctx, detail.Task.ID) // 授权状态与后台命令（ADR-481）
	if err != nil {
		return nil, err
	}
	out.Grant, out.ShellJobs = grant, jobs
	if detail.Task.State == TaskBlocked {
		pend, err := s.PendingTaskEffects(ctx, detail.Task.ID)
		if err != nil {
			return nil, err
		}
		if len(pend) > 0 {
			out.PendingEffects = pend
		}
	}
	return result(out), nil
}

func (s *Service) agentTaskResolveEffect(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		TaskID uuid.UUID `json:"taskId"`
		Action string    `json:"action"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		task, err := s.loadTaskTx(ctx, tx, in.TaskID, true)
		if err != nil {
			return nil, err
		}
		if task.UserID != me {
			admin, err := s.isPlatformAdmin(ctx, me)
			if err != nil {
				return nil, err
			}
			if !admin { // 与 resume 一致：本人或平台管理员（人工通道）；AI 通道由 Authorize 拒绝
				return nil, notFound("任务")
			}
		}
		res, err := s.resolveTaskEffectsTx(ctx, tx, task, in.Action, &me)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: agentTaskTransitionOut{TaskID: res.Task.ID, State: res.Task.State}}, nil
	})
}

func (s *Service) agentTaskCancel(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		TaskID uuid.UUID `json:"taskId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	admin, err := s.isPlatformAdmin(ctx, me)
	if err != nil {
		return nil, err
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		task, err := s.loadTaskTx(ctx, tx, in.TaskID, true)
		if err != nil {
			return nil, err
		}
		if !admin && task.UserID != me {
			return nil, notFound("任务")
		}
		updated, err := s.cancelTaskTx(ctx, tx, task, &me)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: agentTaskTransitionOut{TaskID: updated.ID, State: updated.State}}, nil
	})
	if err == nil {
		s.afterTaskCancelled(in.TaskID) // 提交后才停止在途命令与模型调用（ADR-319）
	}
	return res, err
}

func (s *Service) agentTaskResume(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		TaskID             uuid.UUID `json:"taskId"`
		AcknowledgeEffects bool      `json:"acknowledgeEffects"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	admin, err := s.isPlatformAdmin(ctx, me)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		task, err := s.loadTaskTx(ctx, tx, in.TaskID, true)
		if err != nil {
			return nil, err
		}
		if !admin && task.UserID != me {
			return nil, notFound("任务")
		}
		res, err := s.resumeTaskTx(ctx, tx, task, &me, in.AcknowledgeEffects)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: agentTaskTransitionOut{TaskID: res.Task.ID, State: res.Task.State}}, nil
	})
}

// agentEffectSpecs 返回中断操作的人工处理能力（ADR-199）。单独成组注册在个人助理入口之后，
// 使契约示例在 personal.chat 之后执行（示例用户每人 3 个活跃任务的名额）。
func (s *Service) agentEffectSpecs() []contract.CapabilitySpec {
	resolveEffect := mutationSpec("platform.agent.task.resolve_effect", "处理中断的操作",
		"任务执行中被中断、结果未知的操作（沙箱命令或业务写操作）不会自动重做，任务暂停为 blocked；"+
			"员工查看 platform.agent.task.get 的 pendingEffects（命令原文与中断前已记录的输出）后选择："+
			"rerun=重新执行（把“用户确认重新执行”告诉助理，助理重新发起同一操作，仍受预算与确认约束）；"+
			"skip=跳过（把“用户选择跳过”及已记录输出告诉助理，不再执行）。处理后任务继续。只能处理本人的任务（平台管理员不限）。",
		contract.RiskMedium, false, prop("taskId", uuidType)+","+
			prop("action", `{"type":"string","enum":["rerun","skip"],"description":"rerun=重新执行；skip=跳过"}`),
		outSchema(`"taskId":`+uuidType+`,"state":`+agentTaskStateEnum, "taskId", "state"), []string{"taskId", "action"}, s.agentTaskResolveEffect,
		ex("跳过中断的命令", `{"taskId":"`+agentTaskExampleEffect+`","action":"skip"}`, `{"taskId":"`+agentTaskExampleEffect+`","state":"running"}`))
	resolveEffect.Scopes = []string{"platform:write"}
	resolveEffect.Authorize = agentTaskHumanControlAuthorize("AI 或自动化通道不能代替用户处理中断的操作")

	return []contract.CapabilitySpec{resolveEffect}
}

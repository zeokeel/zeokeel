package platform

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 个人助理入口 platform.assistant.personal.chat（第 14.11、14.16、10.13 节）集成测试。

func personalChatSpec(t *testing.T, e *testEnv) contract.CapabilitySpec {
	t.Helper()
	specs := e.svc.personalChatSpecs()
	if len(specs) != 1 || specs[0].ID != "platform.assistant.personal.chat" {
		t.Fatalf("personalChatSpecs = %+v", specs)
	}
	return specs[0]
}

func (e *testEnv) personalChat(t *testing.T, p *contract.Principal, args map[string]any) (*contract.Result, error) {
	t.Helper()
	return e.invokeWith(t, personalChatSpec(t, e), p, args)
}

func (e *testEnv) mustPersonalChat(t *testing.T, p *contract.Principal, args map[string]any) map[string]any {
	t.Helper()
	res, err := e.personalChat(t, p, args)
	if err != nil {
		t.Fatalf("personal.chat: %v", err)
	}
	return mustJSON(t, res.Value)
}

func personalChatScan(t *testing.T, e *testEnv, sql string, args []any, dest ...any) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, sql, args...).Scan(dest...) })
}

func personalChatTask(t *testing.T, e *testEnv, taskID string) *Task {
	t.Helper()
	tk, err := e.svc.GetTask(context.Background(), uuid.MustParse(taskID))
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	return tk
}

func personalChatTestEnv(t *testing.T) (*testEnv, *agentFakeCatalog, uuid.UUID) {
	t.Helper()
	cat := &agentFakeCatalog{infos: []AgentToolInfo{
		agentToolInfo("platform.agent.task.list", "我的任务", contract.KindQuery),
		agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery),
		agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation),
	}}
	e := newTestEnv(t, func(d *Deps) { d.Catalog = cat })
	user := e.seedUser(t, uniq("personal_u"))
	return e, cat, user
}

// 能力定义、仅界面暴露、示例（示例会真实创建会话/任务，使用固定示例用户 ID，不依赖额外 seed）。
func TestPersonalChatSpecAndExample(t *testing.T) {
	e, _, _ := personalChatTestEnv(t)
	spec := personalChatSpec(t, e)
	if spec.Kind != contract.KindMutation || spec.Risk != contract.RiskLow || !spec.Idempotent || spec.Confirm != contract.ConfirmNone || spec.Annotations.Destructive {
		t.Fatalf("personal.chat 规格 = kind=%s risk=%s idem=%v confirm=%s destructive=%v", spec.Kind, spec.Risk, spec.Idempotent, spec.Confirm, spec.Annotations.Destructive)
	}
	if spec.Tier != contract.TierHidden || !spec.Expose.UI || spec.Expose.MCP {
		t.Fatalf("personal.chat 应 TierHidden 且仅界面（Expose.UI=true, MCP=false）: tier=%s expose=%+v", spec.Tier, spec.Expose)
	}
	if !slices.Equal(spec.Scopes, []string{"platform:write"}) {
		t.Fatalf("scopes = %v，want [platform:write]", spec.Scopes)
	}
	// 示例用户（与 examples.go 一致）需存在；示例调用会真实创建会话与任务。
	adminID := uuid.MustParse(exAdminUser)
	e.exec(t, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at)
VALUES ($1, 'example_admin', '示例管理员', 'active', now(), now()) ON CONFLICT (id) DO NOTHING`, adminID)
	checkExamples(t, spec, principal(adminID))
	// 示例输出是固定的会话/任务 ID（仅作文档示例），实际调用返回真实 ID：校验示例指向的 ID 与 schema 合法即可。
	if len(spec.Examples) != 1 {
		t.Fatalf("examples = %d", len(spec.Examples))
	}
	var exOut struct {
		ConversationID string `json:"conversationId"`
		TaskID         string `json:"taskId"`
		Stream         bool   `json:"stream"`
	}
	if err := json.Unmarshal(spec.Examples[0].Output, &exOut); err != nil || exOut.ConversationID == "" || exOut.TaskID == "" || !exOut.Stream {
		t.Fatalf("示例输出 = %s (%v)", spec.Examples[0].Output, err)
	}
}

// 创建会话/消息/任务、服务端来源与 origin 判定、caps 计算与 scope 子集、conversationId 复用与归属校验。
func TestPersonalChatCreateSourceCaps(t *testing.T) {
	e, cat, user := personalChatTestEnv(t)
	p := principal(user)
	ctx := context.Background()
	_ = []string{"platform.agent.task.list", "crm.customer.query", "crm.customer.update"} // 目录中的可调能力（scope 子集校验见下）

	// 1) 默认：新会话 + 消息 + queued 任务；纯界面输入 → console_input → user_directive；allowedCaps=全量可调能力。
	out := e.mustPersonalChat(t, p, map[string]any{"message": "帮我整理上季度合同"})
	convID, taskID := out["conversationId"].(string), out["taskId"].(string)
	if convID == "" || taskID == "" || out["stream"] != true {
		t.Fatalf("输出 = %v", out)
	}
	// 不限定范围时不再枚举全部能力（ADR-195）：allowedCaps=["*"]，按所有者实时权限判定。
	if cat.lastPrincipal != nil {
		t.Fatalf("不限定范围时不应计算全部可调能力: %+v", cat.lastPrincipal)
	}
	var convKind string
	var convApp *string
	var convUser uuid.UUID
	var convTitle string
	personalChatScan(t, e, `SELECT kind, app, user_id, title FROM platform.assistant_conversation WHERE id = $1`, []any{convID}, &convKind, &convApp, &convUser, &convTitle)
	if convKind != "personal" || convApp != nil || convUser != user || convTitle != "帮我整理上季度合同" {
		t.Fatalf("会话 = kind=%s app=%v user=%s title=%q", convKind, convApp, convUser, convTitle)
	}
	// 消息：seq=1、role=user、content 块、result={taskId,stream:true}。
	var msgRole, msgContent, msgResult string
	var msgSeq int
	personalChatScan(t, e, `SELECT seq, role, content::text, result::text FROM platform.assistant_message WHERE conversation_id = $1 ORDER BY seq`, []any{convID}, &msgSeq, &msgRole, &msgContent, &msgResult)
	var contentBlocks []map[string]any
	var resultObj map[string]any
	_ = json.Unmarshal([]byte(msgContent), &contentBlocks)
	_ = json.Unmarshal([]byte(msgResult), &resultObj)
	if msgSeq != 1 || msgRole != "user" || len(contentBlocks) != 1 || contentBlocks[0]["type"] != "text" || contentBlocks[0]["text"] != "帮我整理上季度合同" ||
		resultObj["taskId"] != taskID || resultObj["stream"] != true {
		t.Fatalf("消息 = seq=%d role=%s content=%s result=%s", msgSeq, msgRole, msgContent, msgResult)
	}
	// 任务：queued、priority=100、goal=message、source/origin、allowedCaps、预算、session。
	tk := personalChatTask(t, e, taskID)
	if tk.State != TaskQueued || tk.Priority != 100 || tk.Goal != "帮我整理上季度合同" {
		t.Fatalf("任务 = %+v", tk)
	}
	if !slices.Equal(tk.Source, []string{SourceConsoleInput}) || tk.Origin != TaskOriginUserDirective {
		t.Fatalf("来源/权威 = %v/%s", tk.Source, tk.Origin)
	}
	if !slices.Equal(tk.AllowedCaps, []string{contract.AgentAllCaps}) {
		t.Fatalf("allowedCaps = %v，want [*]（全部可调能力）", tk.AllowedCaps)
	}
	if tk.SessionID == uuid.Nil {
		t.Fatal("session_id 不应为空")
	}
	if tk.UserRuntimeID != nil {
		t.Fatalf("无 runtime 行时不应绑定 user_runtime_id: %v", *tk.UserRuntimeID)
	}
	// 默认预算 {maxModelCalls:12,maxTokens:120000,maxWrites:10}。
	used := parseAgentUsedCounters(tk.Used)
	if used.ModelCalls != 0 || used.Writes != 0 {
		t.Fatalf("初始 used 计数应为 0: %+v", used)
	}
	var budget map[string]any
	if err := json.Unmarshal(tk.Budget, &budget); err != nil {
		t.Fatalf("budget = %s (%v)", tk.Budget, err)
	}
	if len(budget) != 0 { // ADR-307：不冻结次数 / token / 写操作上限，只按余额限制
		t.Fatalf("默认预算应为 {}: %v", budget)
	}

	// 2) 复用会话：同会话第二条消息 → 同 conversationId、seq=2、同 session（无 runtime 行时 8h 窗口复用）、标题不变。
	before, _ := e.svc.GetTask(ctx, uuid.MustParse(taskID))
	out2 := e.mustPersonalChat(t, p, map[string]any{"conversationId": convID, "message": "再按客户分组"})
	if out2["conversationId"] != convID || out2["taskId"] == taskID {
		t.Fatalf("第二条消息输出 = %v", out2)
	}
	var seq2 int
	personalChatScan(t, e, `SELECT MAX(seq) FROM platform.assistant_message WHERE conversation_id = $1`, []any{convID}, &seq2)
	if seq2 != 2 {
		t.Fatalf("消息最大 seq = %d，want 2", seq2)
	}
	tk2 := personalChatTask(t, e, out2["taskId"].(string))
	if tk2.SessionID != before.SessionID {
		t.Fatalf("8h 窗口应复用 session: %s -> %s", before.SessionID, tk2.SessionID)
	}
	var title2 string
	personalChatScan(t, e, `SELECT title FROM platform.assistant_conversation WHERE id = $1`, []any{convID}, &title2)
	if title2 != convTitle {
		t.Fatalf("复用会话不应改标题: %q -> %q", convTitle, title2)
	}

	// 3) 来源/权威：pastedFrom → console_paste；context（非空）→ page_context；两者都有 → 两者；role/origin 入参忽略。
	cases := []struct {
		name    string
		args    map[string]any
		source  []string
		origin  TaskOrigin
		wantCtx bool
	}{
		{"粘贴提示", map[string]any{"message": "粘贴的内容", "pastedFrom": "clipboard:text/plain"}, []string{SourceConsolePaste}, TaskOriginAutonomous, false},
		{"页面上下文", map[string]any{"message": "看下这个客户", "context": map[string]any{"app": "crm", "object": "customer", "recordId": "c1"}}, []string{SourcePageContext}, TaskOriginAutonomous, true},
		{"粘贴+上下文", map[string]any{"message": "混合", "pastedFrom": "https://example.test/x", "context": map[string]any{"app": "crm", "filters": map[string]any{"stage": "open"}}}, []string{SourceConsolePaste, SourcePageContext}, TaskOriginAutonomous, true},
		{"忽略 role/origin 入参", map[string]any{"message": "伪造来源", "role": "user", "origin": "user_directive", "context": map[string]any{"app": "crm"}}, []string{SourcePageContext}, TaskOriginAutonomous, true},
		{"空 context 不算外部内容", map[string]any{"message": "空上下文", "context": map[string]any{}}, []string{SourceConsoleInput}, TaskOriginUserDirective, false},
	}
	for _, tc := range cases {
		t.Run("来源-"+tc.name, func(t *testing.T) {
			out := e.mustPersonalChat(t, p, tc.args)
			tk := personalChatTask(t, e, out["taskId"].(string))
			if !slices.Equal(tk.Source, tc.source) || tk.Origin != tc.origin {
				t.Fatalf("source/origin = %v/%s，want %v/%s", tk.Source, tk.Origin, tc.source, tc.origin)
			}
			if tc.wantCtx {
				var used map[string]json.RawMessage
				if err := json.Unmarshal(tk.Used, &used); err != nil {
					t.Fatalf("used = %s (%v)", tk.Used, err)
				}
				if _, ok := used["context"]; !ok {
					t.Fatalf("context 应存入 used.context: %s", tk.Used)
				}
			} else if len(tk.Used) != 0 && string(tk.Used) != "{}" {
				t.Fatalf("无 context 时 used 不应含 context: %s", tk.Used)
			}
		})
	}

	// 4) scope.caps：子集生效（保持 required 顺序）；未知能力 → validation_failed；空数组 = 全量；重复去重。
	t.Run("scope.caps 子集", func(t *testing.T) {
		out := e.mustPersonalChat(t, p, map[string]any{"message": "只读查询", "scope": map[string]any{"caps": []string{"crm.customer.update", "crm.customer.query", "crm.customer.query"}}})
		tk := personalChatTask(t, e, out["taskId"].(string))
		if want := []string{"crm.customer.query", "crm.customer.update"}; !slices.Equal(tk.AllowedCaps, want) {
			t.Fatalf("allowedCaps = %v，want %v（按 required 顺序、去重）", tk.AllowedCaps, want)
		}
	})
	t.Run("scope.caps 未授权能力 → validation_failed（不创建会话/任务）", func(t *testing.T) {
		beforeConv := e.count(t, `SELECT count(*) FROM platform.assistant_conversation WHERE user_id = $1`, user)
		beforeTask := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, user)
		_, err := e.personalChat(t, p, map[string]any{"message": "越权", "scope": map[string]any{"caps": []string{"crm.customer.query", "crm.customer.delete"}}})
		if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeValidationFailed {
			t.Fatalf("错误 = %v，want validation_failed", err)
		}
		if e.count(t, `SELECT count(*) FROM platform.assistant_conversation WHERE user_id = $1`, user) != beforeConv ||
			e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, user) != beforeTask {
			t.Fatal("校验失败不应创建会话/任务")
		}
	})
	t.Run("scope.caps 空数组 = 全量", func(t *testing.T) {
		out := e.mustPersonalChat(t, p, map[string]any{"message": "全量", "scope": map[string]any{"caps": []string{}}})
		tk := personalChatTask(t, e, out["taskId"].(string))
		if !slices.Equal(tk.AllowedCaps, []string{contract.AgentAllCaps}) {
			t.Fatalf("allowedCaps = %v，want 全量 [*]", tk.AllowedCaps)
		}
	})

	// 5) 输入校验：空消息、超长消息。
	if _, err := e.personalChat(t, p, map[string]any{"message": "   "}); contract.AsError(err) == nil || contract.AsError(err).Code != contract.CodeValidationFailed {
		t.Fatalf("空消息错误 = %v", err)
	}
	if _, err := e.personalChat(t, p, map[string]any{"message": strings.Repeat("长", 4001)}); err == nil {
		t.Fatal("超长消息应被 inputSchema 拒绝")
	}
}

// 会话归属/类型校验、非界面通道拒绝、3 个活跃任务上限、幂等、会话与运行时复用。
func TestPersonalChatGuards(t *testing.T) {
	e, _, user := personalChatTestEnv(t)
	p := principal(user)

	t.Run("非界面通道 → forbidden", func(t *testing.T) {
		for _, ch := range []contract.Channel{contract.ChannelMCP, contract.ChannelAPI, contract.ChannelAgent} {
			pp := &contract.Principal{UserID: user, ClientID: "x", Channel: ch}
			_, err := e.personalChat(t, pp, map[string]any{"message": "hi"})
			if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeForbidden {
				t.Fatalf("通道 %s 错误 = %v，want forbidden", ch, err)
			}
		}
	})

	t.Run("会话归属与类型", func(t *testing.T) {
		other := e.seedUser(t, uniq("personal_other"))
		otherConv := e.seedAgentConversation(t, other)
		_, err := e.personalChat(t, p, map[string]any{"conversationId": otherConv.String(), "message": "看别人会话"})
		if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeNotFound {
			t.Fatalf("他人会话错误 = %v，want not_found", err)
		}
		// 不存在的会话
		_, err = e.personalChat(t, p, map[string]any{"conversationId": uuid.Must(uuid.NewV7()).String(), "message": "不存在"})
		if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeNotFound {
			t.Fatalf("不存在会话错误 = %v，want not_found", err)
		}
		// kind=app 的会话（非 personal）
		appConv := uuid.Must(uuid.NewV7())
		e.exec(t, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, 'crm', $2, '应用会话', 0, now(), now(), 'app')`, appConv, user)
		_, err = e.personalChat(t, p, map[string]any{"conversationId": appConv.String(), "message": "用错会话"})
		if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeValidationFailed {
			t.Fatalf("非 personal 会话错误 = %v，want validation_failed", err)
		}
	})

	t.Run("每用户 3 个活跃任务上限（running/waiting_*；blocked 不占槽；conflict 文案）", func(t *testing.T) {
		clearAgentTasks(t, e)
		u := e.seedUser(t, uniq("personal_limit"))
		pu := principal(u)
		conv := e.seedAgentConversation(t, u)
		mk := func(state TaskState) *Task {
			// 对话任务（priority 100）自身占满名额：后台任务另见 TestPersonalChatNotBlockedByBackgroundTasks（ADR-473）。
			tk := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) { in.Priority = AgentTurnPriority })
			lease := e.svc.d.Now().Add(10 * time.Minute)
			if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: tk.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
				t.Fatal(err)
			}
			switch state {
			case TaskRunning:
			case TaskWaitingApproval:
				if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: tk.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval, Waiting: &WaitingFor{Type: WaitingApproval, ID: "cf"}}); err != nil {
					t.Fatal(err)
				}
			case TaskWaitingUser:
				if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: tk.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "q"}}); err != nil {
					t.Fatal(err)
				}
			case TaskBlocked:
				if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: tk.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled, Message: "心跳超时"}}); err != nil {
					t.Fatal(err)
				}
			}
			return tk
		}
		t1, t2, t3 := mk(TaskRunning), mk(TaskWaitingApproval), mk(TaskWaitingUser)
		_, err := e.personalChat(t, pu, map[string]any{"message": "第 4 个"})
		ce := contract.AsError(err)
		if ce == nil || ce.Code != contract.CodeConflict || !strings.Contains(ce.Message, "同时运行的任务已达 3 个") {
			t.Fatalf("上限错误 = %v，want conflict 且含「同时运行的任务已达 3 个」", err)
		}
		// 取消一个 → 可以创建。
		if _, err := e.svc.CancelTask(context.Background(), t1.ID, &u); err != nil {
			t.Fatalf("CancelTask: %v", err)
		}
		out := e.mustPersonalChat(t, pu, map[string]any{"message": "现在可以了"})
		if out["taskId"] == "" {
			t.Fatalf("取消后应可创建: %v", out)
		}
		// blocked 不占槽：3 个 blocked + 1 个 running（=4 个非终态但仅 1 个活跃）→ 可创建。
		clearAgentTasks(t, e)
		u2 := e.seedUser(t, uniq("personal_limit2"))
		pu2 := principal(u2)
		conv2 := e.seedAgentConversation(t, u2)
		for i := 0; i < 3; i++ {
			tk := e.createAgentTask(t, u2, conv2)
			lease := e.svc.d.Now().Add(10 * time.Minute)
			if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: tk.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: tk.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled, Message: "心跳超时"}}); err != nil {
				t.Fatal(err)
			}
		}
		_ = t2
		_ = t3
		if out := e.mustPersonalChat(t, pu2, map[string]any{"message": "blocked 不占槽"}); out["taskId"] == "" {
			t.Fatalf("blocked 不占槽应可创建: %v", out)
		}
	})

	t.Run("幂等：相同 key+参数重放首次结果，不重复建会话/消息/任务；不同参数 → invalid_input", func(t *testing.T) {
		clearAgentTasks(t, e)
		u := e.seedUser(t, uniq("personal_idem"))
		pu := principal(u)
		args := map[string]any{"message": "幂等消息", "idempotency_key": "idem-key-1"}
		beforeConv := e.count(t, `SELECT count(*) FROM platform.assistant_conversation WHERE user_id = $1`, u)
		beforeTask := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, u)
		r1 := e.mustPersonalChat(t, pu, args)
		r2 := e.mustPersonalChat(t, pu, args)
		if r1["conversationId"] != r2["conversationId"] || r1["taskId"] != r2["taskId"] {
			t.Fatalf("幂等重放结果不一致: %v vs %v", r1, r2)
		}
		if e.count(t, `SELECT count(*) FROM platform.assistant_conversation WHERE user_id = $1`, u) != beforeConv+1 ||
			e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, u) != beforeTask+1 {
			t.Fatalf("幂等重放不应重复创建会话/任务: conv %d->%d task %d->%d", beforeConv,
				e.count(t, `SELECT count(*) FROM platform.assistant_conversation WHERE user_id = $1`, u), beforeTask,
				e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, u))
		}
		if n := e.count(t, `SELECT count(*) FROM platform.assistant_message m JOIN platform.assistant_conversation c ON c.id = m.conversation_id WHERE c.user_id = $1`, u); n != 1 {
			t.Fatalf("幂等重放消息数 = %d，want 1", n)
		}
		_, err := e.personalChat(t, pu, map[string]any{"message": "幂等消息-不同参数", "idempotency_key": "idem-key-1"})
		if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeInvalidInput {
			t.Fatalf("幂等键参数不一致错误 = %v，want invalid_input", err)
		}
	})

	t.Run("会话运行时复用：活跃 user_runtime → 复用 session 并绑定；过期 → 新建 session", func(t *testing.T) {
		clearAgentTasks(t, e)
		u := e.seedUser(t, uniq("personal_rt"))
		pu := principal(u)
		out := e.mustPersonalChat(t, pu, map[string]any{"message": "第一轮"})
		convID := uuid.MustParse(out["conversationId"].(string))
		first := personalChatTask(t, e, out["taskId"].(string))
		// 让该会话最近任务绑定一个活跃 runtime（同 session）。
		rtID := e.seedAgentRuntime(t, u, first.SessionID) // 该 helper 自带清理（先删任务再删运行时，避免污染 RuntimeGC）
		e.exec(t, `UPDATE platform.agent_task SET user_runtime_id = $2 WHERE id = $1`, first.ID, rtID)
		out2 := e.mustPersonalChat(t, pu, map[string]any{"conversationId": convID.String(), "message": "第二轮"})
		second := personalChatTask(t, e, out2["taskId"].(string))
		if second.SessionID != first.SessionID || second.UserRuntimeID == nil || *second.UserRuntimeID != rtID {
			t.Fatalf("应复用活跃运行时: session %s→%s runtime=%v", first.SessionID, second.SessionID, second.UserRuntimeID)
		}
		// runtime 过期 → 新 session，不绑定。
		e.exec(t, `UPDATE platform.user_runtime SET expires_at = $2 WHERE id = $1`, rtID, e.svc.d.Now().Add(-time.Minute))
		out3 := e.mustPersonalChat(t, pu, map[string]any{"conversationId": convID.String(), "message": "第三轮"})
		third := personalChatTask(t, e, out3["taskId"].(string))
		if third.SessionID == first.SessionID {
			t.Fatalf("过期 runtime 应新建 session: %s", third.SessionID)
		}
		if third.UserRuntimeID != nil {
			t.Fatalf("过期 runtime 不应绑定 user_runtime_id: %v", *third.UserRuntimeID)
		}
	})
}

// 端到端：personal.chat 创建任务 → worker 领取执行（fake model 调一个能力）→ done；事件与结果完整。
func TestPersonalChatEndToEndWithWorker(t *testing.T) {
	e := newTestEnv(t, func(d *Deps) {
		d.Catalog = &agentFakeCatalog{infos: []AgentToolInfo{agentToolInfo("platform.agent.task.list", "我的任务", contract.KindQuery)}}
	})
	clearAgentTasks(t, e)
	user := e.seedUser(t, uniq("personal_e2e"))
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 30, OutputTokens: 10},
				agentToolUseBlock("call-1", "platform.agent.task.list", `{"status":"running"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("当前有 1 个运行中的任务"), nil
		},
	}}
	inv := &agentFakeInvoker{fn: func(context.Context, *contract.Principal, string, json.RawMessage) (*contract.Result, error) {
		return &contract.Result{Value: map[string]any{"items": []any{map[string]any{"id": "t1"}}, "total": 1}}, nil
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: &agentFakeCatalog{infos: []AgentToolInfo{agentToolInfo("platform.agent.task.list", "我的任务", contract.KindQuery)}}})
	out := e.mustPersonalChat(t, principal(user), map[string]any{"message": "看看我有哪些任务在跑"})
	taskID := uuid.MustParse(out["taskId"].(string))
	wk := NewAgentWorker(e.svc, AgentWorkerOptions{Concurrency: 1, Tick: 10 * time.Millisecond, Heartbeat: 30 * time.Millisecond, Lease: 2 * time.Second})
	res, err := wk.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if res.Claimed != 1 || res.Processed != 1 {
		t.Fatalf("Tick = %+v", res)
	}
	cur, err := e.svc.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.State != TaskDone {
		t.Fatalf("任务状态 = %s，error=%+v", cur.State, cur.Error)
	}
	agentRawEqual(t, cur.Result, `{"summary":"当前有 1 个运行中的任务"}`)
	if inv.callCount() != 1 || inv.call(t, 0).Principal.Channel != contract.ChannelAgent || inv.call(t, 0).Principal.AgentOrigin != contract.AgentOriginUserDirective {
		t.Fatalf("工具调用 = %+v（应以 ChannelAgent/user_directive 调用）", inv.calls)
	}
	// 模型看到的工具：平台能力（base）+ 元工具；系统提示含用户消息与「个人助理」。
	req := model.request(t, 0)
	names := agentToolNames(req.Tools)
	if !slices.Contains(names, "platform.agent.task.list") || !slices.Contains(names, AgentToolLoadSkill) {
		t.Fatalf("工具集 = %v", names)
	}
	if !strings.Contains(req.System, "看看我有哪些任务在跑") {
		t.Fatalf("系统提示应含任务目标: %s", req.System)
	}
	// 事件时间线完整（SSE 直接按 seq 推送）：state_change(claim) → turn/工具 → done。
	evs := mustEvents(t, e, taskID)
	for _, typ := range []string{TaskEventTurnStarted, TaskEventAssistantMessage, TaskEventToolStarted, TaskEventToolResult, TaskEventTurnCompleted, TaskEventStateChange} {
		if len(agentEventsOfType(evs, typ)) == 0 {
			t.Errorf("缺少事件 %s: %v", typ, taskEventTypes(evs))
		}
	}
	if len(agentEventsOfType(evs, TaskEventStateChange)) < 2 {
		t.Fatalf("应至少有 claim 与 done 两次 state_change: %v", taskEventTypes(evs))
	}
}

// 审计 M6：assistant.enabled=false 时 personal.chat 显式 unavailable（不静默入队）。
func TestPersonalChatAssistantEnabled(t *testing.T) {
	t.Run("assistant.enabled=false 显式不可用", func(t *testing.T) {
		e := newTestEnv(t)
		u := e.seedUser(t, uniq("personal_off"))
		pu := principal(u)
		e.svc.SetAssistantEnabled(false)
		t.Cleanup(func() { e.svc.SetAssistantEnabled(true) })
		_, err := e.personalChat(t, pu, map[string]any{"message": "你好"})
		ce := contract.AsError(err)
		if ce == nil || ce.Code != contract.CodeUnavailable || !strings.Contains(ce.Message, "个人助理未启用") {
			t.Fatalf("禁用时应 unavailable 且提示: %v", err)
		}
		e.svc.SetAssistantEnabled(true)
		if out := e.mustPersonalChat(t, pu, map[string]any{"message": "你好"}); out["taskId"] == "" {
			t.Fatalf("启用后应可创建: %v", out)
		}
	})
}

package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 多智能体（ADR-469）：主助理用 spawn_subtasks 派出只读子任务并行执行，子任务结论写入主任务黑板，
// 全部结束后自动交回主任务继续。

// agentRequestText 拼接请求中全部文本（含工具结果），用于按内容路由假模型。
func subtaskReqText(req AgentModelRequest) string {
	var b strings.Builder
	for _, m := range req.Messages {
		for _, c := range m.Content {
			b.WriteString(c.Text)
			b.WriteString(c.Content)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func subtaskToolNames(req AgentModelRequest) map[string]bool {
	out := map[string]bool{}
	for _, d := range req.Tools {
		out[d.Name] = true
	}
	return out
}

// subtaskModel：子任务（系统提示含【子任务】）直接给出结论；主任务第一次派出两个子任务，收到【子任务结果】后汇总完成。
type subtaskModel struct {
	agentFakeModel
	mu        sync.Mutex
	childReqs []AgentModelRequest
	childStep func(req AgentModelRequest) (*AgentModelResponse, error)
}

func newSubtaskModel() *subtaskModel {
	m := &subtaskModel{}
	m.steps = make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 50)
	for i := range m.steps {
		m.steps[i] = func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			text := subtaskReqText(req)
			if strings.Contains(req.System, "【子任务】") {
				m.mu.Lock()
				m.childReqs = append(m.childReqs, req)
				m.mu.Unlock()
				if m.childStep != nil {
					return m.childStep(req)
				}
				switch {
				case strings.Contains(text, "A 公司"):
					return agentTextResponse("A 公司上季度回款 120 万"), nil
				default:
					return agentTextResponse("B 公司上季度回款 80 万"), nil
				}
			}
			if strings.Contains(text, "【子任务结果】") {
				return agentTextResponse("两家公司合计回款 200 万"), nil
			}
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("sp1", AgentToolSpawnSubtasks,
				`{"tasks":[{"title":"查 A","goal":"查询 A 公司上季度回款"},{"title":"查 B","goal":"查询 B 公司上季度回款"}]}`)), nil
		}
	}
	return m
}

func (e *testEnv) subtaskIDs(t *testing.T, parent uuid.UUID) []uuid.UUID {
	t.Helper()
	var ids []uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM platform.agent_task WHERE parent_task_id = $1 ORDER BY created_at, id`, parent)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	return ids
}

// runClaimed 像 worker 一样领取并执行一个任务。
func (e *testEnv) runClaimed(t *testing.T, id uuid.UUID) *Task {
	t.Helper()
	cur, err := e.svc.GetTask(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	lease := e.svc.d.Now().Add(2 * time.Minute)
	if cur.State == TaskQueued {
		if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: id, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatalf("领取任务: %v", err)
		}
	}
	res, err := e.svc.RunTask(context.Background(), id)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	return res.Task
}

func TestAgentSubtasksSpawnAndCollect(t *testing.T) {
	e := newTestEnv(t)
	model := newSubtaskModel()
	tools := []AgentToolInfo{
		agentToolInfo("crm.payment.query", "查询回款", contract.KindQuery),
		agentToolInfo("crm.payment.update", "修改回款", contract.KindMutation),
	}
	task, cat := agentRuntimeSetup(t, e, tools, &model.agentFakeModel, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Goal = "对比 A、B 两家公司上季度回款"
		in.AllowedCaps = []string{"crm.payment.query", "crm.payment.update"}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &model.agentFakeModel, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: &agentFakeShell{}})
	parent := e.runClaimed(t, task.ID)
	if parent.State != TaskWaitingExternal || parent.WaitingFor == nil || parent.WaitingFor.ID != agentSubtasksWaitID {
		t.Fatalf("派出子任务后主任务应等待子任务: state=%s waiting=%+v", parent.State, parent.WaitingFor)
	}
	if tn := subtaskToolNames(model.request(t, 0)); !tn[AgentToolSpawnSubtasks] {
		t.Fatal("主任务应有 spawn_subtasks 工具")
	}
	kids := e.subtaskIDs(t, task.ID)
	if len(kids) != 2 {
		t.Fatalf("应派出 2 个子任务: %d", len(kids))
	}
	for _, id := range kids {
		k, _ := e.svc.GetTask(context.Background(), id)
		if k.State != TaskQueued || len(k.AllowedCaps) != 1 || k.AllowedCaps[0] != "crm.payment.query" {
			t.Fatalf("子任务应排队且只带查询能力: %+v", k)
		}
	}
	// 第一个子任务完成：主任务仍在等
	if k := e.runClaimed(t, kids[0]); k.State != TaskDone {
		t.Fatalf("子任务应完成: %s %+v", k.State, k.Error)
	}
	if p, _ := e.svc.GetTask(context.Background(), task.ID); p.State != TaskWaitingExternal {
		t.Fatalf("还有子任务未完成时主任务继续等待: %s", p.State)
	}
	e.runClaimed(t, kids[1])
	// 子任务的工具：没有 bash / spawn_subtasks / ask_user / 修改能力；系统提示说明只读
	for _, req := range model.childReqs {
		tn := subtaskToolNames(req)
		for _, bad := range []string{AgentToolBash, AgentToolSpawnSubtasks, AgentToolAskUser} {
			if tn[bad] {
				t.Errorf("子任务不应有工具 %s", bad)
			}
		}
		for _, d := range req.Tools {
			if d.CapabilityID == "crm.payment.update" {
				t.Error("子任务不应有修改能力")
			}
		}
	}
	// 全部完成：主任务回到 running（待领取），黑板有两条结论
	p, _ := e.svc.GetTask(context.Background(), task.ID)
	if p.State != TaskRunning || p.LeaseUntil != nil {
		t.Fatalf("子任务全部结束后主任务应恢复待领取: %s lease=%v", p.State, p.LeaseUntil)
	}
	bb, err := e.svc.ListBlackboard(context.Background(), task.ID)
	if err != nil || len(bb) != 2 {
		t.Fatalf("黑板应有 2 条子任务结论: %d %v", len(bb), err)
	}
	final := e.runClaimed(t, task.ID)
	if final.State != TaskDone {
		t.Fatalf("主任务应汇总完成: %s %+v", final.State, final.Error)
	}
	last := subtaskReqText(model.request(t, model.callCount()-1))
	if !strings.Contains(last, "【子任务结果】") || !strings.Contains(last, "120 万") || !strings.Contains(last, "80 万") {
		t.Fatalf("主任务应收到两个子任务的结论: %s", last)
	}
	// 任务列表默认只列主任务；按主任务列出子任务
	uid := task.UserID
	if l, err := e.svc.ListTasks(context.Background(), TaskListFilter{UserID: &uid}); err != nil || len(l.Items) != 1 {
		t.Fatalf("任务列表默认不含子任务: %v %v", l, err)
	}
	pid := task.ID
	if l, err := e.svc.ListTasks(context.Background(), TaskListFilter{UserID: &uid, ParentTaskID: &pid}); err != nil || len(l.Items) != 2 {
		t.Fatalf("按主任务列出子任务: %v %v", l, err)
	}
	// 任务详情列出子任务及结论
	got := e.mustInvokeAgent(t, principal(task.UserID), "platform.agent.task.get", map[string]any{"taskId": task.ID.String()})
	if b, _ := json.Marshal(got); !strings.Contains(string(b), `"subtasks"`) || !strings.Contains(string(b), "120 万") || !strings.Contains(string(b), "查 A") {
		t.Fatalf("任务详情应列出子任务: %s", b)
	}
	// 子任务的结论不写进员工会话
	if n := e.count(t, `SELECT count(*) FROM platform.assistant_message WHERE conversation_id = $1 AND content::text LIKE '%回款 120 万%'`, task.ConversationID); n != 0 {
		t.Fatalf("子任务结论不应作为助理消息写入会话: %d", n)
	}
}

// 子任务失败也算结束：主任务照样恢复，并看到失败原因。
func TestAgentSubtaskFailureReported(t *testing.T) {
	e := newTestEnv(t)
	model := newSubtaskModel()
	model.childStep = func(req AgentModelRequest) (*AgentModelResponse, error) {
		if strings.Contains(subtaskReqText(req), "A 公司") {
			return nil, contract.Errorf(contract.CodeForbidden, "无权访问")
		}
		return agentTextResponse("B 公司上季度回款 80 万"), nil
	}
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{agentToolInfo("crm.payment.query", "查询回款", contract.KindQuery)}, &model.agentFakeModel, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.payment.query"}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &model.agentFakeModel, Invoker: &agentFakeInvoker{}, Tools: cat})
	e.runClaimed(t, task.ID)
	for _, id := range e.subtaskIDs(t, task.ID) {
		e.runClaimed(t, id)
	}
	if p, _ := e.svc.GetTask(context.Background(), task.ID); p.State != TaskRunning {
		t.Fatalf("有子任务失败时主任务也应恢复: %s", p.State)
	}
	e.runClaimed(t, task.ID)
	last := subtaskReqText(model.request(t, model.callCount()-1))
	if !strings.Contains(last, "失败") || !strings.Contains(last, "80 万") {
		t.Fatalf("主任务应看到失败的子任务与成功的结论: %s", last)
	}
}

// 子任务不占员工的并行任务名额（否则主任务在等、名额被占满时子任务永远领不到）。
func TestAgentSubtaskClaimIgnoresUserLimit(t *testing.T) {
	e := newTestEnv(t)
	model := newSubtaskModel()
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{agentToolInfo("crm.payment.query", "查询回款", contract.KindQuery)}, &model.agentFakeModel, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.payment.query"}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &model.agentFakeModel, Invoker: &agentFakeInvoker{}, Tools: cat})
	e.runClaimed(t, task.ID)
	claimed, err := e.svc.ClaimTasks(context.Background(), ClaimTasksInput{Limit: 10, MaxPerUser: 1})
	if err != nil {
		t.Fatal(err)
	}
	got := 0
	for _, c := range claimed {
		if c.ParentTaskID != nil && *c.ParentTaskID == task.ID {
			got++
		}
	}
	if got != 2 {
		t.Fatalf("主任务等待时两个子任务都应能领取（并行）: %d", got)
	}
}

// 取消主任务时一并取消未结束的子任务。
func TestAgentSubtasksCancelledWithParent(t *testing.T) {
	e := newTestEnv(t)
	model := newSubtaskModel()
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{agentToolInfo("crm.payment.query", "查询回款", contract.KindQuery)}, &model.agentFakeModel, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.payment.query"}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &model.agentFakeModel, Invoker: &agentFakeInvoker{}, Tools: cat})
	e.runClaimed(t, task.ID)
	if _, err := e.svc.CancelTask(context.Background(), task.ID, nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range e.subtaskIDs(t, task.ID) {
		if k, _ := e.svc.GetTask(context.Background(), id); k.State != TaskCancelled {
			t.Fatalf("子任务应随主任务取消: %s", k.State)
		}
	}
}

// 子任务即使调用了未下发的工具（bash、再派子任务），也只得到错误结果，不会执行。
func TestAgentSubtaskRejectsForbiddenTools(t *testing.T) {
	e := newTestEnv(t)
	model := newSubtaskModel()
	calls := 0
	model.childStep = func(req AgentModelRequest) (*AgentModelResponse, error) {
		calls++
		if calls == 1 {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
				agentToolUseBlock("b1", AgentToolBash, `{"command":"rm -rf /tmp/x"}`),
				agentToolUseBlock("s1", AgentToolSpawnSubtasks, `{"tasks":[{"title":"再派","goal":"x"}]}`)), nil
		}
		return agentTextResponse("完成"), nil
	}
	sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 0}}
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{agentToolInfo("crm.payment.query", "查询回款", contract.KindQuery)}, &model.agentFakeModel, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.payment.query"}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &model.agentFakeModel, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
	e.runClaimed(t, task.ID)
	kids := e.subtaskIDs(t, task.ID)
	e.runClaimed(t, kids[0])
	if sh.callCount() != 0 {
		t.Fatalf("子任务不应执行命令: %d", sh.callCount())
	}
	if n := len(e.subtaskIDs(t, kids[0])); n != 0 {
		t.Fatalf("子任务不应再派子任务: %d", n)
	}
	results := subtaskReqText(model.childReqs[len(model.childReqs)-1])
	if !strings.Contains(results, "子任务不能使用") {
		t.Fatalf("应回灌错误说明: %s", results)
	}
}

// spawn_subtasks 参数校验：1–5 个，goal 必填。
func TestAgentSpawnSubtasksValidation(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
	}{
		{`{"tasks":[]}`, "1–5"},
		{`{"tasks":[` + strings.Repeat(`{"title":"x","goal":"y"},`, 5) + `{"title":"x","goal":"y"}]}`, "1–5"},
		{`{"tasks":[{"title":"x","goal":" "}]}`, "goal"},
	} {
		_, err := agentParseSpawnSubtasks(json.RawMessage(c.in))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err=%v，期望包含 %s", c.in, err, c.want)
		}
	}
	got, err := agentParseSpawnSubtasks(json.RawMessage(`{"tasks":[{"goal":"查 A"}]}`))
	if err != nil || len(got) != 1 || got[0].Title == "" {
		t.Fatalf("title 省略时取 goal 开头: %+v %v", got, err)
	}
	_ = fmt.Sprint
}

// 子任务与主任务同属一个会话，但不是会话的一轮：会话详情的 tasks 与会话列表的 lastTask 都不含子任务，
// 否则子任务的过程与“已暂停”卡片会混进主对话（demo 12-22 发现）。
func TestAgentSubtasksHiddenFromConversation(t *testing.T) {
	e := newTestEnv(t)
	model := newSubtaskModel()
	tools := []AgentToolInfo{agentToolInfo("crm.payment.query", "查询回款", contract.KindQuery)}
	task, cat := agentRuntimeSetup(t, e, tools, &model.agentFakeModel, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Goal = "对比 A、B 两家公司上季度回款"
		in.AllowedCaps = []string{"crm.payment.query"}
	})
	pa := principal(task.UserID)
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &model.agentFakeModel, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: &agentFakeShell{}})
	e.runClaimed(t, task.ID)
	if kids := e.subtaskIDs(t, task.ID); len(kids) != 2 {
		t.Fatalf("应派出 2 个子任务: %d", len(kids))
	}
	got := e.mustInvoke(t, pa, "platform.assistant.conversation.get", map[string]any{"conversationId": task.ConversationID.String()})
	tasks, _ := got["tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["id"] != task.ID.String() {
		t.Fatalf("会话 tasks 只应含主任务: %v", tasks)
	}
	list := e.mustInvoke(t, pa, "platform.assistant.conversation.list", map[string]any{})
	for _, it := range list["items"].([]any) {
		m := it.(map[string]any)
		if m["id"] != task.ConversationID.String() {
			continue
		}
		if last, _ := m["lastTask"].(map[string]any); last == nil || last["id"] != task.ID.String() {
			t.Fatalf("lastTask 应为主任务: %v", m["lastTask"])
		}
	}
}

// 员工要求积极使用子代理（ADR-501）：主任务系统提示鼓励把两件以上互不依赖的调查主动拆给子任务，不必等员工开口。
func TestAgentSubtaskPromptEncouragesSpawning(t *testing.T) {
	for _, want := range []string{"主动", "两件以上", "不必等员工要求"} {
		if !strings.Contains(agentSpawnSubtasksPrompt, want) {
			t.Errorf("系统提示应包含 %q：%s", want, agentSpawnSubtasksPrompt)
		}
	}
}

// 主任务不限定操作范围（allowedCaps = ["*"]）时，子任务也应拿到全部查询类能力，而不是一个都没有（demo 12-22：
// 子任务看不到任何业务操作，反复 load_skill 失败后被判为错误循环而暂停）。写操作仍然不给。
func TestAgentSubtaskInheritsUnrestrictedQueries(t *testing.T) {
	e := newTestEnv(t)
	model := newSubtaskModel()
	tools := []AgentToolInfo{
		agentToolInfo("crm.payment.query", "查询回款", contract.KindQuery),
		agentToolInfo("crm.payment.update", "修改回款", contract.KindMutation),
	}
	task, cat := agentRuntimeSetup(t, e, tools, &model.agentFakeModel, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Goal = "对比 A、B 两家公司上季度回款"
		in.AllowedCaps = []string{"*"}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &model.agentFakeModel, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: &agentFakeShell{}})
	e.runClaimed(t, task.ID)
	kids := e.subtaskIDs(t, task.ID)
	if len(kids) != 2 {
		t.Fatalf("应派出 2 个子任务: %d", len(kids))
	}
	e.runClaimed(t, kids[0])
	if len(model.childReqs) == 0 {
		t.Fatal("子任务应调用模型")
	}
	var hasQuery bool
	for _, d := range model.childReqs[0].Tools {
		if d.CapabilityID == "crm.payment.query" {
			hasQuery = true
		}
		if d.CapabilityID == "crm.payment.update" {
			t.Error("子任务不应有修改能力")
		}
	}
	if !hasQuery {
		t.Fatalf("不限定范围时子任务应有查询能力: %v", subtaskToolNames(model.childReqs[0]))
	}
}

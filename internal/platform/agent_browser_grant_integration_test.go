package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ADR-293：助理首次操作某个网站 → 问题卡 + waiting_user（8 小时）+ 通知；员工允许后授权记入任务，脚本带 Granted 执行。
func TestAgentBrowserGrantWaiting(t *testing.T) {
	fixed := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	pusher := &recordingPusher{}
	e, fake := newBrowserDeviceEnv(t, func(d *Deps) {
		d.Now = func() time.Time { return fixed }
		d.Personal = pusher
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_bgrant"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Goal = "在 CRM 里查客户" })
	fake.conns = []BrowserConnection{{SessionID: "s1", UserID: user, DeviceID: uuid.New(), DeviceName: "Chrome", Browser: "chrome", ConnectedAt: fixed}}

	// 1. 未授权：不执行脚本，返回等待问题（含站点与目的），不再在桥里同步等待。
	run := func(id string) agentBrowserOutcome {
		cur, err := e.svc.GetTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		return e.svc.runAgentBrowserTool(ctx, cur, agentToolCall{ID: id, Name: AgentToolBrowserRun,
			Input: json.RawMessage(`{"tabId":3,"script":"return document.title","purpose":"读取客户列表"}`)})
	}
	r := run("c1")
	if r.Wait == nil || len(fake.evalReqs) != 0 {
		t.Fatalf("未授权的站点应先问员工: %+v", r)
	}
	if !strings.HasPrefix(r.Wait.QuestionID, agentBrowserGrantPrefix) {
		t.Fatalf("问题 ID: %s", r.Wait.QuestionID)
	}
	q := r.Wait.Questions[0]
	if q["kind"] != "browser_grant" || q["site"] != "crm.example.com" || q["origin"] != "https://crm.example.com" ||
		!strings.Contains(q["text"].(string), "crm.example.com") || !strings.Contains(q["text"].(string), "读取客户列表") {
		t.Fatalf("问题卡: %v", q)
	}

	// 2. 进入等待：业务化通知 + 推送，链接直达对话
	lease := fixed.Add(5 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AppendTaskEvent(ctx, task.ID, TaskEventToolResult, map[string]any{"questions": r.Wait.Questions}); err != nil {
		t.Fatal(err)
	}
	w := WaitingFor{Type: WaitingUser, ID: r.Wait.QuestionID}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &w}); err != nil {
		t.Fatal(err)
	}
	ns := e.taskNotifications(t, user, NotifyKindAgentWaiting)
	if len(ns) != 1 || ns[0].Title != "助理想在 crm.example.com 上操作你的浏览器，需要你允许" || ns[0].Link["task"] != task.ID.String() {
		t.Fatalf("通知: %+v", ns)
	}
	if len(pusher.got) != 1 {
		t.Fatalf("应推送 IM / 邮件: %+v", pusher.got)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if got := cur.WaitingFor.ExpiresAt.Sub(fixed); got != WaitingUserTTL {
		t.Fatalf("等待时限应为 8 小时: %v", got)
	}

	// 3. 员工拒绝：不记授权
	answer := func(a string) {
		cur, _ := e.svc.GetTask(ctx, task.ID)
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			b, _ := json.Marshal(map[string]string{r.Wait.QuestionID: a})
			var m map[string]json.RawMessage
			_ = json.Unmarshal(b, &m)
			return e.svc.recordBrowserGrantTx(ctx, tx, cur, m)
		})
	}
	answer(agentBrowserGrantNo)
	cur, _ = e.svc.GetTask(ctx, task.ID)
	if taskBrowserGranted(cur, "https://crm.example.com") {
		t.Fatal("拒绝时不应授权")
	}
	// 4. 允许：授权记入任务（持久化），再执行时带 Granted
	answer(agentBrowserGrantYes)
	cur, _ = e.svc.GetTask(ctx, task.ID)
	if !taskBrowserGranted(cur, "https://crm.example.com") || taskBrowserGranted(cur, "https://erp.example.com") {
		t.Fatalf("授权按站点: %s", cur.Used)
	}
	r = run("c2")
	if r.Wait != nil || r.IsError || len(fake.evalReqs) != 1 || !fake.evalReqs[0].Granted {
		t.Fatalf("已授权应直接执行并带 Granted: %+v %+v", r, fake.evalReqs)
	}
}

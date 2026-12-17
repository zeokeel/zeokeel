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

type recordingPusher struct{ got []PersonalNotification }

func (r *recordingPusher) PushPersonal(_ context.Context, _ pgx.Tx, n PersonalNotification) error {
	r.got = append(r.got, n)
	return nil
}

type waitNotifyRow struct {
	Kind, Title string
	Body        *string
	Link        map[string]string
}

func (e *testEnv) taskNotifications(t *testing.T, user uuid.UUID, kind string) []waitNotifyRow {
	t.Helper()
	var out []waitNotifyRow
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT kind, title, body, link FROM platform.notification WHERE user_id = $1 AND kind = $2 ORDER BY created_at, title`, user, kind)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r waitNotifyRow
			var link []byte
			if err := rows.Scan(&r.Kind, &r.Title, &r.Body, &link); err != nil {
				return err
			}
			_ = json.Unmarshal(link, &r.Link)
			out = append(out, r)
		}
		return rows.Err()
	})
	return out
}

// ADR-244：助理进入等待（追问、命令审批、等本人确认）即通知员工，标题业务化、带直达对话的链接；
// 同一次等待只通知一次；等流程审批（他人审批）不通知所有者；等待超时转 blocked 也通知。
func TestAgentTaskWaitingNotifications(t *testing.T) {
	fixed := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	pusher := &recordingPusher{}
	e := newTestEnv(t, func(d *Deps) {
		d.Now = func() time.Time { return fixed }
		d.Personal = pusher
		d.Catalog = fakeCatalog{"crm.customer.create": {Title: "新建客户", App: "crm"}}
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_wait_u"))
	conv := e.seedAgentConversation(t, user)
	e.ensureNamedApp(t, "crm") // 共享部署：只插 platform.app 行会让其他测试找不到 crm 应用角色
	e.exec(t, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, 'crm', '客户关系管理', 'active', $2, now())
ON CONFLICT (key) DO UPDATE SET name = EXCLUDED.name`, uuid.Must(uuid.NewV7()), user)
	lease := fixed.Add(5 * time.Minute)
	running := func(goal string) *Task {
		task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Goal = goal })
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatal(err)
		}
		return task
	}
	wait := func(task *Task, w WaitingFor) {
		to := TaskWaitingUser
		trig := TriggerAskUser
		if w.Type == WaitingApproval {
			to, trig = TaskWaitingApproval, TriggerNeedApproval
		}
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: to, Trigger: trig, Waiting: &w}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. 追问：标题带问题
	ask := running("整理本周客户拜访记录")
	if _, err := e.svc.AppendTaskEvent(ctx, ask.ID, TaskEventToolResult, map[string]any{"questions": []map[string]any{{"id": "q1", "text": "要按客户还是按日期分组？"}}}); err != nil {
		t.Fatal(err)
	}
	wait(ask, WaitingFor{Type: WaitingUser, ID: "q1"})
	got := e.taskNotifications(t, user, NotifyKindAgentWaiting)
	if len(got) != 1 || got[0].Title != "助理在问你：要按客户还是按日期分组？" || got[0].Body == nil || *got[0].Body != "整理本周客户拜访记录" {
		t.Fatalf("追问通知 = %+v", got)
	}
	if l := got[0].Link; l["page"] != "assistant" || l["conversation"] != conv.String() || l["task"] != ask.ID.String() {
		t.Fatalf("追问通知链接 = %v", l)
	}
	if len(pusher.got) != 1 || pusher.got[0].User != user || pusher.got[0].Kind != NotifyKindAgentWaiting || pusher.got[0].Title != got[0].Title {
		t.Fatalf("外部渠道推送 = %+v", pusher.got)
	}

	// 2. 命令审批
	cmd := running("跑一下数据清洗脚本")
	if _, err := e.svc.AppendTaskEvent(ctx, cmd.ID, TaskEventToolResult, map[string]any{"questions": []map[string]any{{"id": "approve_bash_ab", "kind": "command_approval", "text": "命令访问过网络"}}}); err != nil {
		t.Fatal(err)
	}
	wait(cmd, WaitingFor{Type: WaitingUser, ID: "approve_bash_ab"})

	// 3. 等本人确认：在<应用名>里<操作名>
	conf := running("新建客户张三")
	c := newConfirmation(user, "agent:"+conf.ID.String(), "crm.customer.create", `{"name":"张三"}`)
	c.Channel = contract.ChannelAgent
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	wait(conf, WaitingFor{Type: WaitingApproval, ID: c.ID.String()})

	// 4. 等流程审批（他人审批）：不通知所有者
	ap := running("提交采购申请")
	wait(ap, WaitingFor{Type: WaitingApproval, ID: "ap-123"})
	wait2 := running("提交报销")
	wait(wait2, WaitingFor{Type: WaitingApproval, ID: uuid.Must(uuid.NewV7()).String()}) // 审批实例 ID 也可能是 UUID

	titles := []string{}
	for _, n := range e.taskNotifications(t, user, NotifyKindAgentWaiting) {
		titles = append(titles, n.Title)
	}
	want := []string{"助理在问你：要按客户还是按日期分组？", "助理想执行一条命令，需要你允许", "助理需要你确认：在客户关系管理里新建客户"}
	slices.Sort(titles)
	slices.Sort(want)
	if strings.Join(titles, "|") != strings.Join(want, "|") {
		t.Fatalf("等待通知标题 = %v，want %v", titles, want)
	}

	// 5. 同一次等待重复触发通知不产生第二条
	cur, err := e.svc.GetTask(ctx, ask.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return e.svc.notifyTaskTransitionTx(ctx, tx, cur, TaskWaitingUser, TriggerAskUser, cur.WaitingFor, nil, fixed)
	})
	if n := len(e.taskNotifications(t, user, NotifyKindAgentWaiting)); n != 3 || len(pusher.got) != 3 {
		t.Fatalf("重复通知：站内 %d 条，推送 %d 次", n, len(pusher.got))
	}

	// 6. 等待超时转 blocked：再通知一次，提示回到对话继续
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: ask.ID, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: "timeout"}}); err != nil {
		t.Fatal(err)
	}
	all := e.taskNotifications(t, user, NotifyKindAgentWaiting)
	timeout := 0
	for _, n := range all {
		if strings.HasPrefix(n.Title, "助理等你太久，已暂停：整理本周客户拜访记录") && n.Link["task"] == ask.ID.String() {
			timeout++
		}
	}
	if len(all) != 4 || timeout != 1 {
		t.Fatalf("超时通知 = %+v", all)
	}
	if len(e.taskNotifications(t, user, NotifyKindAgentTask)) != 0 {
		t.Fatal("等待超时不再另写一条 agent_task 通知")
	}

	// 7. 任务结果通知（agent_task）带链接、只写站内
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: cmd.ID, To: TaskCancelled, Trigger: TriggerCancel}); err != nil {
		t.Fatal(err)
	}
	done := running("查一下本月回款")
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: done.ID, To: TaskDone, Trigger: TriggerComplete, Result: json.RawMessage(`{"summary":"ok"}`)}); err != nil {
		t.Fatal(err)
	}
	res := e.taskNotifications(t, user, NotifyKindAgentTask)
	if len(res) != 1 || res[0].Title != "任务已完成" || res[0].Link["task"] != done.ID.String() || res[0].Link["conversation"] != conv.String() {
		t.Fatalf("任务结果通知 = %+v", res)
	}
	if len(pusher.got) != 4 {
		t.Fatalf("agent_task 不交给外部渠道推送：%d", len(pusher.got))
	}
}

// 员工可单独设置 "助理在等你" 的推送渠道（迁移 0025 放宽 notify_pref.kind）。
func TestAgentWaitingNotifyPreference(t *testing.T) {
	e := newTestEnv(t)
	user := e.seedUser(t, uniq("agent_wait_pref"))
	p := principal(user)
	e.mustInvoke(t, p, "platform.notification.preferences.set", map[string]any{
		"items": []map[string]any{{"kind": "agent_waiting", "channels": []string{"im", "email"}}},
	})
	if n := e.count(t, `SELECT count(*) FROM platform.notify_pref WHERE user_id = $1 AND kind = 'agent_waiting' AND channels @> '{im,email}' AND cardinality(channels) = 2`, user); n != 1 {
		t.Fatalf("agent_waiting 偏好未保存: %d", n)
	}
}

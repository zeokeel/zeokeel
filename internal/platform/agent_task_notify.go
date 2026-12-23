package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 助理任务通知（第 20.3.4 节，ADR-244、245）：
//   - 任务进入 done / failed / blocked：kind = agent_task，只写站内（外部渠道按本人偏好，默认不推送）；
//   - 进入 waiting_user（追问、命令审批）或等本人确认的 waiting_approval、以及等待超时转 blocked：
//     kind = agent_waiting，站内同事务写入，并交给通知投递按本人偏好推送 IM / 邮件（默认推 IM）。
//   - 通知都带平台页面链接 {"page":"assistant","conversation":…,"task":…}，点开定位到对话里的该任务卡片。

//go:embed agent_task_notify.sql
var agentTaskNotifySQLText string

var agentTaskNotifySQL = parseNamedSQL(agentTaskNotifySQLText)

func agentNotifyQ(name string) string {
	return namedQ(agentTaskNotifySQL, "agent_task_notify.sql", name)
}

// 通知类别。
const (
	NotifyKindAgentTask    = "agent_task"
	NotifyKindAgentWaiting = "agent_waiting"
)

// PersonalNotification 是平台已写入站内通知、还需按本人偏好推送外部渠道（IM 工作通知 / 邮件）的一条个人通知。
type PersonalNotification struct {
	Key   string // 去重键（同一 Key 只推送一次）
	User  uuid.UUID
	Kind  string
	Title string
	Body  string
	Link  json.RawMessage
}

// PersonalPusher 在调用方事务中入队个人通知的外部渠道推送（cmd/zeokeel 适配为 workflow.EnqueueNotification，
// InAppWritten = true：不再写站内通知，第 11.3 节）。
type PersonalPusher interface {
	PushPersonal(ctx context.Context, tx pgx.Tx, n PersonalNotification) error
}

// TaskNotifyLink 返回任务通知的链接：对话页并定位到该任务（ADR-247）；没有会话时到任务详情。
func TaskNotifyLink(task *Task) json.RawMessage {
	m := map[string]string{"page": "assistant", "task": task.ID.String()}
	if task.ConversationID != uuid.Nil {
		m["conversation"] = task.ConversationID.String()
	}
	b, _ := json.Marshal(m)
	return b
}

// agentWaitNotice 是一次等待的通知内容；skip 为 true 时不通知（例如等他人审批）。
type agentWaitNotice struct {
	skip  bool
	title string
}

// agentQuestion 是 tool_result 事件里的第一个问题（ask_user / 命令审批）。
type agentQuestion struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	Site string `json:"site"`
	// 连接器（ADR-404）：需要连接 / 重新授权
	ConnectorTitle string `json:"connectorTitle"`
}

func truncRunes(s string, n int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// waitNoticeTx 按等待内容生成业务化标题（不含能力 ID、任务 ID）。
func (s *Service) waitNoticeTx(ctx context.Context, tx pgx.Tx, task *Task, w *WaitingFor) (agentWaitNotice, error) {
	switch w.Type {
	case WaitingUser:
		var raw []byte
		err := tx.QueryRow(ctx, agentNotifyQ("wait_question"), task.ID).Scan(&raw)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return agentWaitNotice{}, fmt.Errorf("读取助理的问题: %w", err)
		}
		var q agentQuestion
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &q)
		}
		if q.Kind == "browser_grant" && q.Site != "" { // 站点授权（ADR-293）
			return agentWaitNotice{title: "助理想在 " + q.Site + " 上操作你的浏览器，需要你允许"}, nil
		}
		if q.ConnectorTitle != "" && q.Kind == agentConnectorKindConnect {
			return agentWaitNotice{title: "助理需要你授权" + q.ConnectorTitle}, nil
		}
		if q.ConnectorTitle != "" && q.Kind == agentConnectorKindReauth {
			return agentWaitNotice{title: q.ConnectorTitle + "的授权已过期，需要你重新授权"}, nil
		}
		if q.Kind == "command_approval" || strings.HasPrefix(w.ID, "approve_bash_") {
			return agentWaitNotice{title: "助理想执行一条命令，需要你允许"}, nil
		}
		if q.Kind == "form" { // 嵌入表单（ADR-277）
			return agentWaitNotice{title: "助理请你填写：" + truncRunes(q.Text, 60)}, nil
		}
		if t := truncRunes(q.Text, 60); t != "" {
			return agentWaitNotice{title: "助理在问你：" + t}, nil
		}
		return agentWaitNotice{title: "助理在等你回答"}, nil
	case WaitingApproval, WaitingConfirmation: // 审批流（他人审批）不打扰所有者：按确认记录判定是否本人待决定
		id, err := uuid.Parse(w.ID)
		if err != nil {
			// 等流程审批（审批实例 ID）由审批人处理，不打扰所有者；"pending" 占位按通用确认处理。
			if w.ID == "pending" {
				return agentWaitNotice{title: "助理需要你确认一项操作"}, nil
			}
			return agentWaitNotice{skip: true}, nil
		}
		var capID, preview string
		err = tx.QueryRow(ctx, agentNotifyQ("wait_confirmation"), id, task.UserID, "agent:"+task.ID.String()).Scan(&capID, &preview)
		if errors.Is(err, pgx.ErrNoRows) {
			return agentWaitNotice{skip: true}, nil // 不是本人待决定的确认（流程审批实例 ID 也是 UUID）
		}
		if err != nil {
			return agentWaitNotice{}, fmt.Errorf("读取待确认: %w", err)
		}
		return agentWaitNotice{title: "助理需要你确认：" + s.confirmationPhraseTx(ctx, tx, capID, preview)}, nil
	}
	return agentWaitNotice{skip: true}, nil
}

// confirmationPhraseTx 是确认的业务标题：批量确认取预览第一段（ADR-387），其余按能力说成业务话。
func (s *Service) confirmationPhraseTx(ctx context.Context, tx pgx.Tx, capID, preview string) string {
	if IsBatchCapability(capID) {
		if t := batchTitleFromPreview(preview); t != "" {
			return t
		}
		return "一批操作"
	}
	return s.capabilityPhraseTx(ctx, tx, capID)
}

// capabilityPhraseTx 把能力说成业务话："在客户关系管理里新建客户"；平台能力只写操作名。
func (s *Service) capabilityPhraseTx(ctx context.Context, tx pgx.Tx, capID string) string {
	title, app := "", appOfCapability(capID)
	if s.d.Catalog != nil {
		if info, ok := s.d.Catalog.CapabilityInfo(capID); ok {
			title, app = info.Title, info.App
		}
	}
	if title == "" {
		title = "一项操作"
	}
	if app == "" {
		return title
	}
	name := app
	var n string
	if err := tx.QueryRow(ctx, agentNotifyQ("app_name"), app).Scan(&n); err == nil && n != "" {
		name = n
	}
	return "在" + name + "里" + title
}

// waitNotificationID 使同一次等待只产生一条通知（ADR-244）。
func waitNotificationID(task *Task, w *WaitingFor) uuid.UUID {
	return uuid.NewSHA1(task.ID, []byte("wait:"+string(w.Type)+":"+w.ID+":"+w.ExpiresAt.UTC().Format(waitingExpiryLayout)))
}

// insertTaskNotificationTx 写站内通知（ID 确定、重复写入无效）；kind 为 agent_waiting 时另入队外部渠道推送。
func (s *Service) insertTaskNotificationTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, task *Task, kind, title, body string, at time.Time) error {
	title, body = truncRunes(title, 200), strings.TrimSpace(body)
	if r := []rune(body); len(r) > 2000 {
		body = string(r[:2000])
	}
	link := TaskNotifyLink(task)
	if _, err := tx.Exec(ctx, agentNotifyQ("notification_lock"), id); err != nil {
		return fmt.Errorf("锁定任务通知: %w", err)
	}
	tag, err := tx.Exec(ctx, agentNotifyQ("notification_insert"), id, task.UserID, kind, title, agentNullText(body), []byte(link), at)
	if err != nil {
		return fmt.Errorf("写任务通知: %w", err)
	}
	if tag.RowsAffected() == 0 || kind != NotifyKindAgentWaiting || s.d.Personal == nil {
		return nil
	}
	if err := s.d.Personal.PushPersonal(ctx, tx, PersonalNotification{
		Key: "agent_notify:" + id.String(), User: task.UserID, Kind: kind, Title: title, Body: body, Link: link,
	}); err != nil {
		return fmt.Errorf("入队助理通知推送: %w", err)
	}
	return nil
}

func agentNullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// notifyTaskTransitionTx 在任务迁移的同一事务中写通知：等待开始、等待超时、终态 / 阻塞。
func (s *Service) notifyTaskTransitionTx(ctx context.Context, tx pgx.Tx, task *Task, to TaskState, trigger TaskTrigger,
	waiting *WaitingFor, taskErr *TaskError, at time.Time) error {
	goal := truncRunes(task.Goal, 500)
	switch {
	case (to == TaskWaitingUser || to == TaskWaitingApproval) && waiting != nil:
		n, err := s.waitNoticeTx(ctx, tx, task, waiting)
		if err != nil || n.skip {
			return err
		}
		return s.insertTaskNotificationTx(ctx, tx, waitNotificationID(task, waiting), task, NotifyKindAgentWaiting, n.title, goal, at)
	case to == TaskBlocked && trigger == TriggerTimeout && task.WaitingFor != nil:
		id := uuid.NewSHA1(waitNotificationID(task, task.WaitingFor), []byte("timeout"))
		return s.insertTaskNotificationTx(ctx, tx, id, task, NotifyKindAgentWaiting,
			"助理等你太久，已暂停："+truncRunes(task.Goal, 40), "回到对话里点 \"继续\" 即可接着做。", at)
	case to == TaskDone || to == TaskFailed || to == TaskBlocked:
		// 本人正在看这个对话：回答就在眼前，不再写通知（ADR-427）
		if present, err := conversationPresentTx(ctx, tx, task.UserID, task.ConversationID, at); err != nil || present {
			return err
		}
		title := "任务已完成"
		switch to {
		case TaskFailed:
			title = "任务失败"
		case TaskBlocked:
			title = "任务已暂停"
		}
		body := task.Goal
		if taskErr != nil && taskErr.Message != "" {
			body = task.Goal + "：" + taskErr.Message
		}
		return s.insertTaskNotificationTx(ctx, tx, s.d.NewID(), task, NotifyKindAgentTask, title, body, at)
	}
	return nil
}

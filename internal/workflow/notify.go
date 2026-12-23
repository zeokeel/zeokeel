package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 站内通知的类别（platform.notification.kind，第 4.5.5 节）。
const (
	NotifyApproval   = "approval"
	NotifyMention    = "mention"
	NotifyAutomation = "automation"
	NotifySystem     = "system"
	// NotifySLA 是时限预警与超时通知（ADR-091、093）。
	NotifySLA = "sla"
	// NotifyAgentWaiting 是 "助理在等你"（追问、命令审批、待确认、等待超时，ADR-244）。
	NotifyAgentWaiting = "agent_waiting"
)

// DefaultNotifyChannels 返回用户没有通知偏好记录时某类通知推送的外部渠道（ADR-093，与 platform.DefaultNotifyChannels 一致）：
// 审批、提及与时限默认推送 IM，自动化与系统通知不推送；邮件在没有偏好记录时按发送方要求（Notification.Email）。
func DefaultNotifyChannels(kind string) []string {
	switch kind {
	case NotifyApproval, NotifyMention, NotifySLA, NotifyAgentWaiting:
		return []string{"im"}
	}
	return []string{}
}

// recipientPrefs 是一条通知的接收人偏好：custom 中为有偏好记录的用户。
type recipientPrefs struct {
	kind   string
	email  bool // 发送方要求邮件
	custom map[uuid.UUID][]string
}

func (r recipientPrefs) wantsEmail(u uuid.UUID) bool {
	if ch, ok := r.custom[u]; ok {
		return slices.Contains(ch, "email")
	}
	return r.email
}

func (r recipientPrefs) wantsIM(u uuid.UUID) bool {
	if ch, ok := r.custom[u]; ok {
		return slices.Contains(ch, "im")
	}
	return slices.Contains(DefaultNotifyChannels(r.kind), "im")
}

func loadRecipientPrefs(ctx context.Context, tx pgx.Tx, n Notification) (recipientPrefs, error) {
	r := recipientPrefs{kind: n.Kind, email: n.Email, custom: map[uuid.UUID][]string{}}
	rows, err := tx.Query(ctx, tdq.Q("notify_prefs"), n.Users, n.Kind)
	if err != nil {
		return r, fmt.Errorf("读取通知偏好: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var u uuid.UUID
		var ch []string
		if err := rows.Scan(&u, &ch); err != nil {
			return r, err
		}
		r.custom[u] = ch
	}
	return r, rows.Err()
}

// filterIMTargets 只保留偏好包含 IM 的接收人。
func filterIMTargets(ts []IMTarget, prefs recipientPrefs) []IMTarget {
	out := make([]IMTarget, 0, len(ts))
	for _, t := range ts {
		c := t
		c.Users = map[uuid.UUID]string{}
		for u, id := range t.Users {
			if prefs.wantsIM(u) {
				c.Users[u] = id
			}
		}
		if len(c.Users) > 0 {
			out = append(out, c)
		}
	}
	return out
}

// Mailer 发送邮件（SMTPMailer 实现）。
type Mailer interface {
	Send(ctx context.Context, to []string, subject, body string) error
}

// Notification 是一条要发送的通知（站内 + 邮件）。
type Notification struct {
	App   string          `json:"app,omitempty"`
	Users []uuid.UUID     `json:"users"`
	Kind  string          `json:"kind"`
	Title string          `json:"title"`
	Body  string          `json:"body,omitempty"`
	Link  json.RawMessage `json:"link,omitempty"`
	Email bool            `json:"email,omitempty"` // 同时发送邮件
	// InAppWritten 表示站内通知已由发送方写入（平台的个人通知，ADR-244）：只按偏好推送 IM 与邮件，
	// 不写站内通知、不推群机器人渠道。
	InAppWritten bool `json:"inAppWritten,omitempty"`
}

// EnqueueNotification 在事务中入队 notify.deliver 任务（应用 rw 或平台 rw 事务均可）。uniqueKey 用于去重。
func EnqueueNotification(ctx context.Context, tx store.DBTX, n Notification, uniqueKey string) error {
	if len(n.Users) == 0 {
		return nil
	}
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	_, _, err = queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueDefault, Kind: KindNotifyDeliver, AppKey: n.App, Payload: b,
		UniqueKey: uniqueKey})
	return err
}

// notificationID 是（任务，用户）确定的通知 ID，使任务重放不产生重复通知。
func notificationID(jobID, user uuid.UUID) uuid.UUID {
	return uuid.NewSHA1(jobID, user[:])
}

// handleNotify 写入站内通知（与完成任务同一平台事务），对新写入的通知发送邮件。
func (e *Engine) handleNotify(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var n Notification
	if err := decodePayload(j, &n); err != nil {
		return queue.Outcome{}, err
	}
	key, env := store.SplitAppRef(n.App)
	test := env.IsTest()
	if test { // 测试环境：标题加前缀、链接带 env，不发邮件、不推送渠道（第 6.20.4 节）
		n.Title = TestTitle(n.Title)
		n.Link = withTestEnv(n.Link)
	}
	var channels []NotifyChannel
	if e.d.Channels != nil {
		var err error
		if channels, err = e.d.Channels.NotifyChannels(ctx); err != nil {
			return queue.Outcome{}, fmt.Errorf("读取通知渠道: %w", err)
		}
	}
	var imTargets []IMTarget
	if !test {
		var err error
		if imTargets, err = e.imTargets(ctx, n); err != nil {
			return queue.Outcome{}, fmt.Errorf("读取工作通知目标: %w", err)
		}
	}
	var emails []string
	err := e.q.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		emails = emails[:0]
		inserted, recipients := false, 0
		prefs, err := loadRecipientPrefs(ctx, tx, n)
		if err != nil {
			return err
		}
		for _, u := range n.Users {
			fresh := true        // 本次投递首次处理该接收人（重放时为 false，不重复发邮件与推送）
			if !n.InAppWritten { // 站内通知已由发送方写入时只推送（入队去重靠 unique_key，失败重试时事务未提交）
				nid := notificationID(j.ID, u)
				if _, err := tx.Exec(ctx, pq("notification_lock"), nid); err != nil {
					return fmt.Errorf("锁定通知: %w", err)
				}
				tag, err := tx.Exec(ctx, pq("notification_insert"),
					nid, u, nullStr(key), n.Kind, n.Title, nullStr(n.Body), nullRaw(n.Link), env.String())
				if err != nil {
					return fmt.Errorf("写入通知: %w", err)
				}
				fresh = tag.RowsAffected() > 0
			}
			if fresh {
				inserted = true
			}
			if fresh && test && n.Email {
				recipients++
			}
			if !fresh || !prefs.wantsEmail(u) || e.d.Mailer == nil || test {
				continue
			}
			var email *string
			if err := tx.QueryRow(ctx, pq("user_email"), u).Scan(&email); err == nil && email != nil && *email != "" {
				emails = append(emails, *email)
			}
		}
		if inserted && test {
			return e.interceptNotification(ctx, n, recipients, channels)
		}
		if inserted {
			// 每条通知（而不是每个接收人）向匹配类别的渠道推送一次；个人通知不推群机器人
			if !n.InAppWritten {
				if err := enqueueChannelPushes(ctx, tx, j.ID.String(), n, channels); err != nil {
					return err
				}
			}
			return enqueueIMPushes(ctx, tx, j.ID.String(), n, filterIMTargets(imTargets, prefs))
		}
		return nil
	})
	if err != nil {
		return queue.Outcome{}, err
	}
	if len(emails) > 0 {
		if err := e.d.Mailer.Send(ctx, emails, n.Title, n.Body); err != nil {
			// 站内通知已写入；邮件失败只记录日志，不重试（避免重复站内通知以外的副作用）。
			e.d.Logger.Warn("发送通知邮件失败", "err", err, "job", j.ID)
		}
	}
	return queue.Outcome{}, nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullRaw(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return []byte(b)
}

// NotifyJobFailure 是 worker 的 OnFinalFailure：用户任务通知 created_by，系统任务通知平台管理员（第 11.1.2 节）。
// 通知用业务语言（ADR-040/041、ADR-102）：标题写任务的业务名，正文写所属应用（测试版注明）与任务编号；
// 错误原文只进日志与任务记录（平台管理员在 "审计与任务" 中查看）。提交人收到业务错误（contract.Error 非 internal）的说明。
func (e *Engine) NotifyJobFailure(ctx context.Context, j *queue.Job, err error) {
	if j.Kind == KindNotifyDeliver {
		e.d.Logger.Error("通知任务最终失败", "job", j.ID, "err", err)
		return
	}
	e.d.Logger.Error("后台任务最终失败", "job", j.ID, "kind", j.Kind, "app", j.AppKey, "err", err)
	var users []uuid.UUID
	creator := j.CreatedBy != uuid.Nil && j.CreatedBy.String() != store.SystemUserID
	if creator {
		users = []uuid.UUID{j.CreatedBy}
	} else if e.d.Directory != nil {
		admins, derr := e.d.Directory.PlatformAdmins(ctx)
		if derr != nil {
			e.d.Logger.Error("读取平台管理员失败", "err", derr)
			return
		}
		users = admins
	}
	// 测试环境任务的失败通知是给管理员的运维通知，不按测试环境通知拦截（第 6.20.4 节），只在正文注明测试版。
	appKey, _ := store.SplitAppRef(j.AppKey)
	if qerr := e.q.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// 正文写应用名称（ADR-140）；应用已删除或读取失败时退回应用标识
		name := appKey
		if appKey != "" {
			var n string
			if err := tx.QueryRow(ctx, pq("app_name"), appKey).Scan(&n); err == nil && n != "" {
				name = n
			}
		}
		n := Notification{App: appKey, Users: users, Kind: NotifySystem, Title: "后台任务执行失败：" + JobKindLabel(j.Kind),
			Body: jobFailureBody(j, err, creator, name)}
		return EnqueueNotification(ctx, tx, n, "job.failed:"+j.ID.String())
	}); qerr != nil {
		e.d.Logger.Error("入队任务失败通知失败", "err", qerr)
	}
}

// jobKindLabels 是任务类型的业务名（与管理台 "审计与任务" 的 jobs.kindName 一致）。
// bounded: 只读常量表，初始化后不再写入。
var jobKindLabels = map[string]string{
	"system.task": "系统定时维护", "app.provision": "创建应用", "app.delete": "删除应用", "app.export": "导出应用",
	"app.import": "导入应用", "app.import_data": "导入应用数据", "app.search_reindex": "重建检索索引", "migration.run": "发布结构变更",
	"migration.drift_check": "结构漂移检查", "search.index": "更新检索索引", "search.semantic_backfill": "补建语义检索",
	"schema.alias_expiry": "清理过期的旧名称", "data.import": "导入数据", "data.export": "导出数据",
	"data.bulk_update": "批量修改", "data.bulk_delete": "批量删除", "data.bulk_transition": "批量流转",
	"data.purge_deleted": "清理已删除的记录", "trash.purge": "清理回收站", "workflow.trigger": "触发流程",
	"workflow.listen": "触发流程", "workflow.step": "执行流程步骤", "approval.execute": "执行审批结果",
	"approval.timeout": "审批超时处理", "testenv.provision": "创建测试版", "testenv.sync": "同步测试版",
	"testenv.seed": "生成测试数据", "testenv.reset": "重置测试版", "testenv.clear": "清空测试数据",
	"webhook.deliver": "推送 Webhook", "idp.sync": "同步组织架构", "file.extract_text": "提取附件文字",
	"platform.handover": "离职交接", "todo.sync": "同步待办", "notify.channel": "推送通知", "notify.im": "推送通知",
	"sla.eval": "服务时限计时", "sla.recalc": "重算服务时限",
}

// JobKindLabel 返回任务类型的业务名；未登记的类型为 "后台任务"（不向用户显示内部类型名）。
func JobKindLabel(kind string) string {
	if l, ok := jobKindLabels[kind]; ok {
		return l
	}
	return "后台任务"
}

// jobFailureBody 是任务失败通知的正文；appName 是应用名称（不是应用标识）。
func jobFailureBody(j *queue.Job, err error, creator bool, appName string) string {
	var b strings.Builder
	if j.AppKey != "" {
		_, env := store.SplitAppRef(j.AppKey)
		b.WriteString("应用「" + appName + "」")
		if env.IsTest() {
			b.WriteString("（测试版）")
		}
		b.WriteString("的")
	}
	b.WriteString("「" + JobKindLabel(j.Kind) + "」未能完成。")
	if ce := contract.AsError(err); creator && ce.Code != contract.CodeInternal && ce.Message != "" {
		b.WriteString("原因：" + truncateRunes(ce.Message, 500) + "。")
	}
	b.WriteString("详细原因已记录，任务编号 " + j.ID.String()[:8] + "。")
	if creator {
		b.WriteString("如需帮助请联系管理员。")
	} else {
		b.WriteString("可在「审计与任务」中查看详情。")
	}
	return b.String()
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

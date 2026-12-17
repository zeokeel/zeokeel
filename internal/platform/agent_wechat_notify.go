package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 任务状态迁移 → 微信（第 21.12.5 节，ADR-304、306）。在 transitionTaskTx 的同一事务里写出站队列：
//   - 微信 "微信" 会话里的任务：完成发结果摘要；失败 / 暂停告知原因并附链接；追问发问题原文（直接回复即可）；
//     需要确认 / 命令审批发摘要与回复说明，员工可直接回复同意（agent_wechat_confirm.go，ADR-389）；
//   - 其他任务只推两类（ADR-429）：待确认事项（能力确认、批量确认、命令审批，可直接回复同意）与定时任务的结果，
//     且员工开启了 "在微信里提醒我"；网页 / 手机发起的对话的完成、失败、追问一律不推到微信。

// wechatTaskStateTx 是 transitionTaskTx 的调用点（一行）；没有已绑定的微信时什么也不做。
func (s *Service) wechatTaskStateTx(ctx context.Context, tx pgx.Tx, task *Task, to TaskState, waiting *WaitingFor,
	taskErr *TaskError, res json.RawMessage, at time.Time) error {
	if s.d.Wechat == nil {
		return nil
	}
	relevant := to == TaskDone || to == TaskFailed || to == TaskBlocked || ((to == TaskWaitingUser || to == TaskWaitingApproval) && waiting != nil)
	if !relevant {
		return nil
	}
	b, err := scanWechatBinding(tx.QueryRow(ctx, wechatQ("binding_active_of_user"), task.UserID))
	if err != nil || b == nil {
		return err
	}
	fromWechat := b.ConversationID != nil && *b.ConversationID == task.ConversationID
	if !fromWechat && !b.Notify {
		return nil
	}
	tid := task.ID
	path := wechatConvPath(task.ConversationID, &tid)
	if !fromWechat {
		return s.wechatRemindTx(ctx, tx, b, task, to, waiting, taskErr, res, path, at)
	}
	goal := truncRunes(task.Goal, 40)
	var key, text string
	switch {
	case to == TaskDone:
		var r struct {
			Summary string `json:"summary"`
		}
		_ = json.Unmarshal(res, &r)
		plain := wechatPlainText(strings.TrimSpace(r.Summary))
		key = "task:" + task.ID.String() + ":done"
		if plain == "" {
			text = s.withLink("做好了。", "查看结果", path)
			break
		}
		// Markdown 转纯文本后按段落分条；超过条数上限时最后一条附完整版链接（ADR-322）
		parts, more := wechatSplitReply(plain, wechatReplyMaxRunes, wechatReplyMaxParts)
		if more {
			parts[len(parts)-1] += "\n\n" + s.wechatFullVersion(path)
		}
		return s.wechatEnqueuePartsTx(ctx, tx, b, key, "reply", parts, &tid)
	case to == TaskFailed || to == TaskBlocked:
		key = "task:" + task.ID.String() + ":" + string(to) + ":" + at.UTC().Format(time.RFC3339Nano)
		text = s.withLink("这件事没做完（"+goal+"）："+wechatFailReason(task, to, taskErr)+"。", "在平台查看", path)
	default: // 进入等待
		key = "wait:" + waitNotificationID(task, waiting).String()
		// 等你确认 / 命令审批：发摘要与回复说明，可直接在微信里回复同意（ADR-389、390）
		if t, ok, err := s.wechatConfirmPushTx(ctx, tx, b, task, waiting, path); err != nil {
			return err
		} else if ok {
			text = t
			break
		}
		if waiting.Type == WaitingUser && !strings.HasPrefix(waiting.ID, agentBashApprovePrefix) {
			if q, err := wechatQuestionTx(ctx, tx, task); err != nil {
				return err
			} else if q != "" {
				text = wechatPlainText(q) + "\n（直接回复我即可）"
				break
			}
		}
		t, ok, err := s.wechatWaitLinkTx(ctx, tx, task, waiting, path)
		if err != nil || !ok {
			return err
		}
		text = t
	}
	return s.wechatEnqueueTx(ctx, tx, b, key, "reply", text, &tid)
}

// wechatRemindTx 处理不是在微信里发起的任务（员工已开启 "在微信里提醒我"，ADR-429）：只推待确认事项与定时任务结果。
func (s *Service) wechatRemindTx(ctx context.Context, tx pgx.Tx, b *wechatBinding, task *Task, to TaskState, waiting *WaitingFor,
	taskErr *TaskError, res json.RawMessage, path string, at time.Time) error {
	tid := task.ID
	var key, text string
	switch {
	case to == TaskDone || to == TaskFailed || to == TaskBlocked:
		if !slices.Contains(task.Source, SourceRoutine) {
			return nil // 网页 / 手机发起的对话：结果在平台看，不推微信
		}
		name := routineNameTx(ctx, tx, task)
		if to == TaskDone {
			var r struct {
				Summary string `json:"summary"`
			}
			_ = json.Unmarshal(res, &r)
			key = "task:" + task.ID.String() + ":done"
			body := "定时任务「" + name + "」已完成"
			if plain := wechatPlainText(strings.TrimSpace(r.Summary)); plain != "" {
				body += "：\n" + truncRunes(plain, 300)
			}
			text = s.withLink(body, "查看", path)
			break
		}
		key = "task:" + task.ID.String() + ":" + string(to) + ":" + at.UTC().Format(time.RFC3339Nano)
		text = s.withLink("定时任务「"+name+"」没做完："+wechatFailReason(task, to, taskErr)+"。", "在平台查看", path)
	default: // 进入等待：只推需要本人确认的（能力确认、批量确认、命令审批），追问回平台处理
		if waiting.Type == WaitingUser && !strings.HasPrefix(waiting.ID, agentBashApprovePrefix) {
			return nil
		}
		key = "wait:" + waitNotificationID(task, waiting).String()
		t, ok, err := s.wechatConfirmPushTx(ctx, tx, b, task, waiting, path)
		if err != nil {
			return err
		}
		if !ok {
			if t, ok, err = s.wechatWaitLinkTx(ctx, tx, task, waiting, path); err != nil || !ok {
				return err
			}
		}
		text = t
	}
	return s.wechatEnqueueTx(ctx, tx, b, key, "notice", text, &tid)
}

// wechatWaitLinkTx 是等待的通用提醒（标题 + 直达链接）；等他人审批等不打扰本人的等待返回 false。
func (s *Service) wechatWaitLinkTx(ctx context.Context, tx pgx.Tx, task *Task, waiting *WaitingFor, path string) (string, bool, error) {
	w := *waiting
	if w.Type == WaitingConfirmation {
		w.Type = WaitingApproval
	}
	n, err := s.waitNoticeTx(ctx, tx, task, &w)
	if err != nil || n.skip {
		return "", false, err
	}
	hint := "打开处理"
	if w.Type == WaitingApproval {
		hint = "打开确认"
	}
	return s.withLink(n.title, hint, path), true, nil
}

// wechatFailReason 是失败 / 暂停的业务化原因。
func wechatFailReason(task *Task, to TaskState, taskErr *TaskError) string {
	if to == TaskBlocked && task.WaitingFor != nil {
		return "等你太久，已暂停"
	}
	if taskErr != nil && strings.TrimSpace(taskErr.Message) != "" {
		return truncRunes(wechatPlainText(strings.TrimSpace(taskErr.Message)), 200)
	}
	return "出了点问题"
}

// routineNameTx 取定时任务触发的任务所属定时任务的名称；查不到时用任务目标。
func routineNameTx(ctx context.Context, tx pgx.Tx, task *Task) string {
	var runID, routineID uuid.UUID
	var status, name string
	var convID *uuid.UUID
	if err := tx.QueryRow(ctx, routineQ("routine_run_by_task"), task.ID).Scan(&runID, &status, &routineID, &name, &convID); err != nil || strings.TrimSpace(name) == "" {
		return truncRunes(task.Goal, 40)
	}
	return truncRunes(name, 40)
}

// wechatQuestionTx 返回任务最近一次追问的问题全文（表单类返回空，交给通用提示）。
func wechatQuestionTx(ctx context.Context, tx pgx.Tx, task *Task) (string, error) {
	var raw []byte
	err := tx.QueryRow(ctx, agentNotifyQ("wait_question"), task.ID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("读取助理的问题: %w", err)
	}
	var q agentQuestion
	_ = json.Unmarshal(raw, &q)
	if q.Kind == "command_approval" || q.Kind == "form" {
		return "", nil
	}
	return truncRunes(strings.TrimSpace(q.Text), 1000), nil
}

// wechatFullVersion 是超长回复最后一条末尾的"完整版"提示。
func (s *Service) wechatFullVersion(path string) string {
	if l := s.wechatLink(path); l != "" {
		return "内容较长，完整版（含表格/图表）：" + l
	}
	return "内容较长，完整版请打开 " + brand.Name + " 的助理查看"
}

package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound/ilink"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 微信消息进入个人助理（第 21.12.5 节，ADR-304）：
//   - 只受理绑定主人（ilink_user_id）发来的用户消息，按消息 ID 去重；
//   - 进入该绑定专属的 "微信" 会话；任务 source = im_message（autonomous：写操作按规则请员工确认）；
//   - 有推送到微信的待确认项时，先按确认处理（同意 / 拒绝 / 新指示，agent_wechat_confirm.go，ADR-389）；
//   - 该会话有等待回答的追问（非命令审批）时，消息作为回答；
//   - 图片 / 文件 / 视频下载解密后保存到工作区 uploads/，作为本条消息的附件交给助理（agent_wechat_media.go，ADR-477）；
//     无法下载的媒体、同时任务已满、助理不可用时回一条说明。

const wechatReplyMaxRunes = 1800

// wechatInboundResult 是处理一条消息的结果（测试与日志用）。
type wechatInboundResult struct {
	Skipped  bool
	TaskID   *uuid.UUID
	Answered bool
	// Working 是交给助理处理的任务（新建任务或回答追问后恢复的任务），用于显示"正在输入"（ADR-322）。
	Working *uuid.UUID
}

func wechatMsgKey(m ilink.Message) string {
	if k := m.Key(); k != "" {
		return k
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%s", m.FromUserID, m.CreateTimeMs, m.Text())))
	return "h:" + hex.EncodeToString(sum[:12])
}

// wechatLink 把平台页面路径变成绝对地址；未配置 server.public_url 时返回空串。
func (s *Service) wechatLink(path string) string {
	base := strings.TrimRight(strings.TrimSpace(s.d.PublicURL), "/")
	if base == "" {
		return ""
	}
	return base + path
}

func wechatConvPath(conv uuid.UUID, task *uuid.UUID) string {
	p := "/assistant/c/" + conv.String()
	if task != nil {
		p += "?task=" + task.String()
	}
	return p
}

// withLink 在文本后附 "<提示>：<链接>"；没有链接时给出平台内位置。
func (s *Service) withLink(text, hint, path string) string {
	if l := s.wechatLink(path); l != "" {
		return text + "\n" + hint + "：" + l
	}
	return text + "\n（请打开 " + brand.Name + " 的助理查看）"
}

// wechatEnqueueTx 把一条微信消息放入出站队列（按 dedupKey 去重）。
func (s *Service) wechatEnqueueTx(ctx context.Context, tx pgx.Tx, b *wechatBinding, dedupKey, kind, text string, task *uuid.UUID) error {
	if _, err := tx.Exec(ctx, wechatQ("outbox_insert"), s.d.NewID(), b.ID, b.UserID, dedupKey, kind, text, task, s.d.Now()); err != nil {
		return fmt.Errorf("微信消息入队: %w", err)
	}
	return nil
}

// wechatEnqueuePartsTx 把分条的回复按顺序入队：第 1 条用 dedupKey，其后依次加 "#2"、"#3"；
// created_at 逐条递增 1 微秒，投递按此顺序，且前一条未送达时后一条不会抢先发出（outbox_due）。
func (s *Service) wechatEnqueuePartsTx(ctx context.Context, tx pgx.Tx, b *wechatBinding, dedupKey, kind string, parts []string, task *uuid.UUID) error {
	now := s.d.Now()
	for i, p := range parts {
		key := dedupKey
		if i > 0 {
			key = fmt.Sprintf("%s#%d", dedupKey, i+1)
		}
		if _, err := tx.Exec(ctx, wechatQ("outbox_insert_part"), s.d.NewID(), b.ID, b.UserID, key, kind, p, task, now, now.Add(time.Duration(i)*time.Microsecond)); err != nil {
			return fmt.Errorf("微信消息入队: %w", err)
		}
	}
	return nil
}

// handleWechatMessage 处理 getupdates 收到的一条消息。
func (s *Service) handleWechatMessage(ctx context.Context, b *wechatBinding, m ilink.Message) (wechatInboundResult, error) {
	if m.MessageType != ilink.MessageTypeUser || b.WechatUserID == "" || m.FromUserID != b.WechatUserID {
		return wechatInboundResult{Skipped: true}, nil
	}
	key := wechatMsgKey(m)
	text := strings.TrimSpace(m.Text())
	if r := []rune(text); len(r) > personalChatMaxMessageLen {
		text = string(r[:personalChatMaxMessageLen])
	}
	var out wechatInboundResult
	var answerTask *uuid.UUID
	var confirmPlan *wechatPlan
	media := s.wechatSaveMedia(ctx, b, key, m) // 事务前下载并保存（ADR-477）
	duplicate := false
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.d.Now()
		tag, err := tx.Exec(ctx, wechatQ("inbound_insert"), b.ID, key, now)
		if err != nil {
			return fmt.Errorf("记录微信消息: %w", err)
		}
		if tag.RowsAffected() == 0 {
			out.Skipped, duplicate = true, true // 重复消息
			return nil
		}
		if _, err := tx.Exec(ctx, wechatQ("binding_context"), b.ID, m.ContextToken, now); err != nil {
			return fmt.Errorf("保存微信会话凭据: %w", err)
		}
		reply := func(text string) error {
			return s.wechatEnqueueTx(ctx, tx, b, "in:"+b.ID.String()+":"+key, "system", text, nil)
		}
		// 员工离职 / 停用、助理未启用或被暂停：说明后结束
		var live bool
		if err := tx.QueryRow(ctx, wechatQ("user_live"), b.UserID).Scan(&live); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("读取员工状态: %w", err)
		}
		if !live {
			out.Skipped = true
			return nil
		}
		if s.AssistantDisabled() {
			return reply("AI 助理暂时没有开启，请联系管理员。")
		}
		list, err := loadAssistantSuspensions(ctx, tx)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(list, func(e assistantSuspension) bool { return e.UserID == b.UserID }) {
			return reply("管理员已暂停你的 AI 助理，如有疑问请联系管理员。")
		}
		conv, err := s.wechatConversationTx(ctx, tx, b, now)
		if err != nil {
			return err
		}
		if note := media.failureNote(); note != "" {
			if err := reply(s.withLink(note, "打开对话", wechatConvPath(conv, nil))); err != nil {
				return err
			}
			if text == "" && len(media.items()) == 0 {
				return nil
			}
			reply = func(text string) error { // 同一条入站消息的第二条回复用不同的去重键
				return s.wechatEnqueueTx(ctx, tx, b, "in2:"+b.ID.String()+":"+key, "system", text, nil)
			}
		}
		if text == "" && len(media.items()) == 0 {
			out.Skipped = true
			return nil
		}
		// 有待确认：先按确认处理（优先于等待回答的追问，ADR-389）
		if text != "" { // 只有附件时不按确认词处理
			plan, err := s.wechatConfirmPlanTx(ctx, tx, b, text, now)
			if err != nil {
				return err
			}
			if plan != nil {
				confirmPlan = plan
				return s.wechatAudit(ctx, tx, b.UserID, "platform.assistant.wechat.message", map[string]any{
					"conversationId": conv, "chars": len([]rune(text)), "kind": "confirm",
				})
			}
		}
		// 等待回答的追问：本条作为回答（命令审批除外）
		var qid uuid.UUID
		err = tx.QueryRow(ctx, wechatQ("waiting_question"), conv, b.UserID, agentBashApprovePrefix+"%", now).Scan(&qid)
		switch {
		case err == nil:
			answerTask = &qid
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("读取等待回答的追问: %w", err)
		}
		taskID, busy, err := s.startWechatTurnTx(ctx, tx, b, conv, text, media.items(), now)
		if err != nil {
			return err
		}
		if busy {
			return reply(s.withLink("我手上同时在做 3 件事，等其中一件完成再发给我", "在平台查看", "/assistant"))
		}
		out.TaskID = &taskID
		out.Working = &taskID
		if _, err := tx.Exec(ctx, wechatQ("inbound_set_task"), b.ID, key, taskID); err != nil {
			return fmt.Errorf("记录微信消息任务: %w", err)
		}
		auditArgs := map[string]any{"conversationId": conv, "taskId": taskID, "chars": len([]rune(text)), "kind": "message"}
		if len(media.items()) > 0 {
			auditArgs["files"] = len(media.items())
		}
		return s.wechatAudit(ctx, tx, b.UserID, "platform.assistant.wechat.message", auditArgs)
	})
	if duplicate || err != nil {
		media.discard(ctx) // 重复消息或事务失败：删掉本次保存的文件
	}
	if err == nil && confirmPlan != nil {
		working, perr := s.applyWechatPlan(ctx, b, key, confirmPlan)
		if perr != nil {
			return out, perr
		}
		out.Answered, out.Working = working != nil, working
		return out, nil
	}
	if err != nil || answerTask == nil {
		return out, err
	}
	// 回答追问（独立事务，复用 AnswerAgentUserQuestion：写检查点并恢复任务）
	answer, _ := json.Marshal(map[string]string{"reply": wechatAnswerText(text, media.items())})
	uid := b.UserID
	if _, aerr := s.AnswerAgentUserQuestion(ctx, *answerTask, answer, &uid); aerr != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("微信回答追问失败", "taskId", answerTask.String(), "err", aerr)
		}
		return out, s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			return s.wechatEnqueueTx(ctx, tx, b, "ans:"+b.ID.String()+":"+key, "system",
				s.withLink("这个问题已经过期或已在平台回答，没能转给助理", "在平台查看", "/assistant"), nil)
		})
	}
	out.Answered = true
	out.Working = answerTask
	return out, s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return s.wechatAudit(ctx, tx, b.UserID, "platform.assistant.wechat.message", map[string]any{
			"taskId": *answerTask, "chars": len([]rune(text)), "kind": "answer",
		})
	})
}

// wechatConversationTx 返回绑定专属的 "微信" 会话；不存在（首次或被删除）时创建。
func (s *Service) wechatConversationTx(ctx context.Context, tx pgx.Tx, b *wechatBinding, now time.Time) (uuid.UUID, error) {
	if b.ConversationID != nil {
		var ok bool
		if err := tx.QueryRow(ctx, wechatQ("conversation_exists"), *b.ConversationID, b.UserID).Scan(&ok); err != nil {
			return uuid.Nil, fmt.Errorf("读取微信会话: %w", err)
		}
		if ok {
			return *b.ConversationID, nil
		}
	}
	id := s.d.NewID()
	if _, err := tx.Exec(ctx, wechatQ("conversation_insert"), id, b.UserID, wechatConvTitle, now); err != nil {
		return uuid.Nil, fmt.Errorf("创建微信会话: %w", err)
	}
	if _, err := tx.Exec(ctx, wechatQ("binding_set_conversation"), b.ID, id, now); err != nil {
		return uuid.Nil, fmt.Errorf("记录微信会话: %w", err)
	}
	b.ConversationID = &id
	return id, nil
}

// startWechatTurnTx 在 "微信" 会话里开始一轮：写会话消息、创建任务（与 personalChat 相同的配额与会话规则）。
// 同时运行的任务已达上限时返回 busy。
func (s *Service) startWechatTurnTx(ctx context.Context, tx pgx.Tx, b *wechatBinding, conv uuid.UUID, text string, attachments []agentAttachment, now time.Time) (uuid.UUID, bool, error) {
	me := b.UserID
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "agent:user:"+me.String()); err != nil {
		return uuid.Nil, false, fmt.Errorf("锁定用户任务计数: %w", err)
	}
	// 用户对话（priority 100）有独立名额：后台任务占满时仍可发起（ADR-473）。
	free, err := userSlotFreeTx(ctx, tx, me, uuid.Nil, true, MaxActiveTasksPerUser)
	if err != nil {
		return uuid.Nil, false, err
	}
	if !free {
		return uuid.Nil, true, nil
	}
	var locked uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM platform.assistant_conversation WHERE id = $1 FOR UPDATE`, conv).Scan(&locked); err != nil {
		return uuid.Nil, false, fmt.Errorf("锁定微信会话: %w", err)
	}
	sessionID, runtimeID, err := s.resolvePersonalSessionTx(ctx, tx, me, conv, now)
	if err != nil {
		return uuid.Nil, false, err
	}
	task, err := s.CreateTaskTx(ctx, tx, CreateTaskInput{
		ConversationID: conv,
		UserID:         me,
		Goal:           agentAttachmentsGoal(text, attachments),
		Source:         []string{SourceIMMessage},
		AllowedCaps:    []string{contract.AgentAllCaps},
		Budget:         json.RawMessage(`{}`), // 与个人助理一致：默认不设数量上限，只按余额/预算控制（ADR-307）
		SessionID:      sessionID,
		UserRuntimeID:  runtimeID,
		Priority:       100,
	})
	if err != nil {
		return uuid.Nil, false, err
	}
	var seq int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM platform.assistant_message WHERE conversation_id = $1`, conv).Scan(&seq); err != nil {
		return uuid.Nil, false, fmt.Errorf("分配消息序号: %w", err)
	}
	blocks := []map[string]any{{"type": "text", "text": text}}
	if len(attachments) > 0 { // 微信图片 / 文件（ADR-477）：与 personal.chat 的附件同一存法（ADR-431）
		attJSON, _ := json.Marshal(attachments)
		if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = COALESCE(used, '{}'::jsonb) || jsonb_build_object('attachments', $2::jsonb) WHERE id = $1`,
			task.ID, string(attJSON)); err != nil {
			return uuid.Nil, false, fmt.Errorf("保存任务附件: %w", err)
		}
		blocks = append(blocks, map[string]any{"type": "attachments", "items": attachments})
	}
	content, _ := json.Marshal(blocks)
	resultJSON, _ := json.Marshal(map[string]any{"taskId": task.ID, "stream": true, "channel": "wechat"})
	if _, err := tx.Exec(ctx, `INSERT INTO platform.assistant_message (conversation_id, seq, role, content, result, created_at)
VALUES ($1, $2, 'user', $3::jsonb, $4::jsonb, $5)`, conv, seq, string(content), string(resultJSON), now); err != nil {
		return uuid.Nil, false, fmt.Errorf("写入会话消息: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.assistant_conversation SET updated_at = $2 WHERE id = $1`, conv, now); err != nil {
		return uuid.Nil, false, fmt.Errorf("更新会话时间: %w", err)
	}
	return task.ID, false, nil
}

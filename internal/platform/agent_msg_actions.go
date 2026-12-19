package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 第六轮 r6msg（第 21.3.4.5 节）：
//   - 回答反馈 platform.assistant.feedback.set / list / stats（ADR-331）；
//   - 编辑重发 / 重新生成：personal.chat 的 replaceFrom（ADR-332，personalChatReplaceTx）；
//   - 会话自动标题：首轮完成后用 light 用途模型生成（ADR-333，agentAutoTitle）。

//go:embed agent_msg_actions.sql
var msgActionsSQLText string

var msgActionsSQL = parseNamedSQL(msgActionsSQLText)

func msgQ(name string) string { return namedQ(msgActionsSQL, "agent_msg_actions.sql", name) }

const (
	feedbackCommentMax  = 500
	feedbackStatsDays   = 30
	autoTitleMaxRunes   = 20
	autoTitleInputRunes = 800
	autoTitleTimeout    = 20 * time.Second
	// autoTitleMaxTokens 给推理模型留足预算：推理模型会先思考再输出，64 个 token 常被思考用光、没有正文（B2，ADR-365）。
	autoTitleMaxTokens = 1024
	autoTitleAttempts  = 2 // 没有正文时重试一次
	autoTitleSystem    = "你为员工与 AI 助理的对话起标题。只输出标题本身：不超过 12 个汉字（或 6 个英文单词），概括员工要办的事，" +
		"用业务说法，不要引号、句号、表情、前缀（如“标题：”）。"
)

var feedbackReasons = []string{"inaccurate", "incomplete", "verbose", "unsafe", "other"}

// ---------- 回答反馈（ADR-331）----------

func (s *Service) assistantFeedbackSpecs() []contract.CapabilitySpec {
	taskID := prop("taskId", uuidType)
	reasonEnum := `{"type":"string","enum":["inaccurate","incomplete","verbose","unsafe","other"]}`
	exConv, exTask := agentTaskExampleConversation, agentTaskExampleDone

	set := mutationSpec("platform.assistant.feedback.set", "评价助理回答",
		"对本人一个助理任务的回答点赞或点踩（一个任务一条，覆盖式）；rating = none 取消。点踩时可选原因与补充说明（≤ 500 字）。",
		contract.RiskLow, false,
		taskID+","+prop("rating", `{"type":"string","enum":["up","down","none"]}`)+","+prop("reason", reasonEnum)+","+
			prop("comment", `{"type":"string","maxLength":500}`),
		outSchema(`"taskId":`+uuidType+`,"rating":{"type":"string","enum":["up","down","none"]}`, "taskId", "rating"),
		[]string{"taskId", "rating"}, s.assistantFeedbackSet,
		ex("点踩并说明原因", `{"taskId":"`+exTask+`","rating":"down","reason":"inaccurate","comment":"合同数量不对"}`,
			`{"taskId":"`+exTask+`","rating":"down"}`))
	uiOnly(&set)
	set.Scopes = []string{"platform:write"}

	itemOut := outSchema(`"taskId":`+uuidType+`,"rating":{"type":"string","enum":["up","down"]},"reason":`+reasonEnum+
		`,"comment":{"type":"string"},"updatedAt":`+dateTime, "taskId", "rating", "updatedAt")
	list := querySpec("platform.assistant.feedback.list", "我在会话中的回答评价",
		"列出本人在一个个人助理会话中对各任务回答的评价（用于恢复赞 / 踩状态）。会话不存在或不属于本人时 not_found。",
		prop("conversationId", uuidType),
		outSchema(`"items":{"type":"array","items":`+itemOut+`}`, "items"), s.assistantFeedbackList,
		ex("会话里的评价", `{"conversationId":"`+exConv+`"}`, `{"items":[]}`))
	list.Input = json.RawMessage(objSchema(prop("conversationId", uuidType), "conversationId"))
	uiOnly(&list)

	recentOut := outSchema(`"taskId":`+uuidType+`,"reason":{"type":"string"},"comment":{"type":"string"},"updatedAt":`+dateTime+
		`,"userName":{"type":"string"},"question":{"type":"string"}`, "taskId", "comment", "updatedAt", "userName", "question")
	stats := querySpec("platform.assistant.feedback.stats", "助理回答评价统计",
		"近 N 天（默认 30）员工对助理回答的赞 / 踩数量、踩的原因分布与最近 20 条带说明的踩。仅平台管理员。",
		prop("days", `{"type":"integer","minimum":1,"maximum":365,"default":30}`),
		outSchema(`"days":{"type":"integer"},"up":{"type":"integer"},"down":{"type":"integer"},`+
			`"reasons":{"type":"array","items":{"type":"object","properties":{"reason":{"type":"string"},"count":{"type":"integer"}},"required":["reason","count"]}},`+
			`"recent":{"type":"array","items":`+recentOut+`}`, "days", "up", "down", "reasons", "recent"),
		s.assistantFeedbackStats,
		ex("近 30 天", `{}`, `{"days":30,"up":12,"down":3,"reasons":[{"reason":"inaccurate","count":2}],"recent":[]}`))
	uiOnly(&stats)
	return []contract.CapabilitySpec{set, list, stats}
}

func (s *Service) assistantFeedbackSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		TaskID  uuid.UUID `json:"taskId"`
		Rating  string    `json:"rating"`
		Reason  string    `json:"reason"`
		Comment string    `json:"comment"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var reason, comment *string
	if in.Rating == "down" {
		if in.Reason != "" {
			ok := false
			for _, r := range feedbackReasons {
				ok = ok || r == in.Reason
			}
			if !ok {
				return nil, validation("reason", reasonInvalid, "不支持的原因")
			}
			reason = &in.Reason
		}
		if cm := strings.TrimSpace(in.Comment); cm != "" {
			if utf8.RuneCountInString(cm) > feedbackCommentMax {
				return nil, validation("comment", reasonInvalid, fmt.Sprintf("补充说明不得超过 %d 个字", feedbackCommentMax))
			}
			comment = &cm
		}
	}
	me := c.Principal.UserID
	out := map[string]any{"taskId": in.TaskID, "rating": in.Rating}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var owner uuid.UUID
		var conv *uuid.UUID
		err := tx.QueryRow(ctx, msgQ("feedback_task_owner"), in.TaskID).Scan(&owner, &conv)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && owner != me) {
			return nil, notFound("任务")
		}
		if err != nil {
			return nil, fmt.Errorf("读取任务: %w", err)
		}
		if in.Rating == "none" {
			if _, err := tx.Exec(ctx, msgQ("feedback_delete"), in.TaskID, me); err != nil {
				return nil, fmt.Errorf("取消评价: %w", err)
			}
		} else if _, err := tx.Exec(ctx, msgQ("feedback_upsert"), in.TaskID, me, conv, in.Rating, reason, comment, s.d.Now()); err != nil {
			return nil, fmt.Errorf("保存评价: %w", err)
		}
		// 审计不记录补充说明正文
		auditArgs, _ := json.Marshal(map[string]any{"taskId": in.TaskID, "rating": in.Rating, "reason": in.Reason, "commentChars": utf8.RuneCountInString(in.Comment)})
		return &outcome{Value: out, AuditArgs: auditArgs}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

type feedbackItem struct {
	TaskID    uuid.UUID `json:"taskId"`
	Rating    string    `json:"rating"`
	Reason    string    `json:"reason,omitempty"`
	Comment   string    `json:"comment,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (s *Service) assistantFeedbackList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConversationID uuid.UUID `json:"conversationId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	items := []feedbackItem{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var owner uuid.UUID
		var kind string
		err := tx.QueryRow(ctx, msgQ("feedback_conversation_owner"), in.ConversationID).Scan(&owner, &kind)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (owner != c.Principal.UserID || kind != "personal")) {
			return notFound("会话")
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, msgQ("feedback_list"), in.ConversationID, c.Principal.UserID)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (feedbackItem, error) {
			var it feedbackItem
			var reason, comment *string
			err := r.Scan(&it.TaskID, &it.Rating, &reason, &comment, &it.UpdatedAt)
			if reason != nil {
				it.Reason = *reason
			}
			if comment != nil {
				it.Comment = *comment
			}
			return it, err
		})
		return err
	})
	if err != nil {
		if ce := contract.AsError(err); ce != nil {
			return nil, ce
		}
		return nil, fmt.Errorf("读取回答评价: %w", err)
	}
	if items == nil {
		items = []feedbackItem{}
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) assistantFeedbackStats(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Days int `json:"days"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Days <= 0 {
		in.Days = feedbackStatsDays
	}
	since := s.d.Now().Add(-time.Duration(in.Days) * 24 * time.Hour)
	type reasonCount struct {
		Reason string `json:"reason"`
		Count  int    `json:"count"`
	}
	type recentItem struct {
		TaskID    uuid.UUID `json:"taskId"`
		Reason    string    `json:"reason,omitempty"`
		Comment   string    `json:"comment"`
		UpdatedAt time.Time `json:"updatedAt"`
		UserName  string    `json:"userName"`
		Question  string    `json:"question"`
	}
	var up, down int
	reasons := []reasonCount{}
	recent := []recentItem{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, msgQ("feedback_stats_totals"), since).Scan(&up, &down); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, msgQ("feedback_stats_reasons"), since)
		if err != nil {
			return err
		}
		reasons, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (reasonCount, error) {
			var x reasonCount
			return x, r.Scan(&x.Reason, &x.Count)
		})
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, msgQ("feedback_stats_recent"), since)
		if err != nil {
			return err
		}
		recent, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (recentItem, error) {
			var x recentItem
			var reason *string
			err := r.Scan(&x.TaskID, &reason, &x.Comment, &x.UpdatedAt, &x.UserName, &x.Question)
			if reason != nil {
				x.Reason = *reason
			}
			return x, err
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("统计回答评价: %w", err)
	}
	if reasons == nil {
		reasons = []reasonCount{}
	}
	if recent == nil {
		recent = []recentItem{}
	}
	return result(map[string]any{"days": in.Days, "up": up, "down": down, "reasons": reasons, "recent": recent}), nil
}

// ---------- 编辑重发 / 重新生成（ADR-332）----------

// personalChatReplaceTx 在 personal.chat 的事务内（会话行已锁定）把 replaceFrom 任务所在轮次及之后各轮的消息标记为已替换。
// 要求：该任务属于本会话、对应的员工消息未被替换、这些轮次的任务都已结束。
// 替换的是首轮时，标题回到新问题原话（newTitle）并重新等待自动生成（ADR-365）。
func (s *Service) personalChatReplaceTx(ctx context.Context, tx pgx.Tx, convID, replaceFrom uuid.UUID, newTitle string, now time.Time) error {
	var taskConv *uuid.UUID
	var seq int
	err := tx.QueryRow(ctx, msgQ("replace_target"), replaceFrom).Scan(&taskConv, &seq)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (taskConv == nil || *taskConv != convID)) {
		return validation("replaceFrom", reasonInvalid, "要重新开始的那一轮不在这个对话里，请刷新后再试")
	}
	if err != nil {
		return fmt.Errorf("读取要替换的轮次: %w", err)
	}
	var active int
	if err := tx.QueryRow(ctx, msgQ("replace_active_count"), convID, seq).Scan(&active); err != nil {
		return fmt.Errorf("检查进行中的任务: %w", err)
	}
	if active > 0 {
		return contract.Errorf(contract.CodeConflict, "还有进行中的任务，请先停止")
	}
	// 被替换的回答不再留在工作日志里（U7，ADR-367）
	if err := s.agentDailyLogDropSupersededTx(ctx, tx, convID, seq); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, msgQ("replace_supersede"), convID, seq, now); err != nil {
		return fmt.Errorf("替换之前的对话: %w", err)
	}
	if _, err := tx.Exec(ctx, msgQ("title_reset_after_replace"), convID, newTitle); err != nil {
		return fmt.Errorf("重置会话标题: %w", err)
	}
	return nil
}

// ---------- 会话自动标题（ADR-333）----------

// bounded: 按 *Service 实例一项（进程内只有一个 Service）。
var autoTitleFlags sync.Map // *Service -> bool

// SetAgentAutoTitle 开启首轮完成后的自动标题（cmd 接线时开启；测试默认关闭，避免额外的模型调用打乱脚本化模型）。
func (s *Service) SetAgentAutoTitle(on bool) { autoTitleFlags.Store(s, on) }

func (s *Service) agentAutoTitleEnabled() bool {
	v, ok := autoTitleFlags.Load(s)
	return ok && v.(bool)
}

// agentMaybeAutoTitleAsync 在助理回复写入会话后（任务 done）后台生成标题；未开启时什么也不做。
func (s *Service) agentMaybeAutoTitleAsync(ctx context.Context, taskID uuid.UUID) {
	if !s.agentAutoTitleEnabled() {
		return
	}
	run.Go(context.WithoutCancel(ctx), "agent-auto-title", func(c context.Context) error {
		s.agentAutoTitle(c, taskID)
		return nil
	}, run.LogError)
}

// agentAutoTitle 为任务所在的个人助理会话生成标题：只在任务已完成（或被停止且已有回复 / 步骤）且会话标题来源仍为 message 时进行；
// 结果为空时重试一次；模型失败或仍为空时保留截断原话并记 WARN。无论成败都把来源改为 auto，之后不再生成
// （编辑首条消息重新运行时来源会回到 message，见 personalChatReplaceTx）。
func (s *Service) agentAutoTitle(ctx context.Context, taskID uuid.UUID) {
	var convID uuid.UUID
	var state string
	var userContent, replyContent []byte
	var hasSteps bool
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, msgQ("title_candidate"), taskID).Scan(&convID, &state, &userContent, &replyContent, &hasSteps)
	})
	if err != nil || !agentAutoTitleState(TaskState(state), strings.TrimSpace(messageText(userContent)) != "",
		strings.TrimSpace(messageText(replyContent)) != "", hasSteps) {
		return
	}
	title := ""
	opts := s.agentRuntimeOptions()
	if task, terr := s.GetTask(ctx, taskID); terr == nil && opts.Model != nil {
		question := truncateAgentRunes(messageText(userContent), autoTitleInputRunes)
		reply := truncateAgentRunes(messageText(replyContent), autoTitleInputRunes)
		if strings.TrimSpace(reply) == "" {
			reply = "（员工中途停止了这件事，助理还没有给出回答）"
		}
		for attempt := 1; attempt <= autoTitleAttempts && title == ""; attempt++ {
			req := AgentModelRequest{Purpose: "light", System: autoTitleSystem, MaxTokens: autoTitleMaxTokens,
				Messages: []AgentMessage{{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText,
					Text: "员工的话：\n" + question + "\n\n助理的回答（节选）：\n" + reply + "\n\n请给这段对话起标题。"}}}}}
			cctx, cancel := context.WithTimeout(ctx, autoTitleTimeout)
			resp, merr := s.agentMeteredCall(cctx, task, opts, &req)
			cancel()
			if merr != nil {
				if s.d.Logger != nil {
					s.d.Logger.WarnContext(ctx, "生成会话标题失败，保留原话", "taskId", taskID.String(), "err", merr)
				}
				break
			}
			if resp != nil {
				var sb strings.Builder
				for _, b := range resp.Content {
					if b.Type == AgentBlockText {
						sb.WriteString(b.Text)
					}
				}
				title = cleanAutoTitle(sb.String())
			}
			if title == "" && attempt == autoTitleAttempts && s.d.Logger != nil {
				stop := ""
				if resp != nil {
					stop = resp.StopReason
				}
				s.d.Logger.WarnContext(ctx, "模型没有给出会话标题（可能输出预算被思考用光），保留原话",
					"taskId", taskID.String(), "stopReason", stop)
			}
		}
	}
	if err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, msgQ("title_set"), convID, title)
		return err
	}); err != nil && s.d.Logger != nil {
		s.d.Logger.Warn("写入会话标题失败", "conversationId", convID.String(), "err", err)
	}
}

// agentAutoTitleState 判断任务状态是否该起标题：完成的任务照旧；被停止（cancelled）的任务要有员工消息，
// 并且已经有回复或步骤（N5，ADR-372）——否则侧栏会一直显示首句原话。
func agentAutoTitleState(state TaskState, hasQuestion, hasReply, hasSteps bool) bool {
	switch state {
	case TaskDone:
		return true
	case TaskCancelled:
		return hasQuestion && (hasReply || hasSteps)
	}
	return false
}

// cleanAutoTitle 清洗模型给出的标题：取第一行非空文字，去掉 "标题：" 前缀、引号书名号与句末标点，最多 20 字。
func cleanAutoTitle(raw string) string {
	raw = stripThinkTags(raw)
	line := ""
	for _, l := range strings.Split(raw, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			line = l
			break
		}
	}
	for _, p := range []string{"标题：", "标题:", "Title:", "title:"} {
		line = strings.TrimSpace(strings.TrimPrefix(line, p))
	}
	line = strings.Trim(line, "#*`\"'“”‘’「」『』《》【】 \t")
	line = strings.TrimRight(line, "。.!！?？,，;；:：、 ")
	line = strings.Trim(line, "\"'“”‘’「」『』《》【】 ")
	return strings.TrimSpace(truncateAgentRunes(line, autoTitleMaxRunes))
}

// stripThinkTags 去掉推理模型写进正文的 <think>…</think> 段；没有闭合的思考段整段丢弃（ADR-365）。
func stripThinkTags(raw string) string {
	for {
		i := strings.Index(raw, "<think>")
		if i < 0 {
			return raw
		}
		j := strings.Index(raw[i:], "</think>")
		if j < 0 {
			return raw[:i]
		}
		raw = raw[:i] + raw[i+j+len("</think>"):]
	}
}

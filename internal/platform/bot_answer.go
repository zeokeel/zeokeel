package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 企业机器人轻量问答服务（第 23 章 6.2，ADR-392）：不进员工的 Agent 任务循环。
//   1. 取「机器人 + 渠道 + 对方」最近几轮上下文；
//   2. 模型在绑定的知识库内检索（kb_search / kb_read_page，访问判定按机器人主体），最多 4 轮；
//   3. 生成回答，平台附上读过的页面作为引用；查不到时回复机器人配置的提示语；
//   4. 记录对话与用量（计到机器人所属部门）。
// 渠道层（r7channel / r7embed）通过 BotAnswer 调用，网页试用通过 platform.bot.trial。

// BotQuestion 是渠道收到的一条提问。
type BotQuestion struct {
	BotID     uuid.UUID
	Channel   string // wecom | feishu | dingtalk | web | mp；管理后台网页试用为 trial
	PeerKey   string // 对方标识（单聊为人，群聊为群），同一对方共享上下文
	IsGroup   bool
	Text      string
	MessageID string // 渠道消息 ID（去重）；可为空
}

// BotReplySink 接收回答：支持流式的渠道逐段收到 Delta，最后都会收到一次 Done（完整回答与引用）；不支持流式的渠道只用 Done。
// Done 的 final 是完整回答（查不到时为机器人的提示语），流式渠道可以用它整体替换已显示的内容。
type BotReplySink interface {
	Delta(text string)
	Done(final string, citations []BotCitation)
}

// BotAnswerIDSink 是 BotReplySink 的可选扩展：在 Done 之前收到回答的消息 ID（赞踩用，platform.bot.feedback / BotFeedback）。
type BotAnswerIDSink interface {
	Answered(messageID uuid.UUID)
}

// ErrBotDuplicateMessage 表示同一条渠道消息（MessageID）已经回答过：不调用 sink，渠道不必再回复。
var ErrBotDuplicateMessage = errors.New("这条消息已经回答过")

// botBusyText 是出错（模型不可用、额度用完等）时回复提问人的话；具体原因记在对话记录里给管理员看。
const botBusyText = "抱歉，我暂时无法回答，请稍后再试。"

const (
	botHistoryLimit     = 6 // 最近 3 轮
	botHistoryWindow    = 2 * time.Hour
	botMaxToolRounds    = 4
	botMaxOutputTokens  = 2000
	botQuestionMaxRunes = 2000
	botToolResultMax    = 12_000
)

// AgentBillingBindingKey 是计费模型适配的可选扩展：按「AI 模型」页中已保存模型的 key 解析并冻结（机器人指定模型，ADR-392）。
type AgentBillingBindingKey interface {
	BillingBindingKey(ctx context.Context, key string) (modelID string, binding any, err error)
}

// botAnswerOutcome 是一次问答的结果（试用能力返回给界面）。
type botAnswerOutcome struct {
	MessageID uuid.UUID
	Text      string
	Citations []BotCitation
	Answered  bool
}

// BotAnswer 回答一条提问。返回错误时：
//   - 机器人不存在（not_found）、已停用（unavailable）、提问为空（invalid_input）、重复消息（ErrBotDuplicateMessage）：没有调用 Done；
//   - 其他错误（模型不可用、额度不足、读库失败）：已经用 Done 回复了一句业务化提示，渠道只需记日志。
func (s *Service) BotAnswer(ctx context.Context, q BotQuestion, sink BotReplySink) error {
	_, err := s.botAnswer(ctx, q, sink)
	return err
}

func botValidChannel(ch string) bool {
	if ch == botChannelTrial {
		return true
	}
	_, ok := botChannelKindOf(ch)
	return ok
}

// botRun 是一次问答的运行状态。
type botRun struct {
	bot      botRow
	convID   uuid.UUID
	answerID uuid.UUID
	calls    int
	in, out  int64
	cost     int64 // 微元
	modelID  string
	reads    []BotCitation
	hits     []BotCitation
}

func (s *Service) botAnswer(ctx context.Context, q BotQuestion, sink BotReplySink) (botAnswerOutcome, error) {
	start := s.d.Now()
	q.Text = strings.TrimSpace(q.Text)
	if q.Text == "" {
		return botAnswerOutcome{}, contract.Errorf(contract.CodeInvalidInput, "提问不能为空")
	}
	if rs := []rune(q.Text); len(rs) > botQuestionMaxRunes {
		q.Text = string(rs[:botQuestionMaxRunes])
	}
	q.PeerKey = strings.TrimSpace(q.PeerKey)
	if q.PeerKey == "" || utf8.RuneCountInString(q.PeerKey) > 200 {
		return botAnswerOutcome{}, contract.Errorf(contract.CodeInvalidInput, "对方标识不合法")
	}
	if !botValidChannel(q.Channel) {
		return botAnswerOutcome{}, contract.Errorf(contract.CodeInvalidInput, "未知的渠道 %s", q.Channel)
	}
	if utf8.RuneCountInString(q.MessageID) > 200 {
		q.MessageID = ""
	}
	run := &botRun{answerID: s.d.NewID()}
	var kbs []kbAgentEntry
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if run.bot, err = loadBotTx(ctx, tx, q.BotID); err != nil {
			return err
		}
		refs, err := loadBotKBsTx(ctx, tx, q.BotID)
		if err != nil {
			return err
		}
		for i, k := range refs {
			if i >= kbAgentInjectMax {
				break
			}
			e := kbAgentEntry{ID: k.ID, Name: k.Name, Description: k.Description, Pages: k.Pages}
			if k.Pages > 0 {
				pages, err := loadKBPagesBriefTx(ctx, tx, k.ID)
				if err != nil {
					return err
				}
				e.Top = kbTopSegments(pages)
			}
			kbs = append(kbs, e)
		}
		return nil
	})
	if err != nil {
		return botAnswerOutcome{}, err
	}
	if !run.bot.Enabled && q.Channel != botChannelTrial {
		return botAnswerOutcome{}, contract.Errorf(contract.CodeUnavailable, "机器人「%s」已停用", run.bot.Name)
	}

	// 记提问（同一外部消息只回答一次）并取上下文。
	var history []botHistoryRow
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, botQ("bot_conversation_upsert"), s.d.NewID(), q.BotID, q.Channel, q.PeerKey, q.IsGroup, start).Scan(&run.convID); err != nil {
			return fmt.Errorf("记录机器人对话: %w", err)
		}
		rows, err := tx.Query(ctx, botQ("bot_history"), run.convID, start.Add(-botHistoryWindow), botHistoryLimit)
		if err != nil {
			return fmt.Errorf("读取机器人上下文: %w", err)
		}
		for rows.Next() {
			var h botHistoryRow
			if err := rows.Scan(&h.Role, &h.Content); err != nil {
				rows.Close()
				return err
			}
			history = append(history, h)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx, botQ("bot_message_insert"), s.d.NewID(), run.convID, q.BotID, q.Channel, "user", q.Text, "", "[]", true, "",
			"", q.MessageID, "", 0, 0, 0, "0", 0, start).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBotDuplicateMessage
		}
		return err
	})
	if err != nil {
		return botAnswerOutcome{}, err
	}

	finish := func(text string, answered bool, citations []BotCitation, cause error) (botAnswerOutcome, error) {
		if citations == nil {
			citations = []BotCitation{}
		}
		errText := ""
		if cause != nil {
			errText = truncateAgentRunes(botErrorText(cause), 500)
		}
		gap := ""
		if !answered {
			gap = "open"
		}
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		now := s.d.Now()
		werr := s.platformWrite(bg, func(ctx context.Context, tx pgx.Tx) error {
			var id uuid.UUID
			if err := tx.QueryRow(ctx, botQ("bot_message_insert"), run.answerID, run.convID, q.BotID, q.Channel, "assistant", text, q.Text,
				string(botJSON(citations)), answered, errText, gap, "", run.modelID, run.calls, run.in, run.out, formatBillingAmount(run.cost),
				int(now.Sub(start).Milliseconds()), now).Scan(&id); err != nil {
				return fmt.Errorf("记录机器人回答: %w", err)
			}
			_, err := tx.Exec(ctx, `UPDATE platform.bot_conversation SET last_at = $2 WHERE id = $1`, run.convID, now)
			return err
		})
		if werr == nil {
			if idSink, ok := sink.(BotAnswerIDSink); ok {
				idSink.Answered(run.answerID)
			}
		}
		sink.Done(text, citations)
		out := botAnswerOutcome{MessageID: run.answerID, Text: text, Citations: citations, Answered: answered}
		if cause != nil {
			return out, cause
		}
		return out, werr
	}

	if len(kbs) == 0 {
		return finish(run.bot.FallbackText, false, nil, nil)
	}
	opts := s.agentRuntimeOptions()
	if opts.Model == nil {
		return finish(botBusyText, false, nil, contract.Errorf(contract.CodeUnavailable, "AI 模型尚未配置或未启用"))
	}
	modelID, binding, err := s.botBinding(ctx, opts, run.bot.ModelKey)
	if err != nil {
		return finish(botBusyText, false, nil, contract.Wrap(contract.CodeUnavailable, err, "AI 模型配置不可用"))
	}
	run.modelID = modelID

	system := buildBotSystemPrompt(run.bot, kbs)
	msgs := botAppendQuestion(botHistoryMessages(history), q.Text)
	gate := newBotGate()
	for round := 0; ; round++ {
		tools := botToolDefs()
		if round >= botMaxToolRounds {
			tools = nil // 检索轮数用完：不再给工具，要求直接回答
			msgs = append(msgs, AgentMessage{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText,
				Text: "检索次数已用完，请根据已经读到的内容直接回答；仍然无法回答时只输出 " + botNoAnswerMarker + "。"}}})
			msgs = botMergeUserTail(msgs)
		}
		req := AgentModelRequest{Model: modelID, Binding: binding, System: system, Messages: msgs, Tools: tools, MaxTokens: botMaxOutputTokens}
		streamed := false
		resp, err := s.botModelCall(ctx, opts, run, &req, func(delta string) {
			streamed = true
			if out := gate.Write(delta); out != "" {
				sink.Delta(out)
			}
		})
		if err != nil {
			return finish(botBusyText, false, nil, err)
		}
		blocks, calls, text := normalizeAgentModelResponse(resp, round)
		if !streamed && text != "" {
			if out := gate.Write(text); out != "" {
				sink.Delta(out)
			}
		}
		if out := gate.Flush(); out != "" {
			sink.Delta(out)
		}
		if len(blocks) > 0 {
			msgs = append(msgs, AgentMessage{Role: AgentRoleAssistant, Content: blocks})
		}
		if len(calls) == 0 || tools == nil {
			break
		}
		var results []AgentContentBlock
		for _, call := range calls {
			raw, isErr := s.runBotKBTool(ctx, run, call)
			results = append(results, agentToolResultBlock(call.ID, string(raw), isErr))
		}
		msgs = append(msgs, AgentMessage{Role: AgentRoleUser, Content: results})
	}
	text, noAnswer := gate.Final()
	if noAnswer || text == "" {
		return finish(run.bot.FallbackText, false, nil, nil)
	}
	return finish(text, true, botCollectCitations(run.reads, run.hits, text), nil)
}

// botMergeUserTail 合并末尾连续的提问消息（工具结果之后追加的收尾说明与工具结果合成一条，保持角色交替）。
func botMergeUserTail(msgs []AgentMessage) []AgentMessage {
	n := len(msgs)
	if n >= 2 && msgs[n-1].Role == AgentRoleUser && msgs[n-2].Role == AgentRoleUser {
		msgs[n-2].Content = append(msgs[n-2].Content, msgs[n-1].Content...)
		return msgs[:n-1]
	}
	return msgs
}

// botErrorText 是记在对话记录里的出错原因（给管理员看）。
func botErrorText(err error) string {
	if ce := contract.AsError(err); ce != nil {
		return ce.Message
	}
	return err.Error()
}

// botBinding 解析本机器人使用的模型：指定了模型 key 时按 key，否则用平台默认模型。
func (s *Service) botBinding(ctx context.Context, opts AgentRuntimeOptions, modelKey string) (string, any, error) {
	if opts.Billing == nil {
		return "", nil, nil
	}
	if modelKey != "" {
		if bk, ok := opts.Billing.(AgentBillingBindingKey); ok {
			if id, b, err := bk.BillingBindingKey(ctx, modelKey); err == nil {
				return id, b, nil
			} else if s.d.Logger != nil {
				// 指定的模型已删除或配置不完整：回落到平台默认模型，不让机器人停摆。
				s.d.Logger.WarnContext(ctx, "机器人指定的模型不可用，改用平台默认模型", "modelKey", modelKey, "err", err)
			}
		}
	}
	if bf, ok := opts.Billing.(AgentBillingBindingFor); ok {
		return bf.BillingBindingFor(ctx, "")
	}
	if bb, ok := opts.Billing.(AgentBillingBinding); ok {
		return bb.BillingBinding(ctx)
	}
	id, err := opts.Billing.BillingModel(ctx)
	return id, nil, err
}

// botModelCall 调用模型并计费：用途 bot，计到机器人所属部门与组织（系统用户名下，不计到个人，ADR-395）。
func (s *Service) botModelCall(ctx context.Context, opts AgentRuntimeOptions, run *botRun, req *AgentModelRequest, onText func(string)) (*AgentModelResponse, error) {
	prompt := agentEstimatePromptTokens(req.System, req.Messages, req.Tools)
	var billRes *BillingReservation
	if req.Model != "" {
		res, err := s.BillingReserveCall(ctx, BillingCallInput{UserID: contract.SystemUserID, Purpose: "bot", ModelID: req.Model,
			PromptTokens: prompt, MaxTokens: int64(req.MaxTokens), RequestID: fmt.Sprintf("bot:%s:%s:%d", run.bot.ID, run.answerID, run.calls),
			DepartmentID: run.bot.DepartmentID, Bot: true})
		if err != nil {
			return nil, err
		}
		billRes = res
	}
	run.calls++
	resp, err := opts.Model.Stream(ctx, *req, onText)
	if err != nil {
		if billRes != nil {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = s.BillingReleaseCall(bg, billRes)
			cancel()
		}
		return nil, fmt.Errorf("调用 AI 模型: %w", err)
	}
	u := agentUsageOrEstimate(resp, prompt)
	run.in += u.InputTokens
	run.out += u.OutputTokens
	if billRes != nil {
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := s.BillingSettleUsage(bg, billRes, BillingUsage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
			CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens, Estimated: u.Estimated}); err == nil {
			_ = s.platformRead(bg, func(ctx context.Context, tx pgx.Tx) error {
				var cost string
				if err := tx.QueryRow(ctx, botQ("bot_usage_cost"), billRes.UsageRecordID).Scan(&cost); err != nil {
					return err
				}
				if v, err := parseBillingAmount(cost); err == nil {
					run.cost += v
				}
				return nil
			})
		}
	}
	return resp, nil
}

func botToolErr(msg string) (json.RawMessage, bool) {
	raw, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg}})
	return raw, true
}

// runBotKBTool 执行机器人的知识库只读工具：每次调用按机器人主体现查可查阅的库（解绑后立即失效）。
func (s *Service) runBotKBTool(ctx context.Context, run *botRun, call agentToolCall) (json.RawMessage, bool) {
	if call.InputError != "" {
		return botToolErr("参数不合法：" + call.InputError)
	}
	var in struct {
		KB    string `json:"kb"`
		Query string `json:"query"`
		Path  string `json:"path"`
		Limit int    `json:"limit"`
	}
	if json.Unmarshal(call.Input, &in) != nil {
		return botToolErr("参数不合法")
	}
	var out any
	var userErr string
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		items, err := kbAccessibleForBotTx(ctx, tx, run.bot.ID)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			userErr = "没有可以查阅的知识库"
			return nil
		}
		switch call.Name {
		case AgentToolKBSearch:
			if strings.TrimSpace(in.Query) == "" {
				userErr = "query 必填（要查找的关键词）"
				return nil
			}
			ids := make([]uuid.UUID, 0, len(items))
			if strings.TrimSpace(in.KB) != "" {
				k, err := kbResolve(items, in.KB)
				if err != nil {
					userErr = err.Error()
					return nil
				}
				ids = append(ids, k.ID)
			} else {
				for _, k := range items {
					ids = append(ids, k.ID)
				}
			}
			limit := in.Limit
			if limit <= 0 || limit > 20 {
				limit = 8
			}
			hits, err := searchKBPagesTx(ctx, tx, ids, in.Query, limit)
			if err != nil {
				return err
			}
			res := make([]map[string]any, 0, len(hits))
			for _, h := range hits {
				res = append(res, map[string]any{"kb": h.KBName, "path": h.Path, "title": h.Title, "summary": h.Summary, "snippet": h.Snippet})
				run.hits = append(run.hits, BotCitation{KBID: h.KBID, KBName: h.KBName, Path: h.Path, Title: h.Title})
			}
			m := map[string]any{"results": res}
			if len(res) == 0 {
				m["note"] = "没有找到相关页面，可以换个关键词再搜"
			}
			out = m
		case AgentToolKBReadPage:
			k, err := kbResolve(items, in.KB)
			if err != nil {
				userErr = err.Error()
				return nil
			}
			if _, err := kbAccessForBotTx(ctx, tx, k.ID, run.bot.ID); err != nil {
				userErr = "没有找到这个知识库"
				return nil
			}
			path, perr := normalizeKBPath(in.Path)
			if perr != nil {
				userErr = "path 不合法"
				return nil
			}
			p, err := loadKBPageTx(ctx, tx, k.ID, path)
			if errors.Is(err, pgx.ErrNoRows) {
				userErr = "知识库「" + k.Name + "」中没有页面 " + path + "，请先用 kb_search 查找"
				return nil
			}
			if err != nil {
				return err
			}
			content := p.Content
			if rs := []rune(content); len(rs) > botToolResultMax {
				content = string(rs[:botToolResultMax]) + "…（后文略）"
			}
			out = map[string]any{"kb": k.Name, "path": p.Path, "title": p.Title, "summary": p.Summary, "content": content}
			run.reads = append(run.reads, BotCitation{KBID: k.ID, KBName: k.Name, Path: p.Path, Title: p.Title})
		default:
			userErr = "没有这个工具"
		}
		return nil
	})
	if err != nil {
		return botToolErr("读取知识库失败，请稍后再试")
	}
	if userErr != "" {
		return botToolErr(userErr)
	}
	raw, _ := json.Marshal(out)
	return raw, false
}

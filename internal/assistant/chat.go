package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Limits 是每个对话轮次的调用限额。
type Limits struct {
	MaxModelCalls      int // 一轮中模型调用次数上限
	MaxToolCalls       int // 一轮中工具调用次数上限（不含测试版示例数据写入）
	MaxTestWrites      int // allowTestWrites 时一轮中测试版写入次数上限（第 14.9 节：200）
	MaxClarifyRounds   int // 连续澄清轮数（第 14.3 节第 ② 步：最多 3 轮）
	MaxOutputTokens    int // 单次模型调用的 max_tokens
	MaxHistoryMessages int // 发送给模型的历史消息条数上限
	MaxToolResultBytes int // 单个工具结果交给模型的字节上限
	MaxMessageChars    int // 用户单条消息的字符上限
	// MaxContinueRounds 是一轮中平台追加说明要求模型继续的次数上限（输出截断、以文本结束但仍有错误或新建应用不完整，
	// 第 14.3.2 节、ADR-035）；与自动修复轮次（assistant.max_fix_rounds）分开计数。
	MaxContinueRounds int
}

// DefaultMaxContinueRounds 是一轮中自动续写的默认上限（第 14.3.2 节）。
const DefaultMaxContinueRounds = 6

// DefaultLimits 返回默认限额。
func DefaultLimits() Limits {
	return Limits{
		MaxModelCalls: 24, MaxToolCalls: 32, MaxTestWrites: 200, MaxClarifyRounds: 3,
		MaxOutputTokens: 16000, MaxHistoryMessages: 60, MaxToolResultBytes: 64 << 10, MaxMessageChars: 8000,
		MaxContinueRounds: DefaultMaxContinueRounds,
	}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	fill := func(v *int, def int) {
		if *v <= 0 {
			*v = def
		}
	}
	fill(&l.MaxModelCalls, d.MaxModelCalls)
	fill(&l.MaxToolCalls, d.MaxToolCalls)
	fill(&l.MaxTestWrites, d.MaxTestWrites)
	fill(&l.MaxClarifyRounds, d.MaxClarifyRounds)
	fill(&l.MaxOutputTokens, d.MaxOutputTokens)
	fill(&l.MaxHistoryMessages, d.MaxHistoryMessages)
	fill(&l.MaxToolResultBytes, d.MaxToolResultBytes)
	fill(&l.MaxMessageChars, d.MaxMessageChars)
	fill(&l.MaxContinueRounds, d.MaxContinueRounds)
	return l
}

// 本模块附加的停止原因（其余取 StopReason 的值）。
const (
	StoppedLimit = "limit" // 达到本轮调用限额
	stoppedError = "error" // 本轮出错（只出现在保存的结果中）
)

// ChatInput 是 <app>.assistant.chat 的输入。
type ChatInput struct {
	ConversationID string `json:"conversationId,omitempty"`
	// Message 是用户消息；只有 Answers 时可为空串。
	Message string `json:"message"`
	// Mode 为 build（默认，构建助手）或 data（应用站点的数据问答，第 14.10 节）。
	Mode string `json:"mode,omitempty"`
	// AllowDataQuery 表示用户明确要求助手查询数据（第 14.2 节）；为 false 时工具集不含数据查询。
	AllowDataQuery bool `json:"allowDataQuery,omitempty"`
	// AllowTestWrites 表示在测试版写入 AI 生成的示例数据（第 14.9 节）。
	AllowTestWrites bool `json:"allowTestWrites,omitempty"`
	// Answers 回答上一轮的 question（v2），助手把它转为用户消息文本。
	Answers []Answer `json:"answers,omitempty"`
}

// ToolCallSummary 概述本轮的一次工具调用。
type ToolCallSummary struct {
	Tool         string `json:"tool"`
	CapabilityID string `json:"capabilityId,omitempty"`
	OK           bool   `json:"ok"`
	Code         string `json:"code,omitempty"`
}

// ChatOutput 是一个对话轮次的结果（非流式时 <app>.assistant.chat 的输出）：{conversationId, message, stopReason, usage}。
type ChatOutput struct {
	ConversationID string    `json:"conversationId"`
	Message        UIMessage `json:"message"`
	StopReason     string    `json:"stopReason"`
	Usage          Usage     `json:"usage"`
	// Error 只出现在保存的失败轮次中。
	Error *contract.Error `json:"error,omitempty"`

	// 以下字段便于调用方与测试使用，不输出（内容已包含在 Message 中）；重放的结果中为空。
	Reply     string            `json:"-"`
	ToolCalls []ToolCallSummary `json:"-"`
	Proposal  *Proposal         `json:"-"`
	Replayed  bool              `json:"-"`
}

// BillingCall 是一次助手模型调用的计费预扣输入（20.5.5：build/data 写 usage_record）。
type BillingCall struct {
	UserID         uuid.UUID
	App            string
	ConversationID uuid.UUID
	Purpose        string // build | data
	Model          string
	PromptTokens   int64
	MaxTokens      int64
}

// Billing 是助手模型调用计费适配（cmd 用 platform.BillingReserveCall/SettleCall/ReleaseCall 实现；nil 不计费）。
// Reserve 在模型调用前按价目预扣（预算不足/价目缺失失败关闭，不调用模型）；Settle 按实际 usage 结算；Release 按 0 用量释放。
type Billing interface {
	Reserve(ctx context.Context, in BillingCall) (lease any, err error)
	// u 含缓存读写 token（ADR-281）；estimated=true 表示提供方未返回 usage、token 数按字节估算（ADR-197，写 usage_record.estimated）。
	Settle(ctx context.Context, lease any, u Usage, estimated bool) error
	Release(ctx context.Context, lease any) error
}

// Options 配置助手服务。除 Knowledge、Limits、Now、Location、NewID 外均必须提供。
// 流式输出取自请求上下文中的 contract.StreamSink（contract.StreamSinkFrom），没有时不流式。
type Options struct {
	Invoker   contract.Invoker // registry（第 3.3 节注入边 assistant → registry）
	Catalog   Catalog          // registry
	Settings  SettingsSource   // platform
	Doer      Doer             // *outbound.Client
	Store     Store            // PGStore（store）
	Usage     UsageCounter     // PGStore（store）
	Knowledge Knowledge
	// Channels 可选：提供通知渠道（只有名称、类型、类别），列入系统提示词的可调用能力索引。
	Channels ChannelSource
	// Billing 可选：模型调用计费（20.5.5；nil 不计费，测试/未接线时使用）。
	Billing Billing
	Limits  Limits
	Now     func() time.Time
	// Location 是 server.timezone，用于计算每日 token 用量的自然日；默认 UTC。
	Location *time.Location
	NewID    func() uuid.UUID
}

// Service 是 AI 构建助手（第 14 章）。
type Service struct {
	opts Options
}

// New 创建助手服务。只在配置 assistant.enabled = true 时由 cmd/zeokeel 创建（第 14.2 节）。
func New(o Options) (*Service, error) {
	if o.Invoker == nil || o.Catalog == nil || o.Settings == nil || o.Doer == nil || o.Store == nil || o.Usage == nil {
		return nil, errors.New("assistant: Invoker、Catalog、Settings、Doer、Store、Usage 必须提供")
	}
	o.Limits = o.Limits.withDefaults()
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Location == nil {
		o.Location = time.UTC
	}
	if o.NewID == nil {
		o.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	return &Service{opts: o}, nil
}

// dayOf 返回 t 在 loc（nil 为 UTC）中的自然日零点。
func dayOf(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	t = t.In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
}

// trimHistory 保留最近至多 max 条消息，并保证从一条用户文本消息开始（不切断工具调用与结果的配对）。
func trimHistory(msgs []Message, limit int) []Message {
	start := max(0, len(msgs)-limit)
	for ; start < len(msgs); start++ {
		m := msgs[start]
		if m.Role == RoleUser && len(m.Content) > 0 && m.Content[0].Type == BlockText && !m.Content[0].Note {
			return msgs[start:]
		}
	}
	return []Message{}
}

// trimHistoryTokens 从最早的消息开始丢弃，直到估算 token 不超过 budget（ADR-465）；保留部分同样从一条员工文本消息开始。
func trimHistoryTokens(msgs []Message, budget int) []Message {
	for start := 0; start <= len(msgs); start++ {
		if start < len(msgs) {
			m := msgs[start]
			if m.Role != RoleUser || len(m.Content) == 0 || m.Content[0].Type != BlockText || m.Content[0].Note {
				continue
			}
		}
		rest := msgs[start:]
		if len(rest) == 0 || estimateAssistantPromptTokens("", rest, nil)-64 <= budget {
			return rest
		}
	}
	return []Message{}
}

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// turn 是一个对话轮次的执行状态。
type turn struct {
	s          *Service
	app        string
	p          *contract.Principal // 助手调用者
	convID     uuid.UUID           // 会话 ID（计费用）
	purpose    string              // build | data（计费用，20.5.5）
	tools      *Toolset
	sink       contract.StreamSink
	out        *ChatOutput
	toolCalls  int
	testWrites int        // 测试版写入次数
	maxFix     int        // assistant.max_fix_rounds
	maxOut     int        // 单次模型调用的输出上限（assistant.max_output_tokens）
	truncated  int        // 本轮因输出上限被截断的模型回复数
	continues  int        // 本轮平台追加说明要求继续的次数（截断、以文本结束但仍有错误或应用不完整）
	newApp     bool       // 本轮开始时只有 Application（新建应用，第 14.3.1 节）
	baseSrc    string     // 本轮开始时的当前 DSL（基线）
	baseRes    Resources  // baseSrc 的解析结果（首次需要时解析）
	cand       *candidate // propose_changes 叠加的候选
	capIdx     *capIndex  // 可调用能力索引（capability_describe 的数据源）；Catalog 列出失败时为 nil
	proposal   *Proposal  // 最近一次 propose_changes 形成的提议
	questions  []Question // ask_user 提出的问题（本轮以追问结束）
}

// emit 输出一个流式事件；客户端断开等写出错误不影响本轮执行（结果仍会保存）。
func (t *turn) emit(ctx context.Context, event string, v any) {
	if t.sink == nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	_ = t.sink.Emit(ctx, event, b)
}

func (t *turn) addPart(p Part) int {
	t.out.Message.Parts = append(t.out.Message.Parts, p)
	return len(t.out.Message.Parts) - 1
}

func (s *Service) replay(raw json.RawMessage) (*ChatOutput, error) {
	var out ChatOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析幂等结果: %w", err)
	}
	out.Replayed = true
	return &out, nil
}

// Chat 执行一个对话轮次（第 14.3 节）。user 是浏览器会话的调用者；idemKey 为 chat 调用的幂等键（可为空）。
// 幂等键按用户与应用查找：同一键的重试（包括新建会话的重试）返回保存的结果，不重复执行。
func (s *Service) Chat(ctx context.Context, user *contract.Principal, app string, in ChatInput, idemKey string) (*ChatOutput, error) {
	o := s.opts
	if (strings.TrimSpace(in.Message) == "" && len(in.Answers) == 0) || !validMessageLen(in.Message, o.Limits.MaxMessageChars) {
		return nil, contract.Errorf(contract.CodeInvalidInput, "消息不能为空（只回答问题时给出 answers），且不超过 %d 个字符", o.Limits.MaxMessageChars)
	}
	for _, a := range in.Answers {
		if a.QuestionID == "" {
			return nil, contract.Errorf(contract.CodeInvalidInput, "answers 中每项都需要 questionId")
		}
	}
	switch in.Mode {
	case "", ModeBuild:
	case ModeData:
		if in.AllowTestWrites {
			return nil, contract.Errorf(contract.CodeInvalidInput, "数据问答不能写入测试版（mode: data 与 allowTestWrites 不能同时给出）")
		}
	default:
		return nil, contract.Errorf(contract.CodeInvalidInput, "mode 只能是 build 或 data")
	}
	dataMode := in.Mode == ModeData
	// 客户端断开（界面 "停止"、关闭页面）不中止本轮：本轮继续执行并保存，用户之后可通过 conversation.get 查看
	// （第 14.5.3 节、第 10.11 节）。模型调用的时长由出站客户端的流式上限约束，工具调用次数由本轮限额约束。
	ctx = context.WithoutCancel(ctx)

	// 会话：继续已有会话时必须属于该用户与应用
	var conv *Conversation
	if in.ConversationID != "" {
		var err error
		if conv, err = s.ownConversation(ctx, user, app, in.ConversationID); err != nil {
			return nil, err
		}
	}
	if idemKey != "" {
		if raw, ok, err := o.Store.TurnResult(ctx, app, user.UserID, idemKey); err != nil {
			return nil, fmt.Errorf("读取幂等结果: %w", err)
		} else if ok {
			return s.replay(raw)
		}
	}

	// 模型接入参数（运行时生效；按用途选用模型，ADR-279）
	modelPurpose := PurposeBuild
	if dataMode {
		modelPurpose = PurposeData
	}
	raw, err := o.Settings.AssistantSettings(WithModelPurpose(ctx, modelPurpose))
	if err != nil {
		return nil, fmt.Errorf("读取助手设置: %w", err)
	}
	settings, err := raw.Resolve()
	if err != nil {
		return nil, err
	}
	provider, err := NewProvider(settings, o.Doer)
	if err != nil {
		return nil, err
	}

	// 全平台每日 token 上限：达到后当天拒绝新的对话轮次
	now := o.Now()
	day := dayOf(now, o.Location)
	if settings.MaxTokensPerDay > 0 {
		used, err := o.Usage.TokensUsed(ctx, day)
		if err != nil {
			return nil, fmt.Errorf("读取助手用量: %w", err)
		}
		if used >= settings.MaxTokensPerDay {
			e := contract.Errorf(contract.CodeRateLimited, "今日助手 token 用量已达上限（%d）", settings.MaxTokensPerDay)
			e.Retryable = true
			e.RetryAfterMs = max(day.AddDate(0, 0, 1).Sub(now).Milliseconds(), 1)
			return nil, e
		}
	}

	isNew := conv == nil
	var history []Message
	var stored []StoredMessage
	if !isNew {
		if stored, err = o.Store.Messages(ctx, conv.ID); err != nil {
			return nil, fmt.Errorf("读取会话消息: %w", err)
		}
		for _, m := range stored {
			history = append(history, m.Message)
		}
	}
	userText := strings.TrimSpace(in.Message)
	if len(in.Answers) > 0 {
		at := answersText(in.Answers, lastQuestions(stored))
		if userText != "" {
			at += "\n\n" + userText
		}
		userText = at
	}
	if isNew {
		title := []rune(userText)
		conv = &Conversation{ID: o.NewID(), App: app, UserID: user.UserID, Title: string(title[:min(len(title), 50)]), CreatedAt: now, UpdatedAt: now}
	}
	baseSeq := len(history)
	history = trimHistory(history, o.Limits.MaxHistoryMessages)
	// 先发出 conversation 事件，再列出能力、构建提示（可能较慢）：新会话在首个模型事件前
	// 点 "停止" 时界面已拿到会话 ID（ADR-481）。
	(&turn{sink: contract.StreamSinkFrom(ctx)}).emit(ctx, EventConversation, map[string]string{"conversationId": conv.ID.String(), "title": conv.Title})

	ap := AssistantPrincipal(user)
	caps, err := o.Catalog.ListFor(ctx, ap, app)
	if err != nil {
		return nil, fmt.Errorf("列出助手可用能力: %w", err)
	}
	clarifyExhausted := conv.ClarifyRounds >= o.Limits.MaxClarifyRounds
	var (
		t      *turn
		system string
	)
	turnPurpose := "build"
	if dataMode {
		turnPurpose = "data"
	}
	newTurn := func(tools *Toolset, capIdx *capIndex) *turn {
		return &turn{s: s, app: app, p: ap, convID: conv.ID, purpose: turnPurpose, tools: tools, sink: contract.StreamSinkFrom(ctx), maxFix: settings.FixRounds(), cand: newCandidate(), capIdx: capIdx,
			maxOut: settings.OutputTokens(o.Limits.MaxOutputTokens),
			out:    &ChatOutput{ConversationID: conv.ID.String(), Message: UIMessage{Role: RoleAssistant, Parts: []Part{}}, ToolCalls: []ToolCallSummary{}}}
	}
	if dataMode {
		// 数据问答（第 14.10 节）：只有本人有权的查询与统计，不读取 DSL、Schema 与能力索引
		t = newTurn(NewToolset(app, caps, ToolsetOptions{Data: true, AllowAsk: !clarifyExhausted}), nil)
		system = buildDataPrompt(dataPromptInput{App: app, Description: t.description(ctx), Objects: dataObjects(app, caps),
			Now: now.In(o.Location), ClarifyExhausted: clarifyExhausted})
	} else {
		t, system = s.buildTurn(ctx, newTurn, ap, app, caps, in, clarifyExhausted)
	}
	newMsgs := []Message{{Role: RoleUser, Content: []Block{TextBlock(userText)}}}
	// 按所用模型的上下文长度截断历史（ADR-465）：系统提示、工具与本轮消息之外，历史至多占窗口的 70%。
	budget := settings.ContextTokens()*contextBudgetPct/100 - estimateAssistantPromptTokens(system, newMsgs, t.tools.Tools())
	history = trimHistoryTokens(history, budget)

	loopErr := t.loop(ctx, provider, settings, system, history, &newMsgs, day)

	// 持久化：至少完成了一次模型调用时保存本轮（出错时也保存已完成的步骤，保持历史一致）
	if len(newMsgs) == 1 {
		return nil, loopErr
	}
	at := o.Now()
	t.out.Message.ID = messageID(conv.ID, baseSeq+len(newMsgs))
	t.out.Message.CreatedAt = at
	// 本轮已形成提议后出错（ADR-037）：已累积的候选照常作为提议输出并保存，错误仍交给适配器输出
	interrupted := loopErr != nil && t.proposal != nil && t.questions == nil
	if interrupted {
		t.interrupt(ctx, loopErr)
	}
	if loopErr == nil || interrupted {
		t.finish(ctx)
	}
	clarify := conv.ClarifyRounds
	switch {
	case t.questions != nil && loopErr == nil:
		clarify++
	case t.proposal != nil:
		clarify = 0
	}
	rec := Turn{New: isNew, BaseSeq: baseSeq, Messages: safeMessages(newMsgs), ClarifyRounds: clarify, At: at}
	if loopErr == nil {
		rec.Result, _ = json.Marshal(t.out)
		rec.IdempotencyKey = idemKey
	} else {
		failed := *t.out
		failed.StopReason, failed.Error = stoppedError, contract.AsError(loopErr)
		rec.Result, _ = json.Marshal(&failed)
	}
	switch err := o.Store.SaveTurn(ctx, conv, rec); {
	case errors.Is(err, ErrDuplicateTurn):
		// 同一幂等键的并发重试已先完成：返回它的结果
		raw, ok, err := o.Store.TurnResult(ctx, app, user.UserID, idemKey)
		if err != nil || !ok {
			return nil, fmt.Errorf("读取幂等结果: %v", err)
		}
		return s.replay(raw)
	case errors.Is(err, ErrConcurrentTurn):
		e := contract.Errorf(contract.CodeConflict, "该会话中有其他消息正在处理，本轮未保存，请稍后重试")
		e.Retryable = true
		return nil, e
	case errors.Is(err, ErrNotFound):
		return nil, contract.Errorf(contract.CodeNotFound, "会话不存在（可能已被删除）")
	case err != nil:
		// 保存失败不以 internal 结束：给出明确的、可重试的错误（本轮内容未保存）
		e := contract.Wrap(contract.CodeUnavailable, fmt.Errorf("保存会话: %w", err), "本轮对话保存失败，结果未保存，请重试："+err.Error())
		e.Retryable = true
		return nil, e
	}
	if interrupted {
		t.emit(ctx, EventDone, map[string]string{"messageId": t.out.Message.ID})
		return nil, interruptedError(loopErr)
	}
	if loopErr != nil {
		return nil, loopErr
	}
	t.emit(ctx, EventDone, map[string]string{"messageId": t.out.Message.ID})
	return t.out, nil
}

// buildTurn 准备构建助手的一个轮次：可调用能力索引、工具集与系统提示词（第 14.3.1 节）。
func (s *Service) buildTurn(ctx context.Context, newTurn func(*Toolset, *capIndex) *turn, ap *contract.Principal, app string,
	caps []CapabilityInfo, in ChatInput, clarifyExhausted bool) (*turn, string) {
	o := s.opts
	// 可调用能力索引（第 14.3.1 节）：平台与全部正式版应用中当前用户有权调用的能力；列出失败时不提供（不影响本轮）
	var capIdx *capIndex
	if all, err := o.Catalog.ListFor(ctx, ap, ""); err == nil {
		// 以 system 身份运行的本应用流程可调用的能力（只用于列出，不用于调用）：其中的平台能力（platform.notification.send）
		// 对当前用户本人未必开放，但流程可以调用，列入索引（第 14.3.1 节）
		sysFlow, _ := o.Catalog.ListFor(ctx, systemFlowPrincipal(app), "")
		capIdx = newCapIndex(app, append(append([]CapabilityInfo{}, caps...), all...), sysFlow)
	}
	tools := NewToolset(app, caps, ToolsetOptions{AllowData: in.AllowDataQuery, AllowTestWrites: in.AllowTestWrites, AllowAsk: !clarifyExhausted,
		AllowDescribe: capIdx != nil, AllowTemplates: true})
	t := newTurn(tools, capIdx)

	schemas := t.schemas(ctx)
	cur := t.currentDSL(ctx)
	t.baseSrc, t.newApp = cur, isNewApp(cur)
	var outline string
	if len(cur) > maxPromptDSLBytes {
		outline = t.outline(ctx)
	}
	system := buildSystemPrompt(promptInput{
		App: app, Knowledge: o.Knowledge, Schemas: schemas, CapIndex: capIdx.prompt(), Channels: s.channels(ctx), Objects: objectOverview(app, caps),
		AllowData: in.AllowDataQuery && !in.AllowTestWrites, AllowTestWrites: in.AllowTestWrites, ClarifyExhausted: clarifyExhausted,
		CurrentDSL: cur, Outline: outline, NewApp: t.newApp, Description: t.description(ctx), MaxFixRounds: t.maxFix,
		MaxOutputTokens: t.maxOut,
	})
	return t, system
}

// ownConversation 读取属于该用户与应用的会话；其他人的会话视为不存在。
func (s *Service) ownConversation(ctx context.Context, user *contract.Principal, app, rawID string) (*Conversation, error) {
	id, err := uuid.Parse(rawID)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "conversationId 无效")
	}
	conv, err := s.opts.Store.GetConversation(ctx, id)
	if errors.Is(err, ErrNotFound) || (err == nil && (conv.App != app || conv.UserID != user.UserID)) {
		return nil, contract.Errorf(contract.CodeNotFound, "会话不存在")
	}
	if err != nil {
		return nil, fmt.Errorf("读取会话: %w", err)
	}
	return conv, nil
}

// schemas 经 <app>.dsl.schema 取得各 kind 的 JSON Schema（用户无权时省略）。
func (t *turn) schemas(ctx context.Context) string {
	id, ok := t.tools.Resolve("dsl_schema")
	if !ok {
		return ""
	}
	res, err := t.s.opts.Invoker.Invoke(ctx, t.p, id, json.RawMessage(`{}`))
	if err != nil || res == nil {
		return ""
	}
	b, err := json.Marshal(res.Value)
	if err != nil {
		return ""
	}
	return string(b)
}

// currentDSL 读取当前草稿，无草稿时为发布版本（第 14.3 节第 ① 步）；无权或不存在时返回空。
func (t *turn) currentDSL(ctx context.Context) string {
	for _, rest := range []string{"dsl.draft.get", "dsl.get"} {
		id, ok := t.capability(rest)
		if !ok {
			continue
		}
		res, err := t.s.opts.Invoker.Invoke(ctx, t.p, id, json.RawMessage(`{}`))
		if err != nil || res == nil {
			continue
		}
		b, _ := json.Marshal(res.Value)
		var v struct {
			Source string `json:"source"`
		}
		if json.Unmarshal(b, &v) == nil && v.Source != "" {
			return v.Source
		}
	}
	return ""
}

// maxPromptOutlineBytes 是系统提示中大纲的上限；更多资源由模型用 dsl_outline 分页读取。
const maxPromptOutlineBytes = 48 << 10

// outline 经 <app>.dsl.outline 读取资源大纲并排成每行一个资源（ADR-511）；无权或失败时返回空。
func (t *turn) outline(ctx context.Context) string {
	id, ok := t.capability("dsl.outline")
	if !ok {
		return ""
	}
	var b strings.Builder
	offset, total := 0, 0
	for page := 0; page < 50; page++ {
		args, _ := json.Marshal(map[string]int{"offset": offset})
		res, err := t.s.opts.Invoker.Invoke(ctx, t.p, id, args)
		if err != nil || res == nil {
			break
		}
		raw, _ := json.Marshal(res.Value)
		var v struct {
			Total int `json:"total"`
			Items []struct {
				Kind, Name, Title, Summary string
			} `json:"items"`
			NextOffset int `json:"nextOffset"`
		}
		if json.Unmarshal(raw, &v) != nil {
			break
		}
		total = v.Total
		for _, it := range v.Items {
			line := fmt.Sprintf("- %s/%s「%s」 %s\n", it.Kind, it.Name, it.Title, it.Summary)
			if b.Len()+len(line) > maxPromptOutlineBytes {
				fmt.Fprintf(&b, "（共 %d 个资源，以下省略：用 dsl_outline 从 offset %d 继续读取。）\n", total, offset)
				return b.String()
			}
			b.WriteString(line)
			offset++
		}
		if v.NextOffset == 0 {
			break
		}
		offset = v.NextOffset
	}
	return b.String()
}

// description 经 platform.app.get 读取应用描述（第 14.3 节第 ① 步）；失败时返回空。
func (t *turn) description(ctx context.Context) string {
	args, _ := json.Marshal(map[string]string{"key": t.app})
	res, err := t.s.opts.Invoker.Invoke(ctx, t.p, "platform.app.get", args)
	if err != nil || res == nil {
		return ""
	}
	b, _ := json.Marshal(res.Value)
	var v struct {
		Description string `json:"description"`
	}
	_ = json.Unmarshal(b, &v)
	return v.Description
}

// isNewApp 报告 DSL 中是否只有 Application（新应用，第 14.3.1 节）。
func isNewApp(src string) bool {
	if strings.TrimSpace(src) == "" {
		return true
	}
	r, err := ParseDSL(src)
	if err != nil {
		return false
	}
	for k := range r {
		if !strings.HasPrefix(k, "Application/") {
			return false
		}
	}
	return true
}

// estimateAssistantPromptTokens 粗估一次助手模型调用的 prompt token（按 4 字节/token + 每消息/工具开销），仅用于计费预扣；
// 实际用量以响应 usage 结算。
// estimateOutputTokens 按输出字节估算 token（约 4 字节 / token；提供方未返回 usage 时使用）。
func estimateOutputTokens(content []Block) int64 {
	n := 0
	for _, b := range content {
		n += len(b.Text) + len(b.Input) + len(b.Name)
	}
	return int64((n + 3) / 4)
}

func estimateAssistantPromptTokens(system string, msgs []Message, tools []ToolDef) int {
	n := (len(system)+3)/4 + 64
	for _, m := range msgs {
		n += 8
		for _, b := range m.Content {
			n += (len(b.Text) + len(b.Content) + len(b.Input) + len(b.Name) + 3) / 4
		}
	}
	for _, td := range tools {
		n += (len(td.Name) + len(td.Description) + len(td.InputSchema) + 3) / 4
	}
	return n
}

// contextBudgetPct 是请求估算 token 占上下文长度的上限（与个人助理的压缩阈值一致，ADR-309、464）。
const contextBudgetPct = 70

func (t *turn) loop(ctx context.Context, provider Provider, s Settings, system string, history []Message, newMsgs *[]Message, day time.Time) error {
	o := t.s.opts
	overflowRetried := false
	for call := 0; ; call++ {
		if call >= o.Limits.MaxModelCalls && !t.continueToComplete(ctx, newMsgs) {
			note := "（已达到本轮模型调用次数上限，请继续对话。）"
			if probs := t.incomplete(); len(probs) > 0 {
				note = fmt.Sprintf("（已达到本轮模型调用次数上限，新建应用尚缺：%s；请继续对话让 AI 补完。）", strings.Join(probs, "；"))
			}
			t.stop(ctx, StoppedLimit, note)
			return nil
		}
		req := &Request{Model: s.Model, System: system, Messages: append(append([]Message{}, history...), *newMsgs...),
			Tools: t.tools.Tools(), MaxTokens: t.maxOut}
		// 每日 token 配额（原子预占/结算，与 Agent H3 一致；PGStore 实现 AtomicUsageCounter）：并发/多轮调用不会同时越过上限；
		// 未实现原子接口的测试/内存实现回退为调用后 AddTokens（独立上下文，避免响应后取消少计）。
		atomicUsage, _ := o.Usage.(AtomicUsageCounter)
		quotaReserved := int64(0)
		releaseQuota := func() {
			if atomicUsage == nil || quotaReserved <= 0 {
				return
			}
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			if lerr := atomicUsage.SettleTokens(bg, day, quotaReserved, 0); lerr != nil {
				slog.Default().Warn("释放助手每日 token 预占失败（等待超时回收）", "app", t.app, "error", lerr)
			}
			cancel()
			quotaReserved = 0
		}
		promptEst := int64(estimateAssistantPromptTokens(system, req.Messages, req.Tools))
		if atomicUsage != nil && s.MaxTokensPerDay > 0 {
			est := promptEst + int64(t.maxOut)
			if uerr := atomicUsage.ReserveTokens(ctx, day, s.MaxTokensPerDay, est); uerr != nil {
				if ce := contract.AsError(uerr); ce != nil && ce.Code == contract.CodeRateLimited {
					// 只是在途预占占满（并发调用较多）：短时重试即可，不能说成「今日用完」（ADR-197）。
					return ce
				}
				if ce := contract.AsError(uerr); ce != nil && ce.Code == contract.CodeBudgetExceeded {
					e := contract.Errorf(contract.CodeRateLimited, "今日助手 token 用量将超过上限（%d）", s.MaxTokensPerDay)
					e.Retryable = true
					e.RetryAfterMs = max(day.AddDate(0, 0, 1).Sub(o.Now()).Milliseconds(), 1)
					return e
				}
				return fmt.Errorf("预占助手每日 token 配额: %w", uerr)
			}
			quotaReserved = est
		}
		// 模型调用计费（20.5.5）：调用前预扣、响应后按实际结算；失败/取消按 0 释放。
		// 计费结算使用脱离请求取消的短上下文（与 Agent 计费 H1 一致），避免响应后取消把费用按 0 释放。
		var billLease any
		if o.Billing != nil {
			lease, berr := o.Billing.Reserve(ctx, BillingCall{
				UserID: t.p.UserID, App: t.app, ConversationID: t.convID, Purpose: t.purpose, Model: s.Model,
				PromptTokens: int64(estimateAssistantPromptTokens(system, req.Messages, req.Tools)), MaxTokens: int64(t.maxOut),
			})
			if berr != nil {
				releaseQuota()
				return berr
			}
			billLease = lease
		}
		releaseLease := func() {
			if billLease == nil {
				return
			}
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if rerr := o.Billing.Release(bg, billLease); rerr != nil {
				// 释放失败只占用预扣至 1h 回收（不重复收费）；记录告警便于排查。
				slog.Default().Warn("释放模型费用预扣失败（等待超时回收）", "app", t.app, "error", rerr)
			}
		}
		settleQuota := func(actual int64) error {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			if atomicUsage != nil && quotaReserved > 0 {
				reserved := quotaReserved
				quotaReserved = 0
				return atomicUsage.SettleTokens(bg, day, reserved, actual)
			}
			return o.Usage.AddTokens(bg, day, actual)
		}
		resp, err := provider.Stream(ctx, req, func(d string) { t.emit(ctx, EventTextDelta, map[string]string{"delta": d}) })
		if err != nil {
			releaseLease()
			releaseQuota()
			// 模型返回上下文超长（估算偏小或上下文长度设得比模型实际大）：丢掉较早的一半历史重试一次（ADR-465）。
			if IsContextOverflow(err) && !overflowRetried && len(history) > 0 {
				overflowRetried = true
				history = trimHistory(history, len(history)/2)
				slog.Default().Warn("模型返回上下文超长，截掉较早的历史后重试", "app", t.app, "keptMessages", len(history))
				continue
			}
			return err
		}
		// 提供方未返回 usage（部分 OpenAI 兼容网关）：按字节估算并标记，避免按 0 计费/计配额（ADR-197）。
		estimated := false
		if resp.Usage.Total() == 0 {
			resp.Usage = Usage{InputTokens: promptEst, OutputTokens: estimateOutputTokens(resp.Content)}
			estimated = true
		}
		if billLease != nil {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			serr := o.Billing.Settle(bg, billLease, resp.Usage, estimated)
			cancel()
			if serr != nil {
				// 计费结算失败：费用侧已有待对账审计；每日 token 用量仍按实际结算（独立上下文），避免配额少计。
				if uerr := settleQuota(resp.Usage.Total()); uerr != nil {
					slog.Default().Warn("计费结算失败后记录每日 token 用量也失败", "app", t.app, "error", uerr)
				}
				return serr
			}
		}
		t.out.Usage.InputTokens += resp.Usage.InputTokens
		t.out.Usage.OutputTokens += resp.Usage.OutputTokens
		if uerr := settleQuota(resp.Usage.Total()); uerr != nil {
			return fmt.Errorf("记录助手用量: %w", uerr)
		}
		cut := resp.StopReason == StopMaxTokens
		content := resp.Content
		if cut {
			content = truncatedContent(resp.Content)
		}
		*newMsgs = append(*newMsgs, Message{Role: RoleAssistant, Content: content})
		if text := textOf(resp.Content); text != "" {
			t.out.Reply = text
			t.addPart(Part{Type: PartText, Text: text})
		}
		if cut {
			// 输出被截断（第 14.3.2 节）：半截的工具调用不执行，本轮也不结束——要求模型分多次较小的 propose_changes 提交
			if err := t.onTruncated(ctx, newMsgs); err != nil {
				return err
			}
			continue
		}
		var uses []Block
		for _, b := range resp.Content {
			if b.Type == BlockToolUse {
				uses = append(uses, b)
			}
		}
		if resp.StopReason != StopToolUse || len(uses) == 0 {
			if resp.StopReason != StopMaxTokens && t.continueTurn(ctx, newMsgs) {
				continue
			}
			t.out.StopReason = string(resp.StopReason)
			if t.out.StopReason == "" {
				t.out.StopReason = string(StopEndTurn)
			}
			return nil
		}
		results := make([]Block, 0, len(uses))
		limited, badArgs := false, false
		for _, u := range uses {
			switch {
			case u.InputError != "":
				// 参数不是合法的 JSON 对象（第 14.3.2 节）：不执行，回传错误要求重新调用
				badArgs = true
				results = append(results, t.invalidArgs(ctx, u))
			case t.tools.Internal(u.Name):
				results = append(results, t.runInternal(ctx, u))
			case t.tools.TestEnv(u.Name) && t.testWrites >= o.Limits.MaxTestWrites:
				results = append(results, errorResult(u, contract.Errorf(contract.CodeRateLimited, "本轮测试版写入已达上限（%d 条），请在下一轮继续", o.Limits.MaxTestWrites)))
			case t.tools.TestEnv(u.Name):
				t.testWrites++
				results = append(results, t.runTool(ctx, u))
			case t.toolCalls >= o.Limits.MaxToolCalls:
				limited = true
				results = append(results, errorResult(u, contract.Errorf(contract.CodeRateLimited, "本轮工具调用次数已达上限")))
			default:
				t.toolCalls++
				results = append(results, t.runTool(ctx, u))
			}
		}
		*newMsgs = append(*newMsgs, Message{Role: RoleUser, Content: results})
		if t.questions != nil {
			// 追问：本轮结束，等待用户回答（第 14.3 节第 ② 步）
			t.out.StopReason = string(StopEndTurn)
			return nil
		}
		if limited {
			t.stop(ctx, StoppedLimit, "（已达到本轮工具调用次数上限，请继续对话。）")
			return nil
		}
		if badArgs {
			// 非法工具参数计为一次续写（ADR-036），不消耗修复轮次；续写次数用尽时结束本轮，已有成果照常保存
			if t.continues >= o.Limits.MaxContinueRounds {
				t.stop(ctx, StoppedLimit, "（模型多次给出无效的工具参数，已停止本轮，请继续对话。）")
				return nil
			}
			t.continues++
		}
	}
}

// invalidArgs 处理参数不是合法 JSON 对象的工具调用（第 14.3.2 节）：不执行；界面上记为失败的调用，
// 交给模型的 tool_result 说明解析错误位置并要求重新调用。
func (t *turn) invalidArgs(ctx context.Context, u Block) Block {
	display := u.Name
	if id, ok := t.tools.Resolve(u.Name); ok {
		display = strings.TrimPrefix(id, t.app+".")
	}
	e := contract.Errorf(contract.CodeInvalidInput, "工具 %s 的参数不是合法的 JSON 对象，本次调用没有执行，请修正后重新调用。%s", u.Name, u.InputError)
	e.Hint = "请检查字符串中的引号与反斜杠转义、括号是否闭合、对象之后没有多余字符，然后重新调用该工具并给出完整、合法的 JSON 参数；" +
		"内容较多时可分多次较小的调用提交"
	f := false
	t.addPart(Part{Type: PartToolCall, ID: u.ID, Tool: display, Args: json.RawMessage(`{}`), OK: &f, Error: e})
	t.out.ToolCalls = append(t.out.ToolCalls, ToolCallSummary{Tool: u.Name, Code: string(e.Code)})
	t.emit(ctx, EventToolCall, map[string]any{"id": u.ID, "tool": display, "args": json.RawMessage(`{}`)})
	t.emit(ctx, EventToolResult, map[string]any{"id": u.ID, "ok": false, "error": e})
	return errorResult(u, e)
}

// truncatedContent 只保留截断回复中的文本（半截的工具调用与思考块不进入历史）；没有文本时用一句占位说明，
// 使助手消息不为空（OpenAI 兼容接口会丢弃空消息）。
func truncatedContent(bs []Block) []Block {
	var out []Block
	for _, b := range bs {
		if b.Type == BlockText && b.Text != "" {
			out = append(out, b)
		}
	}
	if len(out) == 0 {
		out = []Block{TextBlock("（输出达到单次上限被截断）")}
	}
	return out
}

// onTruncated 处理一次因输出上限被截断的模型回复（第 14.3.2 节）：计为一次续写（ADR-035，不消耗修复轮次），
// 追加系统说明要求分批提交；续写次数用尽时返回不可重试的错误。
func (t *turn) onTruncated(ctx context.Context, newMsgs *[]Message) error {
	t.truncated++
	maxCont := t.s.opts.Limits.MaxContinueRounds
	if t.continues >= maxCont {
		retried := ""
		if t.truncated > 1 {
			retried = fmt.Sprintf("（已分步重试 %d 次仍被截断）", t.truncated-1)
		}
		return contract.Errorf(contract.CodeUnavailable,
			"模型单次输出超过上限 %d tokens%s：请让管理员调大 AI 模型页的\"单次输出上限\"，或分步描述需求", t.maxOut, retried)
	}
	t.continues++
	t.emit(ctx, EventContinueRound, map[string]any{"round": t.continues, "max": maxCont, "reason": "truncated"})
	note := fmt.Sprintf("【系统说明】你的上一条回复超过单次输出上限（%d tokens）被截断，其中未完成的工具调用没有执行。"+
		"请把变更拆成多次较小的 propose_changes 依次提交，每次不超过约 %d 个资源：例如先对象与字段，再视图、表单与导航，再流程、审批与权限；"+
		"相互引用的资源尽量放在同一次提交中（引用尚未提交的资源在中间批次中视为待定）。同一轮内的多次提交会累积为一个提议，已提交的资源不必重复；"+
		"最后一批设 final: true。说明文字保持简短。（自动续写第 %d/%d 次）",
		t.maxOut, ResourcesPerProposal(t.maxOut), t.continues, maxCont)
	t.addNote(newMsgs, note)
	return nil
}

// addNote 在对话中追加一条平台说明（用户角色、标记 note：不显示为用户消息，也不作为历史起点）。
func (t *turn) addNote(newMsgs *[]Message, note string) {
	*newMsgs = append(*newMsgs, Message{Role: RoleUser, Content: []Block{{Type: BlockText, Text: note, Note: true}}})
}

// resources 返回当前候选的资源集（基线 + 本轮变更）：修正指引与完整应用检查使用。
func (t *turn) resources() Resources {
	if t.baseRes == nil {
		t.baseRes = Resources{}
		if r, err := ParseDSL(t.baseSrc); err == nil {
			t.baseRes = r
		}
	}
	out := Resources{}
	for k, v := range t.baseRes {
		out[k] = v
	}
	c := t.cand
	for _, k := range c.removes {
		delete(out, k)
	}
	for _, k := range c.order {
		r, err := ParseDSL(c.upserts[k])
		if err != nil {
			continue
		}
		for rk, rv := range r {
			out[rk] = rv
		}
	}
	return out
}

// continueTurn 在模型以文本结束时决定是否要求它继续本轮（第 14.3.2 节、ADR-035）：本轮提交过 propose_changes，且
// 候选仍有校验错误（修复轮次未用尽；引用尚未提交的资源此时视为错误），或新建应用尚不完整。续写次数有上限。
func (t *turn) continueTurn(ctx context.Context, newMsgs *[]Message) bool {
	maxCont := t.s.opts.Limits.MaxContinueRounds
	if t.proposal == nil || t.questions != nil || t.continues >= maxCont {
		return false
	}
	c := t.cand
	var b strings.Builder
	reason := ""
	outstanding := append(append([]fixError{}, c.lastErrs...), c.lastPending...)
	if len(outstanding) > 0 && c.fixRounds < t.maxFix {
		reason = "errors"
		for _, e := range c.lastPending {
			c.errRes[e.Resource] = true
		}
		js, _ := json.Marshal(outstanding)
		fmt.Fprintf(&b, "候选仍有 %d 个校验错误（引用尚未提交的资源此时也是错误）：%s\n请按每项的 hint / right / context 修改，"+
			"再调用 propose_changes 提交修改后的完整资源或缺少的资源（修改出错的资源计为一轮自动修复，已用 %d/%d 轮）。\n",
			len(outstanding), js, c.fixRounds, t.maxFix)
	}
	if t.newApp {
		if gaps := CompleteAppGaps(t.resources()); len(gaps) > 0 {
			if reason == "" {
				reason = "incomplete"
			}
			fmt.Fprintf(&b, "新建应用尚不完整（final: true 不能结束不完整的新应用）：%s\n请用 propose_changes 继续提交缺少或需修改的资源（可分批，每次不超过约 %d 个资源），最后一批设 final: true。\n",
				completeAppGuidance(gaps), ResourcesPerProposal(t.maxOut))
		}
	}
	if reason == "" {
		return false
	}
	t.continues++
	t.emit(ctx, EventContinueRound, map[string]any{"round": t.continues, "max": maxCont, "reason": reason})
	t.addNote(newMsgs, fmt.Sprintf("【系统说明】你以文本结束了本轮，但提议还不能交付。\n%s（自动续写第 %d/%d 次）", b.String(), t.continues, maxCont))
	return true
}

// incomplete 返回新建应用按 "完整应用" 的定义尚缺的各项（本轮尚无提议或不是新建应用时为空）。
func (t *turn) incomplete() []string {
	if !t.newApp || t.proposal == nil || t.questions != nil {
		return nil
	}
	return CompleteAppProblems(t.resources())
}

// continueToComplete 在本轮模型调用次数用尽时决定是否为补齐新建应用再调用一次模型（ADR-039）：本轮已有提议、
// 新建应用仍不完整且续写次数未用尽时计为一次续写（reason incomplete），在最后一条消息后追加列出缺项的说明。
// 每次补齐续写消耗一次续写次数，因此一轮的模型调用次数至多为 MaxModelCalls + MaxContinueRounds。
func (t *turn) continueToComplete(ctx context.Context, newMsgs *[]Message) bool {
	maxCont := t.s.opts.Limits.MaxContinueRounds
	if t.continues >= maxCont {
		return false
	}
	c := t.cand
	outstanding := append(append([]fixError{}, c.lastErrs...), c.lastPending...)
	needFix := len(outstanding) > 0 && c.fixRounds < t.maxFix
	gaps := t.incomplete()
	if !needFix && len(gaps) == 0 {
		return false
	}
	reason := "incomplete"
	var b strings.Builder
	if needFix {
		reason = "errors"
		for _, e := range c.lastPending {
			c.errRes[e.Resource] = true
		}
		js, _ := json.Marshal(outstanding)
		fmt.Fprintf(&b, "候选仍有 %d 个校验错误：%s\n请不要再调用查询类工具，直接按每项 hint / right / context 用一次 propose_changes 修正出错资源"+
			"（修改出错的资源计为一轮自动修复，已用 %d/%d 轮）。\n", len(outstanding), js, c.fixRounds, t.maxFix)
	}
	if len(gaps) > 0 {
		fmt.Fprintf(&b, "新建应用尚缺：%s\n请用一次 propose_changes 提交缺少或需修改的资源，最后一批设 final: true。\n",
			completeAppGuidance(CompleteAppGaps(t.resources())))
	}
	t.continues++
	t.emit(ctx, EventContinueRound, map[string]any{"round": t.continues, "max": maxCont, "reason": reason})
	note := fmt.Sprintf("【系统说明】本轮的模型调用次数已用尽，但提议还不能交付，为完成本轮再继续一次：\n%s（自动续写第 %d/%d 次）",
		b.String(), t.continues, maxCont)
	// 最后一条消息是工具结果（用户角色）：说明附在其后，不另起一条用户消息
	if n := len(*newMsgs); n > 0 && (*newMsgs)[n-1].Role == RoleUser {
		last := &(*newMsgs)[n-1]
		last.Content = append(append([]Block{}, last.Content...), Block{Type: BlockText, Text: note, Note: true})
		return true
	}
	t.addNote(newMsgs, note)
	return true
}

func (t *turn) stop(ctx context.Context, reason, note string) {
	t.out.StopReason = reason
	if t.out.Reply != "" {
		t.out.Reply += "\n"
	}
	t.out.Reply += note
	t.addPart(Part{Type: PartText, Text: note})
	t.emit(ctx, EventTextDelta, map[string]string{"delta": note})
}

// interrupt 记录形成提议后中断本轮的错误（ADR-037）：提议带中断原因，消息中追加说明（同时作为文本增量输出）。
func (t *turn) interrupt(ctx context.Context, err error) {
	ce := *contract.AsError(err)
	t.proposal.Interrupted = &ce
	note := fmt.Sprintf("（后续步骤出错，本轮未完成：%s。已形成的提议照常输出，可以逐项接受，或继续对话让 AI 补完。）", ce.Message)
	if t.newApp {
		if probs := CompleteAppProblems(t.resources()); len(probs) > 0 {
			note = fmt.Sprintf("（后续步骤出错，本轮未完成：%s。已形成的提议照常输出，尚缺：%s；可以逐项接受，或继续对话让 AI 补完。）",
				ce.Message, strings.Join(probs, "；"))
		}
	}
	t.stop(ctx, stoppedError, note)
}

// interruptedError 是形成提议后中断本轮的错误交给适配器输出的形式：附说明提议已输出并保存。
func interruptedError(err error) error {
	e := *contract.AsError(err)
	hint := "本轮已形成的提议已输出并保存，可以逐项接受，或继续对话让 AI 补完"
	if e.Hint != "" {
		hint = e.Hint + "；" + hint
	}
	e.Hint = hint
	return &e
}

// finish 在本轮正常结束时附上追问或提议（二者互斥：有追问时没有提议，第 14.5.1 节）。
func (t *turn) finish(ctx context.Context) {
	if t.questions != nil {
		t.proposal = nil
		t.addPart(Part{Type: PartQuestion, Questions: t.questions})
		t.emit(ctx, EventQuestion, map[string]any{"questions": t.questions})
		return
	}
	t.out.Proposal = t.proposal
	if t.proposal == nil {
		return
	}
	t.proposal.ID = t.out.Message.ID
	if t.newApp {
		t.proposal.Incomplete = CompleteAppProblems(t.resources())
	}
	if t.proposal.Summary == "" {
		t.proposal.Summary = t.out.Reply
	}
	t.addPart(Part{Type: PartProposal, Proposal: t.proposal})
	t.emit(ctx, EventProposal, map[string]any{"proposal": t.proposal})
}

func textOf(bs []Block) string {
	var parts []string
	for _, b := range bs {
		if b.Type == BlockText && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func errorResult(u Block, e *contract.Error) Block {
	b, _ := json.Marshal(e)
	return Block{Type: BlockToolResult, ToolUseID: u.ID, Content: string(b), IsError: true}
}

// runTool 以助手身份经 Invoker 执行一次工具调用；工具集之外的名字直接拒绝（第 14.3 节）。
func (t *turn) runTool(ctx context.Context, u Block) Block {
	args := emptyObject(string(u.Input))
	id, ok := t.tools.Resolve(u.Name)
	display := u.Name
	if ok {
		display = strings.TrimPrefix(id, t.app+".")
	}
	idx := t.addPart(Part{Type: PartToolCall, ID: u.ID, Tool: display, Args: args})
	t.emit(ctx, EventToolCall, map[string]any{"id": u.ID, "tool": display, "args": args})
	fail := func(e *contract.Error) Block {
		f := false
		p := &t.out.Message.Parts[idx]
		p.OK, p.Error, p.Confirmation = &f, e, confirmationOf(e)
		t.out.ToolCalls = append(t.out.ToolCalls, ToolCallSummary{Tool: u.Name, CapabilityID: id, Code: string(e.Code)})
		ev := map[string]any{"id": u.ID, "ok": false, "error": e}
		if p.Confirmation != nil {
			ev["confirmation"] = p.Confirmation
		}
		t.emit(ctx, EventToolResult, ev)
		return errorResult(u, e)
	}
	if !ok {
		e := contract.Errorf(contract.CodeForbidden, "工具 %s 不在助手工具集中", u.Name)
		e.Hint = "发布 DSL、续跑或中止迁移等操作只能由用户在界面上完成"
		return fail(e)
	}
	p := t.p
	if t.tools.TestEnv(u.Name) {
		p = testEnvPrincipal(t.p)
	}
	res, err := t.s.opts.Invoker.Invoke(ctx, p, id, args)
	if err != nil {
		return fail(contract.AsError(err))
	}
	var content []byte
	if res != nil && res.Value != nil {
		content, _ = json.Marshal(res.Value)
	} else if res != nil {
		content, _ = json.Marshal(res.Text)
	}
	t.out.ToolCalls = append(t.out.ToolCalls, ToolCallSummary{Tool: u.Name, CapabilityID: id, OK: true})
	okv := true
	part := &t.out.Message.Parts[idx]
	part.OK = &okv
	limit := t.s.opts.Limits.MaxToolResultBytes
	ev := map[string]any{"id": u.ID, "ok": true}
	if len(content) <= limit && json.Valid(content) {
		part.Result = content
		ev["result"] = json.RawMessage(content)
	}
	t.emit(ctx, EventToolResult, ev)
	s := string(content)
	if res != nil && res.Value == nil {
		s = res.Text
	}
	if len(s) > limit {
		s = truncateUTF8(s, limit) + fmt.Sprintf("…（已截断，共 %d 字节）", len(s))
	}
	return Block{Type: BlockToolResult, ToolUseID: u.ID, Content: s}
}

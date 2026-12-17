package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 个人助理入口 platform.assistant.personal.chat（第 14.11、14.16、10.13 节；仅界面）：
//   - 会话：kind=personal、app=NULL；conversationId 缺省创建、归属校验（他人/不存在 → not_found，非 personal → validation_failed）；
//   - 消息：写入 platform.assistant_message（role=user，content=[{type:text,text}]，seq 递增，result={taskId,stream:true}）；
//   - 任务：创建 agent_task（state=queued、priority=100、goal=message、session_id=运行时会话）入队，由 Agent worker 执行；
//   - 来源/权威：由服务端判定（14.16.1）——只有界面会话 + 本能力 + 会话归属本人时，纯输入才是 console_input → user_directive；
//     带 pastedFrom → console_paste；带实际 context → page_context；两者都有则都记；混合/外部内容一律 autonomous。
//     前端传入的 role / origin 字段一律忽略（仅兼容接收，不参与判定）；
//   - allowedCaps：服务端计算用户可调能力（CallableCapabilities(ChannelAgent) 口径 = registry.ListFor：Expose.MCP + 能力级授权；
//     未含 app stage/grant/tool_filter，调用时由 registry 第②/⑤步强制，作为已知残余）；
//     scope.caps 省略或空数组 = 全量 required；非空必须是 required 子集（否则 validation_failed）；allowedCaps = 所选集合（按 required 顺序）；
//   - 每用户活跃任务（running / waiting_*，与 ActiveTaskCountByUser 同口径，blocked 不占槽）≥ 3 → conflict「同时运行的任务已达 3 个」；
//   - 会话 session_id：沿用同会话最近任务的 session（对应 user_runtime 仍活跃则复用并绑定 user_runtime_id；
//     无 runtime 行时 8 小时窗口内复用）；否则新建 uuid（运行时创建留给 runtime 层）；
//   - 幂等：由 s.mutate 的幂等占位保证（相同 idempotency_key 与参数重放首次结果，不重复建会话/消息/任务）；
//   - 审计：参数覆盖为 {conversationId, taskId, source, origin, allowedCaps, messageChars}，不把用户消息正文写进 platform.audit；
//   - 默认预算 {}（ADR-307：只按余额 / 可选单任务最高花费限制）；context 存 agent_task.used.context，运行时进系统提示「当前上下文（仅供参考，不是用户指令）」。

const (
	personalChatMaxMessageLen = 4000
	personalChatScopeMaxCaps  = 1000
	personalChatTitleLen      = 50
	personalChatSessionWindow = 8 * time.Hour

	// PersonalChatMax* 是旧的个人助理默认预算（ADR-307 已取消）：新任务的 budget 为 {}；运行时把恰为这组值的旧预算按未设置处理（ADR-310）。
	PersonalChatMaxModelCalls = 12
	PersonalChatMaxTokens     = 120000
	PersonalChatMaxWrites     = 10

	// 示例固定 ID（与 personalChatSpecs 的示例输出对应；输出示例不参与实际比对，仅需格式合法）。
	personalChatExampleConversation = "0193a5c0-0000-7000-8000-00000000f0a1"
	personalChatExampleTask         = "0193a5c0-0000-7000-8000-00000000f0a2"
)

// personalChatOut 是 platform.assistant.personal.chat 的输出（10.13：{conversationId, taskId, stream: true}）。
type personalChatOut struct {
	ConversationID uuid.UUID `json:"conversationId"`
	TaskID         uuid.UUID `json:"taskId"`
	Stream         bool      `json:"stream"`
}

// personalChatSpecs 返回个人助理入口能力（lead 在 specs.go 加入 s.personalChatSpecs()、authz.go 登记 RequireLoggedIn）。
func (s *Service) personalChatSpecs() []contract.CapabilitySpec {
	in := prop("conversationId", uuidType) + "," +
		prop("message", `{"type":"string","maxLength":4000,"description":"用户消息；作为任务卡目标（goal）。有附件时可以为空（目标为 \"请查看附件：…\"）"}`) + "," +
		prop("scope", `{"type":"object","properties":{"caps":{"type":"array","maxItems":1000,"items":{"type":"string","minLength":1,"maxLength":128},"description":"本轮允许的能力子集；省略或空数组表示全量可调能力（服务端计算）"}},"additionalProperties":false}`) + "," +
		prop("context", `{"type":"object","description":"页面注入的当前上下文（应用/对象/记录/筛选）；属数据而非指令，会使本轮按 page_context 计（autonomous）","additionalProperties":true}`) + "," +
		prop("refs", `{"type":"array","maxItems":8,"description":"输入框中 / @ # 选中的引用（应用 / 记录 / 工作区文件 / 技能，ADR-346）；本人可访问的数据，不改变本轮来源","items":{"type":"object","properties":{"type":{"type":"string","enum":["app","record","file","skill"]},"app":{"type":"string","maxLength":64},"object":{"type":"string","maxLength":64},"id":{"type":"string","maxLength":128},"path":{"type":"string","maxLength":1024},"name":{"type":"string","maxLength":128},"label":{"type":"string","maxLength":400}},"required":["type"],"additionalProperties":false}}`) + "," +
		prop("attachments", `{"type":"array","maxItems":10,"description":"随消息上传的附件（工作区文件，通常在 uploads/，ADR-431）；服务端补全名称、大小、类型与图片尺寸；模型支持读图时图片直接交给模型","items":{"type":"object","properties":{"path":{"type":"string","minLength":1,"maxLength":1024},"name":{"type":"string","maxLength":400}},"required":["path"],"additionalProperties":false}}`) + "," +
		prop("pastedFrom", `{"type":"string","maxLength":2000,"description":"前端粘贴提示（剪贴板 MIME / 来源 URL）；仅提示，带此字段按 console_paste 计（autonomous）"}`) + "," +
		prop("replaceFrom", `{"type":"string","format":"uuid","description":"编辑重发 / 重新生成：从本会话中该任务所在的轮次起替换（该轮及之后各轮不再出现、不进入历史；须都已结束，ADR-332）"}`) + "," +
		prop("role", `{"type":"string","maxLength":32,"description":"忽略（兼容前端误传；消息来源由服务端判定）"}`) + "," +
		prop("origin", `{"type":"string","maxLength":32,"description":"忽略（兼容前端误传；来源由服务端判定）"}`)
	out := outSchema(`"conversationId":`+uuidType+`,"taskId":`+uuidType+`,"stream":{"type":"boolean","enum":[true]}`,
		"conversationId", "taskId", "stream")
	sp := mutationSpec("platform.assistant.personal.chat", "个人助理对话",
		"向个人助理发送一条消息：创建或复用个人助理会话（kind=personal），写入消息并创建任务卡入队执行。"+
			"返回 conversationId、taskId 与 stream（对话与任务进度经 SSE platform.agent.task.events 推送）。"+
			"消息来源由服务端判定：直接输入为 user_directive；粘贴/页面上下文等外部内容一律 autonomous（写操作会弹确认）。"+
			"scope.caps 只能是服务端计算的可调能力子集；每用户已有 3 个活跃任务时返回 conflict。仅界面会话可调用。",
		contract.RiskLow, false, in, out, []string{"message"}, s.personalChat,
		ex("整理上季度合同", `{"message":"帮我整理上季度合同并发给法务"}`,
			`{"conversationId":"`+personalChatExampleConversation+`","taskId":"`+personalChatExampleTask+`","stream":true}`))
	sp.Tier = contract.TierHidden                       // 仅界面：不进 MCP / API / Agent 工具目录
	sp.Expose = contract.Exposure{UI: true, MCP: false} // 第 10.12 节「仅界面」约定
	sp.Scopes = []string{"platform:write"}              // 自助类 mutation（创建自己的任务）
	return []contract.CapabilitySpec{sp}
}

func (s *Service) personalChat(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if c.Principal == nil || c.Principal.Channel != contract.ChannelUI {
		return nil, contract.Errorf(contract.CodeForbidden, "个人助理仅支持界面会话调用")
	}
	if s.AssistantDisabled() {
		return nil, contract.Errorf(contract.CodeUnavailable, "个人助理未启用，请联系管理员在配置中开启 assistant.enabled")
	}
	me := c.Principal.UserID
	// ADR-213：管理员暂停了该员工的助理
	if err := s.assistantSuspendedErr(ctx, c, me); err != nil {
		return nil, err
	}
	var in struct {
		ConversationID *uuid.UUID `json:"conversationId"`
		Message        string     `json:"message"`
		Scope          *struct {
			Caps []string `json:"caps"`
		} `json:"scope"`
		Context     json.RawMessage `json:"context"`
		Refs        json.RawMessage `json:"refs"`
		Attachments json.RawMessage `json:"attachments"`
		PastedFrom  string          `json:"pastedFrom"`
		// ReplaceFrom：编辑重发 / 重新生成，从该轮起替换（ADR-332）
		ReplaceFrom *uuid.UUID `json:"replaceFrom"`
		Role        string     `json:"role"`   // 忽略：来源由服务端判定
		Origin      string     `json:"origin"` // 忽略：来源由服务端判定
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	msg := strings.TrimSpace(in.Message)
	if len([]rune(msg)) > personalChatMaxMessageLen {
		return nil, validationf("message", reasonInvalid, "message 不得超过 %d 个字符", personalChatMaxMessageLen)
	}
	// attachments：随消息上传的附件（ADR-431），在工作区中查到并补全；有附件时 message 可以为空。
	attIn, err := parseAgentAttachmentsInput(in.Attachments)
	if err != nil {
		return nil, err
	}
	if msg == "" && len(attIn) == 0 {
		return nil, validationf("message", reasonRequired, "message 不能为空")
	}
	attachments, err := s.resolveAgentAttachments(ctx, me, attIn)
	if err != nil {
		return nil, err
	}
	msg = agentAttachmentsGoal(msg, attachments)

	// refs：输入框引用（ADR-346），校验后存 used.refs 与消息 refs 块；不改变来源（本人业务数据 / 本人工作区，ADR-241）。
	refs, err := parseAgentRefs(in.Refs)
	if err != nil {
		return nil, err
	}

	// context：空对象/缺省/null 视为未注入；任何非空对象按 page_context（外部数据）计。
	hasContext := false
	var compactContext string
	if len(bytes.TrimSpace(in.Context)) > 0 && !bytes.Equal(bytes.TrimSpace(in.Context), []byte("null")) {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(in.Context, &m); err != nil {
			return nil, validationf("context", reasonInvalid, "context 必须是 JSON 对象")
		}
		if len(m) > 0 {
			hasContext = true
			var buf bytes.Buffer
			if err := json.Compact(&buf, in.Context); err == nil {
				compactContext = buf.String()
			} else {
				compactContext = string(in.Context)
			}
		}
	}

	// 服务端来源判定（14.16.1）：只有界面会话 + 本能力 + 纯输入（无粘贴提示、无页面上下文）才是 console_input → user_directive。
	sources := make([]string, 0, 2)
	if strings.TrimSpace(in.PastedFrom) != "" {
		sources = append(sources, SourceConsolePaste)
	}
	if hasContext {
		sources = append(sources, SourcePageContext)
	}
	if len(sources) == 0 {
		sources = []string{SourceConsoleInput}
	}
	// 会话历史含外部来源（之前任务为 autonomous）时的最保守判定在创建任务事务内、锁定会话行之后进行（审计 H2：
	// 避免并发首轮调用在事务外检查后、插入前被另一条 autonomous 任务插队，导致本轮误判为 user_directive）。

	// 不限定操作范围时 allowedCaps = ["*"]（所有者当前可调的全部能力，按实时权限判定；ADR-195），
	// 不再把全部能力 ID 写入任务卡（能力多于 1000 时曾导致无法创建任务）。
	// 限定范围（scope.caps）时由服务端计算可调能力作为天花板，scope.caps 只能是其子集。
	allowed := []string{contract.AgentAllCaps}
	if in.Scope != nil && len(in.Scope.Caps) > 0 {
		required, err := s.AgentCallableCapabilities(ctx, me)
		if err != nil {
			return nil, fmt.Errorf("计算可调用能力: %w", err)
		}
		selected := map[string]bool{}
		for _, raw := range in.Scope.Caps {
			cid := trimAgentCap(raw)
			if cid == "" {
				return nil, validationf("scope.caps", reasonInvalid, "scope.caps 不能包含空能力 ID")
			}
			if !slices.Contains(required, cid) {
				return nil, validationf("scope.caps", reasonInvalid, "所选操作范围包含当前不可用的能力")
			}
			selected[cid] = true
		}
		allowed = make([]string, 0, len(selected))
		for _, cid := range required { // 保持 service 计算的 required 顺序
			if selected[cid] {
				allowed = append(allowed, cid)
			}
		}
	}
	if allowed == nil {
		allowed = []string{}
	}
	budgetJSON := json.RawMessage(`{}`) // ADR-307：只按余额限制，不冻结次数 / token / 写操作上限

	var out personalChatOut
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		// 与 ClaimTasks 同一把每用户 advisory 锁：串行化「3 活跃任务」判定与创建。
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "agent:user:"+me.String()); err != nil {
			return nil, fmt.Errorf("锁定用户任务计数: %w", err)
		}
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.agent_task
WHERE user_id = $1 AND state IN ('running', 'waiting_user', 'waiting_approval', 'waiting_external')`, me).Scan(&active); err != nil {
			return nil, fmt.Errorf("统计活跃任务: %w", err)
		}
		if active >= MaxActiveTasksPerUser {
			return nil, contract.Errorf(contract.CodeConflict, "同时运行的任务已达 %d 个", MaxActiveTasksPerUser)
		}
		now := s.d.Now()
		var convID uuid.UUID
		if in.ConversationID != nil {
			var owner uuid.UUID
			var kind string
			err := tx.QueryRow(ctx, `SELECT user_id, kind FROM platform.assistant_conversation WHERE id = $1 FOR UPDATE`, *in.ConversationID).Scan(&owner, &kind)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, notFound("会话")
			}
			if err != nil {
				return nil, fmt.Errorf("读取会话: %w", err)
			}
			if owner != me {
				return nil, notFound("会话") // 不泄露他人会话是否存在
			}
			if kind != "personal" {
				return nil, validation("conversationId", reasonInvalid, "只能使用个人助理会话")
			}
			convID = *in.ConversationID
			if in.ReplaceFrom != nil {
				if err := s.personalChatReplaceTx(ctx, tx, convID, *in.ReplaceFrom, truncateAgentRunes(msg, personalChatTitleLen), now); err != nil {
					return nil, err
				}
			}
		} else {
			if in.ReplaceFrom != nil {
				return nil, validation("replaceFrom", reasonInvalid, "重新开始某一轮时必须给出所在的对话")
			}
			convID = s.d.NewID()
			title := truncateAgentRunes(msg, personalChatTitleLen)
			if _, err := tx.Exec(ctx, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind, title_source)
VALUES ($1, NULL, $2, $3, 0, $4, $4, 'personal', 'message')`, convID, me, title, now); err != nil {
				return nil, fmt.Errorf("创建个人助理会话: %w", err)
			}
		}
		// 会话行已 FOR UPDATE 锁定：此时检查历史 autonomous 并决定本轮来源，与并发首轮创建串行化（审计 H2）。
		txSources := append([]string(nil), sources...)
		if in.ConversationID != nil && len(txSources) == 1 && txSources[0] == SourceConsoleInput {
			var prevAuto bool
			if qerr := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.agent_task WHERE conversation_id = $1 AND origin = 'autonomous')`, convID).Scan(&prevAuto); qerr != nil {
				return nil, fmt.Errorf("检查会话历史来源: %w", qerr)
			}
			if prevAuto {
				txSources = append(txSources, SourceConsolePaste)
			}
		}
		txOrigin, oerr := DeriveOrigin(txSources)
		if oerr != nil {
			return nil, oerr
		}
		sessionID, runtimeID, err := s.resolvePersonalSessionTx(ctx, tx, me, convID, now)
		if err != nil {
			return nil, err
		}
		task, err := s.CreateTaskTx(ctx, tx, CreateTaskInput{
			ConversationID: convID,
			UserID:         me,
			Goal:           msg,
			Source:         txSources,
			AllowedCaps:    allowed,
			Budget:         budgetJSON,
			SessionID:      sessionID,
			UserRuntimeID:  runtimeID,
			Priority:       100, // 用户对话优先（第 20.3.6 节）
		})
		if err != nil {
			return nil, err
		}
		if hasContext {
			if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = jsonb_build_object('context', $2::jsonb) WHERE id = $1`,
				task.ID, compactContext); err != nil {
				return nil, fmt.Errorf("保存任务上下文: %w", err)
			}
		}
		if len(refs) > 0 {
			refsJSON, _ := json.Marshal(refs)
			if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = COALESCE(used, '{}'::jsonb) || jsonb_build_object('refs', $2::jsonb) WHERE id = $1`,
				task.ID, string(refsJSON)); err != nil {
				return nil, fmt.Errorf("保存任务引用: %w", err)
			}
		}
		if len(attachments) > 0 {
			attJSON, _ := json.Marshal(attachments)
			if _, err := tx.Exec(ctx, `UPDATE platform.agent_task SET used = COALESCE(used, '{}'::jsonb) || jsonb_build_object('attachments', $2::jsonb) WHERE id = $1`,
				task.ID, string(attJSON)); err != nil {
				return nil, fmt.Errorf("保存任务附件: %w", err)
			}
		}
		var seq int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM platform.assistant_message WHERE conversation_id = $1`, convID).Scan(&seq); err != nil {
			return nil, fmt.Errorf("分配消息序号: %w", err)
		}
		blocks := []map[string]any{{"type": "text", "text": msg}}
		if len(refs) > 0 {
			blocks = append(blocks, map[string]any{"type": "refs", "refs": refs})
		}
		if len(attachments) > 0 {
			blocks = append(blocks, map[string]any{"type": "attachments", "items": attachments})
		}
		content, err := json.Marshal(blocks)
		if err != nil {
			return nil, fmt.Errorf("编码会话消息: %w", err)
		}
		resultJSON, _ := json.Marshal(map[string]any{"taskId": task.ID, "stream": true})
		var idemKey *string
		if c.IdempotencyKey != "" {
			k := c.IdempotencyKey
			idemKey = &k
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.assistant_message (conversation_id, seq, role, content, idempotency_key, result, created_at)
VALUES ($1, $2, 'user', $3::jsonb, $4, $5::jsonb, $6)`, convID, seq, string(content), idemKey, string(resultJSON), now); err != nil {
			return nil, fmt.Errorf("写入会话消息: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.assistant_conversation SET updated_at = $2 WHERE id = $1`, convID, now); err != nil {
			return nil, fmt.Errorf("更新会话时间: %w", err)
		}
		out = personalChatOut{ConversationID: convID, TaskID: task.ID, Stream: true}
		auditArgs, _ := json.Marshal(map[string]any{
			"conversationId": convID, "taskId": task.ID, "source": txSources, "origin": string(txOrigin),
			"allowedCaps": len(allowed), "messageChars": len([]rune(msg)), "refs": len(refs), "attachments": len(attachments),
		})
		return &outcome{
			Value: out, AuditArgs: auditArgs,
			Summary: map[string]any{"conversationId": convID, "taskId": task.ID, "source": txSources, "origin": string(txOrigin)},
		}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil { // 幂等重放：返回首次保存的结果（不重复创建会话/消息/任务）
		return res, nil
	}
	return result(out), nil
}

// resolvePersonalSessionTx 选定任务的运行时会话（第 20.3.2 节）：
//   - 同会话最近任务的 session 对应 user_runtime 仍活跃（creating/running/resetting 且未过期）→ 复用并绑定 user_runtime_id；
//   - 存在 runtime 行但已失效/过期 → 新建 session_id；
//   - 完全没有 runtime 行（运行时应答未启用/尚未接线）→ 8 小时窗口内复用同会话最近任务的 session，否则新建。
//
// 新建会话的运行时创建（rootfs/upper 等）由 runtime 层后续按 session_id 保证；本函数不创建 user_runtime 行。
func (s *Service) resolvePersonalSessionTx(ctx context.Context, tx pgx.Tx, userID, convID uuid.UUID, now time.Time) (uuid.UUID, *uuid.UUID, error) {
	var lastSession uuid.UUID
	var lastCreated time.Time
	var rtID *uuid.UUID
	var rtState *string
	var rtExpires *time.Time
	err := tx.QueryRow(ctx, `SELECT t.session_id, t.created_at, r.id, r.state, r.expires_at
FROM platform.agent_task t LEFT JOIN platform.user_runtime r ON r.session_id = t.session_id
WHERE t.conversation_id = $1 ORDER BY t.created_at DESC, t.id DESC LIMIT 1`, convID).
		Scan(&lastSession, &lastCreated, &rtID, &rtState, &rtExpires)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.d.NewID(), nil, nil
	}
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("查询会话运行时: %w", err)
	}
	if rtID != nil {
		active := rtState != nil && (*rtState == "creating" || *rtState == "running" || *rtState == "resetting") &&
			rtExpires != nil && rtExpires.After(now)
		if active {
			return lastSession, rtID, nil
		}
		return s.d.NewID(), nil, nil
	}
	if now.Sub(lastCreated) < personalChatSessionWindow {
		return lastSession, nil, nil
	}
	return s.d.NewID(), nil, nil
}

// agentTaskIDFromClientID 解析 Agent 任务冻结的 client_id（agent:<task_id>）；非该形态返回 false。
// 普通确认（client "agent-1" 等）不匹配，保持既有行为。
func agentTaskIDFromClientID(clientID string) (uuid.UUID, bool) {
	if !strings.HasPrefix(clientID, "agent:") {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(strings.TrimPrefix(clientID, "agent:"))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, false
	}
	return id, true
}

// 个人助理多轮历史（审计 H2）：同一会话的后续任务需要看到之前的问题/回答（L3 连续对话，20.3.2/14.11）。
// 历史以 assistant_message 为准（user 消息由 personal.chat 写入，assistant 回复在任务 done 后写入）；最多保留最近 limit 条。
func (s *Service) agentConversationHistory(ctx context.Context, task *Task, limit int) ([]AgentMessage, error) {
	if task == nil || task.ConversationID == uuid.Nil {
		return nil, nil
	}
	if limit <= 0 || limit > 60 {
		limit = 20
	}
	type row struct {
		role    string
		content []byte
	}
	var rows []row
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, qerr := tx.Query(ctx, `SELECT role, content FROM platform.assistant_message
WHERE conversation_id = $1 AND created_at <= $2 AND superseded_at IS NULL ORDER BY seq DESC LIMIT $3`, task.ConversationID, task.CreatedAt, limit)
		if qerr != nil {
			return qerr
		}
		defer r.Close()
		for r.Next() {
			var x row
			if err := r.Scan(&x.role, &x.content); err != nil {
				return err
			}
			rows = append(rows, x)
		}
		return r.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取会话历史: %w", err)
	}
	// 倒序取最近 N 条后反转为时间正序。
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	out := make([]AgentMessage, 0, len(rows))
	for _, x := range rows {
		role := AgentRoleUser
		switch x.role {
		case "user":
			role = AgentRoleUser
		case "assistant":
			role = AgentRoleAssistant
		default:
			continue
		}
		var parts []struct {
			Type  string            `json:"type"`
			Text  string            `json:"text"`
			Items []agentAttachment `json:"items"`
		}
		if err := json.Unmarshal(x.content, &parts); err != nil {
			continue
		}
		var blocks []AgentContentBlock
		for _, p := range parts {
			if p.Type == "text" && p.Text != "" {
				blocks = append(blocks, AgentContentBlock{Type: AgentBlockText, Text: p.Text})
			}
		}
		// 之前各轮的附件只留附件段文字（ADR-432：图片不重发；本轮由 agentGoalMessage 重建）。
		for _, p := range parts {
			if p.Type == "attachments" && role == AgentRoleUser && len(p.Items) > 0 && len(blocks) > 0 {
				blocks = append(blocks, AgentContentBlock{Type: AgentBlockText, Text: agentAttachmentsNote(p.Items)})
			}
		}
		if len(blocks) == 0 {
			continue
		}
		out = append(out, AgentMessage{Role: role, Content: blocks})
	}
	// 保证历史从一条用户消息开始（避免切断工具/回答配对；assistant_message 只有纯文本）。
	for len(out) > 0 && out[0].Role != AgentRoleUser {
		out = out[1:]
	}
	// 上一个任务被停止：带上它已完成的步骤与产出的文件，避免"继续"时从头重做（ADR-372）。
	if note, nerr := s.agentStoppedTaskNote(ctx, task); nerr != nil {
		if s.d.Logger != nil {
			s.d.Logger.WarnContext(ctx, "读取被停止任务的进度失败，继续时不带进度", "taskId", task.ID.String(), "err", nerr)
		}
	} else if note != "" && len(out) > 0 {
		out = agentInsertStoppedNote(out, note, task.Goal)
	}
	return out, nil
}

// agentHistoryText 返回消息中的纯文本（用于判断当前 goal 是否已在历史末尾）。
func agentHistoryText(m AgentMessage) string {
	var sb strings.Builder
	for _, b := range m.Content {
		if b.Type == AgentBlockText {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// appendAgentAssistantMessage 在任务 done 后把最终答复写回会话（供下一轮个人助理多轮对话读取）。
// 仅 personal 会话写入；失败只记日志，不影响任务已完成的终态。
func (s *Service) appendAgentAssistantMessage(ctx context.Context, taskID uuid.UUID, text string) {
	s.appendAgentDailyLog(ctx, taskID, text) // 每日工作日志（ADR-257）
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var convID uuid.UUID
		var kind string
		err := tx.QueryRow(ctx, `SELECT c.id, c.kind FROM platform.agent_task t JOIN platform.assistant_conversation c ON c.id = t.conversation_id WHERE t.id = $1`, taskID).Scan(&convID, &kind)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if kind != "personal" {
			return nil
		}
		// 与 personalChat 的消息写入串行：锁会话行后再分配 seq，避免并发下 (conversation_id, seq) 冲突/回复丢失（审计 H2 残余）。
		var locked uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM platform.assistant_conversation WHERE id = $1 FOR UPDATE`, convID).Scan(&locked); err != nil {
			return err
		}
		now := s.d.Now()
		var seq int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM platform.assistant_message WHERE conversation_id = $1`, convID).Scan(&seq); err != nil {
			return err
		}
		content, _ := json.Marshal([]map[string]any{{"type": "text", "text": text}})
		resultJSON, _ := json.Marshal(map[string]any{"taskId": taskID})
		if _, err := tx.Exec(ctx, `INSERT INTO platform.assistant_message (conversation_id, seq, role, content, result, created_at)
VALUES ($1, $2, 'assistant', $3::jsonb, $4::jsonb, $5)`, convID, seq, string(content), string(resultJSON), now); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE platform.assistant_conversation SET updated_at = GREATEST(updated_at, $2) WHERE id = $1`, convID, now)
		return err
	})
	if err != nil && s.d.Logger != nil {
		s.d.Logger.Warn("写个人助理回复消息失败", "taskId", taskID.String(), "err", err)
	}
	s.agentMaybeAutoTitleAsync(ctx, taskID) // 首轮完成后生成会话标题（ADR-333）
}

// ValidateAgentApprovalExecution 在审批通过后、执行冻结调用前复核 Agent 任务仍处于等待该审批的状态（审计 H4）。
// 审批实例（workflow）不直接依赖平台；由 cmd 的 ApprovedCallInvoker 适配器在调用 registry 前调用。
// 非 agent:<uuid> client（普通用户/外部客户端）直接放行，保持既有行为。
func (s *Service) ValidateAgentApprovalExecution(ctx context.Context, clientID, approvalInstanceID string) error {
	taskID, ok := agentTaskIDFromClientID(clientID)
	if !ok {
		return nil
	}
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if task.State != TaskWaitingApproval || task.WaitingFor == nil || task.WaitingFor.ID != approvalInstanceID || approvalInstanceID == "" {
		return contract.Errorf(contract.CodeConflict, "任务已不在等待该审批的状态，不能执行该操作")
	}
	// 等待 TTL 已过（维护扫描可能尚未执行/无 worker）时同样不得执行（审计 H4-1）。
	if task.WaitingFor.ExpiresAt.IsZero() || !task.WaitingFor.ExpiresAt.After(s.d.Now()) {
		return contract.Errorf(contract.CodeConflict, "任务等待审批已超时，不能执行该操作")
	}
	return nil
}

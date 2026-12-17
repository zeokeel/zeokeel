package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 从对话生成技能草稿（第 21.3.9 节，ADR-337；参考 Claude skill-creator、Goose 从会话生成 Recipe）：
// 服务端汇总本人的会话 / 任务（员工消息、助理回答、执行过的步骤与命令原文），调用当前个人助理模型提炼草稿；
// 模型不可用或回复无法解析时退回基础草稿。草稿不落库，员工在编辑器确认后用 mine.save 保存。

const (
	skillDraftMaxConversations = 5
	skillDraftMaxTasks         = 10
	skillDraftTranscriptMax    = 40000 // 汇总素材的字数上限
	skillDraftMaxTokens        = 4000
	skillDraftMsgMax           = 1500
	skillDraftCmdMax           = 2000
)

const skillDraftSystem = `你是一名流程整理助手。员工做完一些工作后，希望把做法存成一个可以重复使用的"技能"，以后让 AI 助理照着做。
请阅读下面的对话素材，提炼出通用、可复用的做法（去掉这一次特有的具体数值、人名、文件路径，改成需要的输入），只输出一个 JSON 对象，不要输出其他文字：
{
  "title": "技能名称，10 字左右的业务说法",
  "description": "一句话说明这个技能做什么",
  "when": "什么时候该用这个技能（员工会怎么说）",
  "instructions": "总体说明与注意事项（Markdown，可空）",
  "steps": [{"title": "一步要做的事", "detail": "怎么做、注意什么（可空）", "gate": "auto | checkpoint | confirm"}],
  "inputs": [{"name": "需要员工提供的信息", "description": "说明", "required": true}],
  "outputs": [{"kind": "file | record | message", "description": "产出是什么"}],
  "files": [{"name": "可复用脚本或模板的文件名", "content": "全文"}]
}
规则：
- 转账 / 付款、删除数据、对外发送（邮件、消息、提交到外部系统）等不可逆的步骤，gate 必须是 "confirm"（需人工确认）；需要员工核对中间结果的步骤用 "checkpoint"；其余用 "auto"。
- 把结果交给员工本人（交付报告、提交文件、放到交付区、回复员工）不是不可逆操作，gate 用 "auto"，不要标 "confirm"。
- 输入只把"每次都必须由员工提供、没有它就做不了"的标为 required: true；有默认值、可选或能从上下文推断的输入 required 为 false，并在 description 里写明默认值。
- 对话里用过的命令或脚本如果值得复用，整理成 files 中的脚本（参数化，不要写死个人路径、账号密码）。
- 用员工的语言（中文）书写，不要出现内部能力 ID。`

func (s *Service) skillMineDraft(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConversationIDs []uuid.UUID `json:"conversationIds"`
		TaskIDs         []uuid.UUID `json:"taskIds"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := requireUser(c); err != nil {
		return nil, err
	}
	if len(in.ConversationIDs)+len(in.TaskIDs) == 0 {
		return nil, validation("conversationIds", reasonRequired, "请至少选择一个对话")
	}
	if len(in.ConversationIDs) > skillDraftMaxConversations || len(in.TaskIDs) > skillDraftMaxTasks {
		return nil, validation("conversationIds", reasonInvalid, fmt.Sprintf("一次最多选择 %d 个对话、%d 个任务", skillDraftMaxConversations, skillDraftMaxTasks))
	}
	tr, convIDs, taskIDs, firstConv, err := s.collectSkillTranscript(ctx, c.Principal.UserID, in.ConversationIDs, in.TaskIDs)
	if err != nil {
		return nil, err
	}
	draft, err := s.modelSkillDraft(ctx, c.Principal.UserID, firstConv, tr)
	if err != nil {
		return nil, err
	}
	draft.SourceConversationIDs, draft.SourceTaskIDs = convIDs, taskIDs
	if draft.Steps == nil {
		draft.Steps = []skillStep{}
	}
	if draft.Inputs == nil {
		draft.Inputs = []skillInput{}
	}
	if draft.Outputs == nil {
		draft.Outputs = []skillOutput{}
	}
	if draft.Files == nil {
		draft.Files = []skillFile{}
	}
	draft.Notes = []skillNote{}
	return &contract.Result{Value: draft, Text: "技能草稿"}, nil
}

// collectSkillTranscript 读取本人的会话与任务素材；任一项不是本人的返回 not_found（不泄露存在性）。
func (s *Service) collectSkillTranscript(ctx context.Context, userID uuid.UUID, convs, tasks []uuid.UUID) (skillTranscript, []string, []string, *uuid.UUID, error) {
	var tr skillTranscript
	convIDs, taskIDs := []string{}, []string{}
	var firstConv *uuid.UUID
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var allTasks []uuid.UUID
		seenTask := map[uuid.UUID]bool{}
		for _, cid := range convs {
			var title string
			if err := tx.QueryRow(ctx, skillMineQ("skill_draft_conversation"), cid, userID).Scan(&title); err != nil {
				if err == pgx.ErrNoRows {
					return notFound("对话")
				}
				return err
			}
			if firstConv == nil {
				id := cid
				firstConv = &id
			}
			convIDs = append(convIDs, cid.String())
			tr.Titles = append(tr.Titles, strings.TrimSpace(title))
			rows, err := tx.Query(ctx, skillMineQ("skill_draft_messages"), cid)
			if err != nil {
				return err
			}
			for rows.Next() {
				var role string
				var content []byte
				if err := rows.Scan(&role, &content); err != nil {
					rows.Close()
					return err
				}
				text := truncateRunes(strings.TrimSpace(messageText(content)), skillDraftMsgMax)
				if text == "" {
					continue
				}
				if role == "user" {
					tr.Requests = append(tr.Requests, text)
				} else {
					tr.Answers = append(tr.Answers, text)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			trows, err := tx.Query(ctx, skillMineQ("skill_draft_conversation_tasks"), cid, userID)
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(trows, pgx.RowTo[uuid.UUID])
			if err != nil {
				return err
			}
			for i := len(ids) - 1; i >= 0; i-- {
				if !seenTask[ids[i]] {
					seenTask[ids[i]] = true
					allTasks = append(allTasks, ids[i])
				}
			}
		}
		for _, tid := range tasks {
			var goal, summary string
			var conv *uuid.UUID
			if err := tx.QueryRow(ctx, skillMineQ("skill_draft_task"), tid, userID).Scan(&goal, &conv, &summary); err != nil {
				if err == pgx.ErrNoRows {
					return notFound("任务")
				}
				return err
			}
			taskIDs = append(taskIDs, tid.String())
			if firstConv == nil && conv != nil {
				firstConv = conv
			}
			if !seenTask[tid] {
				seenTask[tid] = true
				allTasks = append(allTasks, tid)
				tr.Requests = append(tr.Requests, truncateRunes(strings.TrimSpace(goal), skillDraftMsgMax))
				if summary = strings.TrimSpace(summary); summary != "" {
					tr.Answers = append(tr.Answers, truncateRunes(summary, skillDraftMsgMax))
				}
			}
		}
		if len(allTasks) == 0 {
			return nil
		}
		rows, err := tx.Query(ctx, skillMineQ("skill_draft_turns"), allTasks)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			var resp AgentModelResponse
			if json.Unmarshal(raw, &resp) != nil {
				continue
			}
			for _, b := range resp.Content {
				if b.Type == AgentBlockToolUse {
					addSkillTranscriptStep(&tr, b.Name, b.Input)
				}
			}
		}
		return rows.Err()
	})
	if err != nil {
		return tr, nil, nil, nil, err
	}
	return tr, convIDs, taskIDs, firstConv, nil
}

// addSkillTranscriptStep 把一次工具调用记为素材：bash 记命令原文；写文件记路径与内容；其他记工具名。
func addSkillTranscriptStep(tr *skillTranscript, name string, input json.RawMessage) {
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	str := func(k string) string {
		v, _ := in[k].(string)
		return strings.TrimSpace(v)
	}
	switch name {
	case AgentToolBash:
		if cmd := str("command"); cmd != "" {
			tr.Commands = append(tr.Commands, truncateRunes(cmd, skillDraftCmdMax))
		}
	case AgentToolWriteFile:
		tr.Steps = append(tr.Steps, "写文件 "+str("path")+"：\n"+truncateRunes(str("content"), skillDraftCmdMax))
	case AgentToolFinish, AgentToolUpdatePlan:
	default:
		desc := name
		if q := str("query"); q != "" {
			desc += "（" + truncateRunes(q, 100) + "）"
		}
		tr.Steps = append(tr.Steps, desc)
	}
}

// render 把素材汇总为发给模型的文本（总量 ≤ skillDraftTranscriptMax 字，超出时截断较长的部分）。
func (tr skillTranscript) render() string {
	var b strings.Builder
	write := func(s string) bool {
		if utf8.RuneCountInString(b.String())+utf8.RuneCountInString(s) > skillDraftTranscriptMax {
			return false
		}
		b.WriteString(s)
		return true
	}
	if len(tr.Titles) > 0 {
		write("【对话标题】" + strings.Join(tr.Titles, "；") + "\n")
	}
	write("\n【员工的请求】\n")
	for _, r := range tr.Requests {
		if !write("- " + r + "\n") {
			break
		}
	}
	if len(tr.Commands) > 0 {
		write("\n【执行过的命令】\n")
		for _, c := range tr.Commands {
			if !write("```\n" + c + "\n```\n") {
				break
			}
		}
	}
	if len(tr.Steps) > 0 {
		write("\n【其他步骤】\n")
		for _, s := range tr.Steps {
			if !write("- " + s + "\n") {
				break
			}
		}
	}
	if len(tr.Answers) > 0 {
		write("\n【助理的回答】\n")
		for _, a := range tr.Answers {
			if !write("- " + a + "\n") {
				break
			}
		}
	}
	return b.String()
}

// modelSkillDraft 调用当前个人助理模型生成草稿（计量用途 skill；按计费开关预扣 / 结算）；模型未配置、调用失败或
// 回复无法解析时退回基础草稿。计费预扣被拒（预算不足等）按错误返回，员工看到原因。
func (s *Service) modelSkillDraft(ctx context.Context, userID uuid.UUID, conv *uuid.UUID, tr skillTranscript) (skillDraft, error) {
	opts := s.agentRuntimeOptions()
	if opts.Model == nil {
		return basicSkillDraft(tr), nil
	}
	req := AgentModelRequest{System: skillDraftSystem, MaxTokens: skillDraftMaxTokens, Purpose: "personal",
		Messages: []AgentMessage{{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: "请根据以下素材生成技能草稿：\n\n" + tr.render()}}}}}
	prompt := agentEstimatePromptTokens(req.System, req.Messages, nil)
	var res *BillingReservation
	if opts.Billing != nil {
		var modelID string
		var binding any
		var err error
		switch bb := opts.Billing.(type) {
		case AgentBillingBindingFor:
			modelID, binding, err = bb.BillingBindingFor(ctx, "personal")
		case AgentBillingBinding:
			modelID, binding, err = bb.BillingBinding(ctx)
		default:
			modelID, err = opts.Billing.BillingModel(ctx)
		}
		if err != nil {
			return basicSkillDraft(tr), nil
		}
		req.Model, req.Binding = modelID, binding
		if modelID != "" {
			res, err = s.BillingReserveCall(ctx, BillingCallInput{UserID: userID, ConversationID: conv, Purpose: "skill", ModelID: modelID,
				PromptTokens: prompt, MaxTokens: skillDraftMaxTokens, RequestID: fmt.Sprintf("skill-draft:%s:%d", userID, time.Now().UnixNano())})
			if err != nil {
				return skillDraft{}, err
			}
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	resp, err := opts.Model.Stream(callCtx, req, nil)
	cancel()
	bg, bcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer bcancel()
	if err != nil || resp == nil {
		if res != nil {
			_ = s.BillingReleaseCall(bg, res)
		}
		if s.d.Logger != nil {
			s.d.Logger.WarnContext(ctx, "生成技能草稿的模型调用失败，退回基础草稿", "err", err)
		}
		return basicSkillDraft(tr), nil
	}
	if res != nil {
		u := agentUsageOrEstimate(resp, prompt)
		if serr := s.BillingSettleUsage(bg, res, BillingUsage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
			CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens, Estimated: u.Estimated}); serr != nil && s.d.Logger != nil {
			s.d.Logger.WarnContext(ctx, "结算技能草稿费用失败", "err", serr)
		}
	}
	text := ""
	for _, b := range resp.Content {
		if b.Type == AgentBlockText {
			text += b.Text
		}
	}
	if d, ok := parseSkillDraftReply(text); ok {
		return d, nil
	}
	return basicSkillDraft(tr), nil
}

var _ = contract.CodeValidationFailed

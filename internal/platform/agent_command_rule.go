package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 会话级命令规则（ADR-242）：员工在命令审批卡选择「本次对话内都允许」后，同一会话中
// "员工指令 + 读过外部内容"的任务执行沙箱命令不再询问。规则只放宽命令执行（见 agent_taint.go）。
// 查看：platform.assistant.conversation.get 的 commandRule；撤销：platform.assistant.command_rule.revoke。

// conversationCommandRule 是 assistant_conversation.command_rule 的结构。
type conversationCommandRule struct {
	AllowCommands bool       `json:"allowCommands"`
	GrantedAt     *time.Time `json:"grantedAt,omitempty"`
	GrantedBy     *uuid.UUID `json:"grantedBy,omitempty"`
}

// parseCommandRule 解析规则列；未允许或无法解析时返回 nil。
func parseCommandRule(raw []byte) *conversationCommandRule {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var r conversationCommandRule
	if json.Unmarshal(raw, &r) != nil || !r.AllowCommands {
		return nil
	}
	return &r
}

// setConversationCommandRuleTx 写入会话规则（回答命令审批时与回答同一事务）。
func setConversationCommandRuleTx(ctx context.Context, tx pgx.Tx, conversationID, userID uuid.UUID) error {
	if _, err := tx.Exec(ctx, conversationQ("assistant_conversation_command_rule_set"), conversationID, time.Now().UTC(), userID); err != nil {
		return fmt.Errorf("写入会话命令规则: %w", err)
	}
	return nil
}

// conversationAllowsCommands 报告会话是否已允许直接执行命令；读取失败时按未允许处理（落在安全侧：多问一次）。
func (s *Service) conversationAllowsCommands(ctx context.Context, conversationID uuid.UUID) bool {
	if conversationID == uuid.Nil {
		return false
	}
	var raw []byte
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, conversationQ("assistant_conversation_command_rule_get"), conversationID).Scan(&raw)
	})
	if err != nil {
		return false
	}
	return parseCommandRule(raw) != nil
}

func (s *Service) assistantCommandRuleSpecs() []contract.CapabilitySpec {
	convID := prop("conversationId", uuidType)
	revoke := mutationSpec("platform.assistant.command_rule.revoke", "撤销对话内的命令许可",
		"撤销本人在某个助理会话中给出的「本次对话内都允许」：之后助理读过外部内容再执行命令时会重新询问。没有许可时也返回成功。",
		contract.RiskLow, true, convID,
		outSchema(`"conversationId":`+uuidType+`,"revoked":{"type":"boolean","enum":[true]}`, "conversationId", "revoked"),
		[]string{"conversationId"}, s.assistantCommandRuleRevoke,
		ex("撤销命令许可", `{"conversationId":"`+agentTaskExampleConversation+`"}`, `{"conversationId":"`+agentTaskExampleConversation+`","revoked":true}`))
	uiOnly(&revoke)
	revoke.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{revoke}
}

func (s *Service) assistantCommandRuleRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConversationID uuid.UUID `json:"conversationId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	out := map[string]any{"conversationId": in.ConversationID, "revoked": true}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var owner uuid.UUID
		var kind string
		err := tx.QueryRow(ctx, conversationQ("assistant_conversation_lock"), in.ConversationID).Scan(&owner, &kind)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (owner != c.Principal.UserID || kind != "personal")) {
			return nil, notFound("会话")
		}
		if err != nil {
			return nil, fmt.Errorf("读取会话: %w", err)
		}
		if _, err := tx.Exec(ctx, conversationQ("assistant_conversation_command_rule_clear"), in.ConversationID); err != nil {
			return nil, fmt.Errorf("撤销会话命令规则: %w", err)
		}
		return &outcome{Value: out}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

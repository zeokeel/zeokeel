package platform

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 删除个人助理会话（第 20.3.2 节）：会话下还有未结束（非 done/failed/cancelled）的任务时拒绝，
// 并在错误 details.activeTaskIds 中列出这些任务，界面据此提供「取消这些任务后删除」的按钮（不留死路）。
// 否则 ON DELETE CASCADE 会把运行中的任务连同其回合、事件一起删掉。

//go:embed agent_conversation_delete.sql
var agentConversationDeleteSQLText string

var agentConversationDeleteSQL = parseNamedSQL(agentConversationDeleteSQLText)

// DeletePersonalConversation 删除本人的个人助理会话；返回删除的行数（1）。
func (s *Service) DeletePersonalConversation(ctx context.Context, userID, convID uuid.UUID) (int, error) {
	n := 0
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		n, err = s.deletePersonalConversationTx(ctx, tx, userID, convID)
		return err
	})
	return n, err
}

func (s *Service) deletePersonalConversationTx(ctx context.Context, tx pgx.Tx, userID, convID uuid.UUID) (int, error) {
	var id uuid.UUID
	if err := tx.QueryRow(ctx, agentConversationDeleteSQL["lock_own_personal"], convID, userID).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, notFound("会话")
		}
		return 0, fmt.Errorf("锁定会话: %w", err)
	}
	rows, err := tx.Query(ctx, agentConversationDeleteSQL["active_tasks"], convID)
	if err != nil {
		return 0, fmt.Errorf("检查会话的未结束任务: %w", err)
	}
	active, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("检查会话的未结束任务: %w", err)
	}
	if len(active) > 0 {
		ids := make([]string, 0, len(active))
		for _, a := range active {
			ids = append(ids, a.String())
		}
		e := contract.Errorf(contract.CodeConflict, "这个对话里还有 %d 个任务没有结束，请先取消或等它们完成后再删除", len(active))
		e.Details = map[string]any{"activeTaskIds": ids}
		return 0, e
	}
	// 释放该对话的沙箱（ADR-317）：同事务标记待释放，回收循环随后停止并释放端口/网段/改动层（工作区保留）。
	if err := s.markConversationRuntimesTx(ctx, tx, convID); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, agentConversationDeleteSQL["delete"], convID)
	if err != nil {
		return 0, fmt.Errorf("删除会话: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *Service) agentConversationDeleteSpecs() []contract.CapabilitySpec {
	del := mutationSpec("platform.assistant.conversation.delete", "删除助理会话",
		"删除本人的一个个人助理会话及其消息与已结束的任务。会话中仍有未结束的任务（排队、执行中、等待、已暂停）时返回 conflict，"+
			"details.activeTaskIds 列出这些任务：先取消（platform.agent.task.cancel）或等其完成后再删除。",
		contract.RiskMedium, true, prop("conversationId", uuidType), outSchema(`"deleted":{"type":"boolean"}`, "deleted"),
		[]string{"conversationId"}, s.agentConversationDelete,
		ex("删除会话", `{"conversationId":"`+agentTaskExampleDeletableConversation+`"}`, `{"deleted":true}`))
	del.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{del}
}

// agentTaskExampleDeletableConversation 是删除示例使用的空会话（agent_task_examples_test 种子）。
const agentTaskExampleDeletableConversation = "0193a5c0-0000-7000-8000-00000000e011"

func (s *Service) agentConversationDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConversationID uuid.UUID `json:"conversationId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := s.deletePersonalConversationTx(ctx, tx, c.Principal.UserID, in.ConversationID); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"deleted": true}}, nil
	})
	if err == nil {
		// 对话的草稿区随对话删除（ADR-359；失败由到期清理兜底）。
		s.removeConversationScratch(ctx, c.Principal.UserID, in.ConversationID)
	}
	return res, err
}

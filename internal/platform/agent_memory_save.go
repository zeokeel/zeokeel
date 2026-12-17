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

// memory_save 的去重与合并（第 21.14.5 节，ADR-344）与自动记忆开关（ADR-345）。

// agentMemorySaveResult 是一次保存的结果。
type agentMemorySaveResult struct {
	Op       string // saved | existing | updated | needs_decision
	Item     agentMemoryItem
	Previous string
	Related  []agentMemoryItem
}

// runAgentMemorySave 执行 memory_save：只写 task.UserID 的记忆。
func (s *Service) runAgentMemorySave(ctx context.Context, task *Task, call agentToolCall) agentMemoryOutcome {
	var in struct {
		Content  string `json:"content"`
		Kind     string `json:"kind"`
		Replaces string `json:"replaces"`
		ForceNew bool   `json:"force_new"`
	}
	if json.Unmarshal(call.Input, &in) != nil {
		return agentMemoryErr("参数不合法")
	}
	kind, err := normalizeAgentLongTermKind(in.Kind)
	if err != nil {
		return agentMemoryErr("kind 只能是 fact（事实）或 preference（偏好）")
	}
	content, err := normalizeAgentMemoryContent(in.Content)
	if err != nil {
		return agentMemoryErr(contract.AsError(err).Message)
	}
	source, detail := AgentMemorySourceConversation, ""
	external := false
	if ext := agentTaskExternalSources(task); len(ext) > 0 {
		source, detail, external = AgentMemorySourceExternal, strings.Join(ext, ","), true
	}
	var replaces *uuid.UUID
	if r := strings.TrimSpace(in.Replaces); r != "" {
		id, err := uuid.Parse(r)
		if err != nil {
			return agentMemoryErr("replaces 不是有效的记忆 id，请先用 memory_search 查找")
		}
		// 外部内容不能诱导助理改写员工的记忆（与 memory_forget 一致，ADR-258、344）。
		if external || task.Origin != contract.AgentOriginUserDirective {
			return agentMemoryErr("本次任务不能更新已有记忆，请员工在「助理记得什么」页面修改")
		}
		replaces = &id
	}
	var res agentMemorySaveResult
	taskID := task.ID
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		p, err := loadAgentPersonaTx(ctx, tx, task.UserID)
		if err != nil {
			return err
		}
		if !p.MemoryEnabled {
			return contract.Errorf(contract.CodeUnavailable, "员工已关闭记忆功能，不能保存")
		}
		if !p.MemoryAuto && !agentMemoryExplicitIntent(task.Goal) {
			return contract.Errorf(contract.CodeUnavailable, "员工关闭了自动记忆：只有员工明确要求记住时才能保存；需要的话请员工说\"记住……\"或到「助理记得什么」页面添加")
		}
		res, err = s.saveAgentMemoryMergeTx(ctx, tx, task.UserID, kind, content, source, detail, &taskID, replaces, in.ForceNew, external)
		if err != nil {
			return err
		}
		if res.Op != "saved" && res.Op != "updated" {
			return nil
		}
		return s.agentMemoryAudit(ctx, tx, task.UserID, "agent:"+task.ID.String(), contract.ChannelAgent, "platform.agent.memory.save",
			map[string]any{"id": res.Item.ID, "kind": kind, "chars": utf8.RuneCountInString(content), "source": source, "taskId": task.ID, "op": res.Op})
	})
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) {
			return agentMemoryErr(ce.Message)
		}
		return agentMemoryErr("保存记忆失败，请稍后再试")
	}
	if res.Op == "needs_decision" {
		type rel struct {
			ID      uuid.UUID `json:"id"`
			Kind    string    `json:"kind"`
			Content string    `json:"content"`
		}
		related := make([]rel, 0, len(res.Related))
		for _, m := range res.Related {
			related = append(related, rel{ID: m.ID, Kind: m.Kind, Content: m.Content})
		}
		raw, _ := json.Marshal(map[string]any{"status": "needs_decision", "related": related,
			"note": "还没有保存：已有相近的记忆。如果是情况变了（新说法取代旧说法），再次调用 memory_save 并传 replaces=旧记忆 id；如果确实是另一条信息，传 force_new=true。"})
		return agentMemoryOutcome{Raw: raw, Extra: map[string]any{"memoryDecision": map[string]any{"related": len(related)}}}
	}
	out := map[string]any{"status": res.Op, "id": res.Item.ID, "existing": res.Op == "existing"}
	memory := map[string]any{
		"op": "saved", "id": res.Item.ID.String(), "content": res.Item.Content, "kind": res.Item.Kind, "source": res.Item.Source,
		"existing": res.Op == "existing",
	}
	if res.Op == "updated" {
		out["previous"] = res.Previous
		memory["op"], memory["previous"] = "updated", res.Previous
	}
	raw, _ := json.Marshal(out)
	return agentMemoryOutcome{Raw: raw, Extra: map[string]any{"memory": memory}}
}

// saveAgentMemoryMergeTx 按 ADR-344 保存：完全相同 → existing；replaces → 更新指定条目；
// 未 force_new 时按二字词重合度：≥ 0.6 原地更新（外部来源不覆盖，返回 existing），0.3～0.6 → needs_decision；其余新增。
func (s *Service) saveAgentMemoryMergeTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, kind, content, source, detail string,
	taskID *uuid.UUID, replaces *uuid.UUID, forceNew, external bool) (agentMemorySaveResult, error) {
	if m, err := scanAgentMemory(tx.QueryRow(ctx, memoryQ("agent_memory_find_same"), userID, content)); err == nil {
		return agentMemorySaveResult{Op: "existing", Item: m}, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return agentMemorySaveResult{}, fmt.Errorf("检查重复记忆: %w", err)
	}
	if replaces != nil {
		return s.replaceAgentMemoryTx(ctx, tx, userID, *replaces, kind, content, source, detail, taskID)
	}
	if !forceNew {
		cands, _, err := queryAgentMemoriesTx(ctx, tx, userID, []string{AgentMemoryFact, AgentMemoryPreference}, content, false, 10, 0)
		if err != nil {
			return agentMemorySaveResult{}, err
		}
		var best *agentMemoryItem
		bestSim := 0.0
		var related []agentMemoryItem
		for i := range cands {
			sim := agentMemorySimilarity(content, cands[i].Content)
			if sim > bestSim {
				bestSim, best = sim, &cands[i]
			}
			if sim >= agentMemoryRelatedThreshold && sim < agentMemoryMergeThreshold && len(related) < agentMemoryRelatedMax {
				related = append(related, cands[i])
			}
		}
		if best != nil && bestSim >= agentMemoryMergeThreshold {
			if external {
				return agentMemorySaveResult{Op: "existing", Item: *best}, nil
			}
			return s.replaceAgentMemoryTx(ctx, tx, userID, best.ID, kind, content, source, detail, taskID)
		}
		if len(related) > 0 {
			return agentMemorySaveResult{Op: "needs_decision", Related: related}, nil
		}
	}
	m, existing, err := s.saveAgentMemoryTx(ctx, tx, userID, kind, content, source, detail, taskID)
	if err != nil {
		return agentMemorySaveResult{}, err
	}
	op := "saved"
	if existing {
		op = "existing"
	}
	return agentMemorySaveResult{Op: op, Item: m}, nil
}

func (s *Service) replaceAgentMemoryTx(ctx context.Context, tx pgx.Tx, userID, id uuid.UUID, kind, content, source, detail string, taskID *uuid.UUID) (agentMemorySaveResult, error) {
	now := s.d.Now()
	var prev string
	var created time.Time
	err := tx.QueryRow(ctx, memoryQ("agent_memory_replace"), id, userID, content, kind, source, detail, taskID, agentMemoryTSText(content), now).Scan(&prev, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return agentMemorySaveResult{}, contract.Errorf(contract.CodeNotFound, "没有这条记忆（replaces 的 id 不对），请先用 memory_search 查找")
	}
	if err != nil {
		return agentMemorySaveResult{}, fmt.Errorf("更新记忆: %w", err)
	}
	return agentMemorySaveResult{Op: "updated", Previous: prev, Item: agentMemoryItem{
		ID: id, Kind: kind, Content: content, Source: source, SourceDetail: detail, CreatedAt: created, UpdatedAt: now,
	}}, nil
}

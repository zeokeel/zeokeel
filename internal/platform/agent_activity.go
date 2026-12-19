package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 助理行为审计 agent_activity（第 21.17.2 节，ADR-476）：只记元数据（来源、状态、耗时、回合数、token），禁止正文。
// 当前记录任务开始（task.start）与结束（task.end）；能力调用另有 audit / call_log，出网另有 sandbox_egress。
// 查询 platform.agent.activity.query：本人看自己的；平台管理员、审计员看全部（分级管理员的范围查询为后续）。
// 按月分区，保留 agent.activity_retention_days（默认 180 天），由分区维护删除过期分区（internal/workflow/partitions.go）。

//go:embed agent_activity.sql
var agentActivitySQLText string

var agentActivitySQL = parseNamedSQL(agentActivitySQLText)

func activityQ(name string) string { return namedQ(agentActivitySQL, "agent_activity.sql", name) }

const (
	agentActivityQueryMax = 200
)

// agentActivity 是 agent_activity 的一行（写入用）。
type agentActivity struct {
	At      time.Time
	UserID  uuid.UUID
	TaskID  *uuid.UUID
	Kind    string
	Action  string
	Summary map[string]any
	Outcome string
}

func recordAgentActivityTx(ctx context.Context, tx pgx.Tx, a agentActivity) error {
	sum, err := json.Marshal(a.Summary)
	if err != nil {
		return fmt.Errorf("编码行为记录: %w", err)
	}
	if a.Outcome == "" {
		a.Outcome = "ok"
	}
	if _, err := tx.Exec(ctx, activityQ("activity_insert"), a.At, a.UserID, a.TaskID, a.Kind, a.Action, string(sum), a.Outcome); err != nil {
		return fmt.Errorf("写入助理行为记录: %w", err)
	}
	return nil
}

// recordTaskStartTx 记录任务开始：来源、自主度、优先级、是否子任务（不记目标原文）。
func recordTaskStartTx(ctx context.Context, tx pgx.Tx, t *Task) error {
	id := t.ID
	return recordAgentActivityTx(ctx, tx, agentActivity{
		At: t.CreatedAt, UserID: t.UserID, TaskID: &id, Kind: "task", Action: "task.start",
		Summary: map[string]any{"origin": string(t.Origin), "source": t.Source, "priority": t.Priority, "subtask": t.ParentTaskID != nil},
	})
}

// recordTaskEndTx 记录任务结束：状态、耗时、回合数、模型调用与 token、写操作次数、失败原因键（不记结果正文）。
func recordTaskEndTx(ctx context.Context, tx pgx.Tx, t *Task, at time.Time) error {
	var turns int
	if err := tx.QueryRow(ctx, activityQ("activity_task_turns"), t.ID).Scan(&turns); err != nil {
		return fmt.Errorf("统计任务回合: %w", err)
	}
	used := parseAgentUsedCounters(t.Used)
	sum := map[string]any{
		"state": string(t.State), "origin": string(t.Origin), "durationMs": at.Sub(t.CreatedAt).Milliseconds(), "turns": turns,
		"modelCalls": used.ModelCalls, "inputTokens": used.InputTokens, "outputTokens": used.OutputTokens, "writes": used.Writes,
	}
	outcome := "ok"
	if t.State == TaskFailed {
		outcome = "error"
	}
	if t.Error != nil && t.Error.Reason != "" {
		sum["reason"] = t.Error.Reason
	}
	id := t.ID
	return recordAgentActivityTx(ctx, tx, agentActivity{At: at, UserID: t.UserID, TaskID: &id, Kind: "task", Action: "task.end", Summary: sum, Outcome: outcome})
}

// settingDaysTx 读取天数设置；缺省、无法解析或小于 1 时取默认值。
func settingDaysTx(ctx context.Context, tx pgx.Tx, key string, def int) (int, error) {
	raw, err := store.GetSetting(ctx, tx, key)
	if errors.Is(err, store.ErrNotFound) {
		return def, nil
	}
	if err != nil {
		return 0, fmt.Errorf("读取设置 %s: %w", key, err)
	}
	var n int
	if json.Unmarshal(raw, &n) != nil || n < 1 {
		return def, nil
	}
	return n, nil
}

type agentActivityOut struct {
	ID      string          `json:"id"`
	At      time.Time       `json:"at"`
	UserID  uuid.UUID       `json:"userId"`
	TaskID  *uuid.UUID      `json:"taskId"`
	Kind    string          `json:"kind"`
	Action  string          `json:"action"`
	Summary json.RawMessage `json:"summary"`
	Outcome string          `json:"outcome"`
}

const agentActivityKindEnum = `{"type":"string","enum":["task","tool","sandbox_exec","browser","file","mail","im","approval","rule","memory","profile","computer"]}`

func (s *Service) agentActivitySpecs() []contract.CapabilitySpec {
	item := `{"type":"object","properties":{"id":{"type":"string"},"at":{"type":"string","format":"date-time"},"userId":` + uuidType +
		`,"taskId":{"type":["string","null"]},"kind":{"type":"string"},"action":{"type":"string"},"summary":{"type":"object"},"outcome":{"type":"string"}},` +
		`"required":["id","at","userId","kind","action","summary","outcome"]}`
	in := prop("userId", uuidType) + "," + prop("kind", agentActivityKindEnum) + "," +
		prop("since", `{"type":"string","format":"date-time"}`) + "," + prop("until", `{"type":"string","format":"date-time"}`) + "," +
		prop("limit", `{"type":"integer","minimum":1,"maximum":200}`) + "," + prop("cursor", `{"type":"string","maxLength":32}`)
	sp := querySpec("platform.agent.activity.query", "查询助理行为记录",
		"查询个人助理的行为记录（agent_activity）：只有元数据（任务开始 / 结束、来源、状态、耗时、回合数、token），不含对话、目标与结果原文。"+
			"员工只能查本人的；平台管理员与审计员可按 userId 查任何员工。按时间倒序，nextCursor 继续翻页。",
		in, outSchema(`"items":{"type":"array","items":`+item+`},"nextCursor":{"type":"string"}`, "items"), s.agentActivityQuery,
		ex("查本人的任务记录", `{"kind":"task","limit":20}`, ""))
	sp.Scopes = []string{"platform:read"}
	return []contract.CapabilitySpec{sp}
}

func (s *Service) agentActivityQuery(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID *uuid.UUID `json:"userId"`
		Kind   *string    `json:"kind"`
		Since  *time.Time `json:"since"`
		Until  *time.Time `json:"until"`
		Limit  int        `json:"limit"`
		Cursor string     `json:"cursor"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	sub, err := s.Subject(ctx, me)
	if err != nil {
		return nil, err
	}
	all := slices.Contains(sub.PlatformRoles, RolePlatformAdmin) || slices.Contains(sub.PlatformRoles, RoleAuditor)
	user := in.UserID
	switch {
	case user != nil && *user != me && !all:
		return nil, contract.Errorf(contract.CodeForbidden, "只能查看本人的助理行为记录")
	case user == nil && !all:
		user = &me
	}
	limit := in.Limit
	if limit <= 0 || limit > agentActivityQueryMax {
		limit = 50
	}
	var cursor *int64
	if in.Cursor != "" {
		v, perr := strconv.ParseInt(in.Cursor, 10, 64)
		if perr != nil || v <= 0 {
			return nil, validationf("cursor", reasonInvalid, "cursor 无效")
		}
		cursor = &v
	}
	items := []agentActivityOut{}
	err = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, activityQ("activity_query"), user, in.Kind, in.Since, in.Until, cursor, limit+1)
		if err != nil {
			return fmt.Errorf("查询助理行为记录: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var o agentActivityOut
			var id int64
			var sum []byte
			if err := rows.Scan(&id, &o.At, &o.UserID, &o.TaskID, &o.Kind, &o.Action, &sum, &o.Outcome); err != nil {
				return fmt.Errorf("读取助理行为记录: %w", err)
			}
			o.ID, o.Summary = strconv.FormatInt(id, 10), json.RawMessage(sum)
			items = append(items, o)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if len(items) > limit {
		items = items[:limit]
		out["nextCursor"] = items[limit-1].ID
	}
	out["items"] = items
	return result(out), nil
}

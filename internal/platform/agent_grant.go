package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// GrantToken（第 20.4.5 节，ADR-156、ADR-476）：员工在对话中明确下达的指令（origin = user_directive）
// 创建任务时，服务端按本轮操作范围签发授权令牌：
//   - caps = 任务卡 allowedCaps（服务端计算：不限定时为 "*"，限定时为 scope.caps 与可调能力的交集），前端只能选子集；
//   - 有效期 agentGrantTTL（24 小时），落库 platform.agent_grant_token，任务记 grant_jti；
//   - 每次写操作调用前校验：令牌有效且覆盖该能力时按员工指令免确认（低风险、非删除）；
//     已撤销 / 已过期 / 不覆盖时 Principal.AgentGrantExcluded = true，registry 按 autonomous 弹确认卡，并写任务事件 grant_excluded；
//   - 员工可撤销本人任务的令牌（platform.agent.grant.revoke，仅界面）：之后该任务的写操作都要确认。
// 子任务（ADR-469）继承主任务来源，不另签令牌，沿用主任务的 grant_jti：主任务的令牌撤销或过期，子任务同样失效。
// 范围外的能力本来就不在 allowedCaps 内，由 registry 第 ①′ 步按不存在拒绝。升级前创建的任务没有令牌（grant_jti 为 NULL），行为不变。

//go:embed agent_grant.sql
var agentGrantSQLText string

var agentGrantSQL = parseNamedSQL(agentGrantSQLText)

const (
	// agentGrantTTL 是 GrantToken 的有效期：覆盖一次指令下的长任务（含等待回答、等待外部结果），过期后写操作改为确认。
	agentGrantTTL = 24 * time.Hour

	// TaskEventGrantExcluded 在令牌不覆盖某次写操作、改为确认时写入（payload: capabilityId、reason）。
	TaskEventGrantExcluded = "grant_excluded"
	// TaskEventGrantRevoked 在员工撤销任务的令牌时写入。
	TaskEventGrantRevoked = "grant_revoked"
)

func agentGrantQ(name string) string { return namedQ(agentGrantSQL, "agent_grant.sql", name) }

// AgentGrant 是 platform.agent_grant_token 的一行。
type AgentGrant struct {
	JTI       uuid.UUID
	UserID    uuid.UUID
	Caps      []string
	IssuedAt  time.Time
	ExpiresAt time.Time
	RevokedAt *time.Time
}

// Covers 报告令牌是否覆盖本次调用：nil（任务没有令牌，升级前创建）视为覆盖，保持原有行为。
func (g *AgentGrant) Covers(capID string, now time.Time) bool {
	return g == nil || g.exclusionReason(capID, now) == ""
}

// exclusionReason 返回不覆盖的原因：revoked / expired / out_of_scope；覆盖时为空。
func (g *AgentGrant) exclusionReason(capID string, now time.Time) string {
	switch {
	case g == nil:
		return ""
	case g.RevokedAt != nil:
		return "revoked"
	case !now.Before(g.ExpiresAt):
		return "expired"
	case !contract.AgentCapAllowed(g.Caps, capID):
		return "out_of_scope"
	}
	return ""
}

// issueAgentGrantTx 为员工指令任务签发令牌并绑定到任务（与创建任务同一事务）。message_id 记任务 ID：
// 会话消息以 (conversation_id, seq) 为键、没有 UUID，任务就是这一轮指令的服务端记录。
func (s *Service) issueAgentGrantTx(ctx context.Context, tx pgx.Tx, taskID, userID uuid.UUID, caps []string, now time.Time) (uuid.UUID, error) {
	if caps == nil {
		caps = []string{}
	}
	capsJSON, err := json.Marshal(caps)
	if err != nil {
		return uuid.Nil, fmt.Errorf("编码授权范围: %w", err)
	}
	jti := s.d.NewID()
	if _, err := tx.Exec(ctx, agentGrantQ("grant_insert"), jti, userID, taskID, string(capsJSON), now, now.Add(agentGrantTTL)); err != nil {
		return uuid.Nil, fmt.Errorf("签发授权令牌: %w", err)
	}
	if _, err := tx.Exec(ctx, agentGrantQ("grant_bind_task"), taskID, jti); err != nil {
		return uuid.Nil, fmt.Errorf("绑定授权令牌: %w", err)
	}
	return jti, nil
}

// agentGrantForTask 读取任务的令牌；任务没有令牌时返回 nil。
func (s *Service) agentGrantForTask(ctx context.Context, taskID uuid.UUID) (*AgentGrant, error) {
	var g *AgentGrant
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		g, err = agentGrantForTaskTx(ctx, tx, taskID)
		return err
	})
	return g, err
}

func agentGrantForTaskTx(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) (*AgentGrant, error) {
	var g AgentGrant
	var caps []byte
	err := tx.QueryRow(ctx, agentGrantQ("grant_for_task"), taskID).Scan(&g.JTI, &g.UserID, &caps, &g.IssuedAt, &g.ExpiresAt, &g.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取授权令牌: %w", err)
	}
	if err := json.Unmarshal(caps, &g.Caps); err != nil {
		return nil, fmt.Errorf("解析授权令牌范围: %w", err)
	}
	return &g, nil
}

// LoadAgentGrant 读取任务的令牌（供 zeokeel-call 桥在 cmd 中校验）；任务没有令牌时返回 nil。
func (s *Service) LoadAgentGrant(ctx context.Context, taskID uuid.UUID) (*AgentGrant, error) {
	return s.agentGrantForTask(ctx, taskID)
}

// agentGrantExcluded 报告员工指令任务的本次写操作是否不在令牌范围内（需改为确认），并写任务事件说明原因。
// 只看 user_directive 任务（autonomous 本来就确认）；读取失败按不覆盖处理（落在安全侧：弹卡）。
func (s *Service) agentGrantExcluded(ctx context.Context, task *Task, info AgentToolInfo) bool {
	if task == nil || task.Origin != TaskOriginUserDirective || info.Kind == contract.KindQuery {
		return false
	}
	reason := ""
	g, err := s.agentGrantForTask(ctx, task.ID)
	if err != nil {
		s.d.Logger.WarnContext(ctx, "读取授权令牌失败，本次写操作改为确认", "task", task.ID, "err", err)
		reason = "unavailable"
	} else {
		reason = g.exclusionReason(info.ID, s.d.Now())
	}
	if reason == "" {
		return false
	}
	s.agentEmitEvent(ctx, task.ID, TaskEventGrantExcluded, map[string]any{"capabilityId": info.ID, "reason": reason})
	return true
}

func (s *Service) agentGrantSpecs() []contract.CapabilitySpec {
	revoke := mutationSpec("platform.agent.grant.revoke", "撤销任务的操作授权",
		"撤销本人某个任务的操作授权（GrantToken）：之后助理在这个任务里的写操作都先弹确认卡。"+
			"任务没有授权或已撤销时返回 revoked=false。只能撤销本人的任务，他人的任务返回 not_found。",
		contract.RiskLow, false, prop("taskId", uuidType),
		outSchema(`"taskId":`+uuidType+`,"revoked":{"type":"boolean"}`, "taskId", "revoked"),
		[]string{"taskId"}, s.agentGrantRevoke,
		ex("撤销任务的操作授权", `{"taskId":"`+agentTaskExampleDone+`"}`, `{"taskId":"`+agentTaskExampleDone+`","revoked":false}`))
	uiOnly(&revoke)
	revoke.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{revoke}
}

func (s *Service) agentGrantRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		TaskID uuid.UUID `json:"taskId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.TaskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	out := map[string]any{"taskId": in.TaskID, "revoked": false}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var owner uuid.UUID
		var jti *uuid.UUID
		err := tx.QueryRow(ctx, agentGrantQ("grant_lock_task"), in.TaskID).Scan(&owner, &jti)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && owner != c.Principal.UserID) {
			return nil, notFound("任务") // 只能撤销本人的任务；不泄露他人任务是否存在
		}
		if err != nil {
			return nil, fmt.Errorf("读取任务: %w", err)
		}
		if jti != nil {
			now := s.d.Now()
			tag, err := tx.Exec(ctx, agentGrantQ("grant_revoke"), *jti, now)
			if err != nil {
				return nil, fmt.Errorf("撤销授权令牌: %w", err)
			}
			if tag.RowsAffected() > 0 {
				out["revoked"] = true
				if _, err := s.appendTaskEventTx(ctx, tx, in.TaskID, TaskEventGrantRevoked, map[string]any{"jti": *jti}, now); err != nil {
					return nil, err
				}
			}
		}
		args, _ := json.Marshal(map[string]any{"taskId": in.TaskID, "revoked": out["revoked"]})
		return &outcome{Value: out, AuditArgs: args, Summary: out}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

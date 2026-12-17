package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// "总是允许" 规则（第 21.8.5 节，ADR-264～266）。
//
// 员工在助理的写操作确认卡上选 "总是允许…" 后，本人助理此后遇到同一范围的低 / 中风险写操作直接执行。
// 判定在 Agent 调用能力之前：任务适用（autonomous、非定时任务 / 事件 / 外部 Agent）× 能力适用（应用写、Confirm=none、
// 非删除类、Risk ≤ 管理员上限）× 规则命中（本人、未撤销、未过期、范围匹配）。命中后以 user_directive 的 Principal
// 调用 registry——registry 的确认判定不变，Confirm=human / 删除 / 高风险仍然需要确认（第二道闸）。

const (
	// SettingAutoRuleEnabled 是功能总开关（默认 true）；SettingAutoRuleMaxRisk 是可自动执行的最高风险（low / medium，默认 medium）。
	SettingAutoRuleEnabled = "agent.auto_rule.enabled"
	SettingAutoRuleMaxRisk = "agent.auto_rule.max_risk"

	// TaskEventAutoRuleApplied 在按规则自动执行一次写操作后写入（ADR-266）。
	TaskEventAutoRuleApplied = "auto_rule_applied"

	autoRuleScopeObject     = "object"
	autoRuleScopeCapability = "capability"

	// agentSourceRoutine 是定时任务触发的任务的来源（第 21.13 节，C1 以此或 scheduled 标注）。
	agentSourceRoutine = "routine"

	autoRuleAuditApply   = "platform.assistant.auto_rule.apply"
	autoRuleDefaultDays  = 90
	autoRuleHitsMax      = 50
	autoRulePromptMax    = 20
	autoRuleCoversMax    = 12
	autoRuleListMax      = 200
	autoRuleLabelObjHint = "新建/修改"
)

// autoRuleDayChoices 是界面可选的有效期（天）。
var autoRuleDayChoices = []int{30, 90, 180, 365}

// autoRuleExcludedSources：含这些来源的任务永不命中规则（定时任务、平台事件、外部 Agent 委托）。
var autoRuleExcludedSources = []string{SourceScheduled, agentSourceRoutine, SourceMCPInbound, SourceInboundWebhook}

// autoRuleVerbs 是可自动执行的动词（应用写操作中不含删除、批量、导入、共享）。
var autoRuleVerbs = []contract.Verb{
	contract.VerbCreate, contract.VerbUpdate, contract.VerbAssign, contract.VerbTransition, contract.VerbAction, contract.VerbRestore,
}

// autoRulePolicy 是管理员策略。
type autoRulePolicy struct {
	Enabled bool
	MaxRisk contract.Risk
}

func defaultAutoRulePolicy() autoRulePolicy {
	return autoRulePolicy{Enabled: true, MaxRisk: contract.RiskMedium}
}

// parseAutoRulePolicy 解析设置值；缺省或无法解析时取默认值，上限最多 medium。
func parseAutoRulePolicy(enabledRaw, maxRiskRaw []byte) autoRulePolicy {
	pol := defaultAutoRulePolicy()
	if len(enabledRaw) > 0 {
		var b bool
		if json.Unmarshal(enabledRaw, &b) == nil {
			pol.Enabled = b
		}
	}
	if len(maxRiskRaw) > 0 {
		var s string
		if json.Unmarshal(maxRiskRaw, &s) == nil && s == "low" {
			pol.MaxRisk = contract.RiskLow
		}
	}
	return pol
}

// autoRule 是 platform.agent_auto_rule 的一行（判定所需字段）。
type autoRule struct {
	ID           uuid.UUID
	Scope        string
	App          string
	Object       string
	CapabilityID string
	Label        string
	ExpiresAt    *time.Time
	RevokedAt    *time.Time
}

func (r autoRule) active(now time.Time) bool {
	return r.RevokedAt == nil && (r.ExpiresAt == nil || r.ExpiresAt.After(now))
}

func (r autoRule) covers(info AgentToolInfo) bool {
	if r.App == "" || r.App != info.App {
		return false
	}
	switch r.Scope {
	case autoRuleScopeCapability:
		return r.CapabilityID == info.ID
	case autoRuleScopeObject:
		return r.Object != "" && r.Object == agentCapObject(info)
	}
	return false
}

// agentCapObject 返回应用能力的对象名（能力 ID 第二段：<app>.<object>.<verb…>）；平台能力或无法判断时为空。
func agentCapObject(info AgentToolInfo) string {
	if info.App == "" || !strings.HasPrefix(info.ID, info.App+".") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(info.ID, info.App+"."), ".")
	if len(parts) < 2 || parts[0] == "" {
		return ""
	}
	return parts[0]
}

// agentAutoRuleTaskApplies 报告任务是否适用 "总是允许" 规则：只有 autonomous（推断、读过外部内容）适用；
// 员工指令本来就直接执行；定时任务、平台事件、外部 Agent 委托永不适用。
func agentAutoRuleTaskApplies(task *Task) bool {
	if task == nil || task.Origin != TaskOriginAutonomous || len(task.Source) == 0 {
		return false
	}
	for _, src := range task.Source {
		if slices.Contains(autoRuleExcludedSources, src) {
			return false
		}
	}
	return true
}

// agentAutoRuleCapEligible 报告能力是否可以设 / 命中 "总是允许"，不可时给出原因键：
// disabled（管理员关闭）、query（读操作不需要）、platform（平台能力）、confirm（Confirm≠none）、verb（删除 / 批量 / 导入 / 共享 / 审批等）、risk（高于上限）。
func agentAutoRuleCapEligible(info AgentToolInfo, pol autoRulePolicy) (bool, string) {
	switch {
	case !pol.Enabled:
		return false, "disabled"
	case info.Kind == contract.KindQuery:
		return false, "query"
	case info.App == "" || strings.HasPrefix(info.ID, "platform."):
		return false, "platform"
	case info.Confirm != contract.ConfirmNone:
		return false, "confirm"
	case !slices.Contains(autoRuleVerbs, info.Verb):
		return false, "verb"
	case info.Risk < contract.RiskLow || info.Risk > min(pol.MaxRisk, contract.RiskMedium):
		return false, "risk"
	}
	return true, ""
}

// agentAutoRuleMatch 返回命中的规则（无则 nil）：任务适用 × 能力适用 × 规则生效且范围匹配。
func agentAutoRuleMatch(task *Task, info AgentToolInfo, pol autoRulePolicy, rules []autoRule, now time.Time) *autoRule {
	if !agentAutoRuleTaskApplies(task) {
		return nil
	}
	if ok, _ := agentAutoRuleCapEligible(info, pol); !ok {
		return nil
	}
	for i := range rules {
		if rules[i].active(now) && rules[i].covers(info) {
			r := rules[i]
			return &r
		}
	}
	return nil
}

// autoRuleScopeOption 是确认卡上可选的规则范围。
type autoRuleScopeOption struct {
	Scope  string   `json:"scope"`
	Label  string   `json:"label"`
	Covers []string `json:"covers"`
}

// agentAutoRuleScopes 计算可选范围：这类操作（应用 × 对象上可自动执行的全部写操作）与仅这一个操作。
func agentAutoRuleScopes(appName string, info AgentToolInfo, callable []AgentToolInfo, pol autoRulePolicy) []autoRuleScopeOption {
	if appName == "" {
		appName = info.App
	}
	out := []autoRuleScopeOption{}
	if obj := agentCapObject(info); obj != "" {
		var titles []string
		objName := ""
		for _, c := range callable {
			if c.App != info.App || agentCapObject(c) != obj {
				continue
			}
			if ok, _ := agentAutoRuleCapEligible(c, pol); !ok {
				continue
			}
			title := strings.TrimSpace(c.Title)
			if title == "" || slices.Contains(titles, title) {
				continue
			}
			titles = append(titles, title)
			if objName == "" {
				switch {
				case c.Verb == contract.VerbCreate && strings.HasPrefix(title, "新建"):
					objName = strings.TrimPrefix(title, "新建")
				case c.Verb == contract.VerbUpdate && strings.HasPrefix(title, "修改"):
					objName = strings.TrimPrefix(title, "修改")
				}
			}
		}
		if len(titles) > autoRuleCoversMax {
			titles = titles[:autoRuleCoversMax]
		}
		label := appName + " · " + autoRuleLabelObjHint + objName
		if objName == "" {
			label = appName + " · " + agentGuessObjectName(info, callable, obj) + "：" + strings.Join(titles, "、")
		}
		if len(titles) > 1 {
			out = append(out, autoRuleScopeOption{Scope: autoRuleScopeObject, Label: label, Covers: titles})
		}
	}
	title := strings.TrimSpace(info.Title)
	if title == "" {
		title = info.ID
	}
	out = append(out, autoRuleScopeOption{Scope: autoRuleScopeCapability, Label: appName + " · " + title, Covers: []string{title}})
	return out
}

// agentGuessObjectName 从同对象的查询类能力标题（"查询客户" / "读取客户"）推出对象显示名；推不出时用对象键。
func agentGuessObjectName(info AgentToolInfo, callable []AgentToolInfo, obj string) string {
	for _, c := range callable {
		if c.App != info.App || agentCapObject(c) != obj {
			continue
		}
		for _, p := range []string{"查询", "读取", "统计"} {
			if (c.Verb == contract.VerbQuery || c.Verb == contract.VerbGet || c.Verb == contract.VerbAggregate) && strings.HasPrefix(c.Title, p) {
				if n := strings.TrimPrefix(c.Title, p); n != "" {
					return n
				}
			}
		}
	}
	for _, c := range callable {
		if c.App == info.App && agentCapObject(c) == obj {
			for _, p := range []string{"新建", "修改", "删除"} {
				if strings.HasPrefix(c.Title, p) && len(c.Title) > len(p) {
					return strings.TrimPrefix(c.Title, p)
				}
			}
		}
	}
	return obj
}

// agentAutoRulePrompt 生成系统提示中的规则段（ADR-266）；没有生效规则时为空。
func agentAutoRulePrompt(labels []string) string {
	if len(labels) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n【员工设置的总是允许】\n")
	b.WriteString("员工已允许以下操作直接执行，执行时不会再请员工确认：\n")
	for i, l := range labels {
		if i >= autoRulePromptMax {
			break
		}
		b.WriteString("- " + l + "\n")
	}
	b.WriteString("其他写操作仍会请员工确认；删除和高风险操作永远需要员工确认。不要因为有规则就做员工没有要求的事。\n")
	return b.String()
}

//
// ---- 存储 ----
//

//go:embed agent_auto_rule.sql
var autoRuleSQLText string

var autoRuleSQL = parseNamedSQL(autoRuleSQLText)

func autoRuleQ(name string) string { return namedQ(autoRuleSQL, "agent_auto_rule.sql", name) }

// autoRulePolicyTx 读取管理员策略。
func autoRulePolicyTx(ctx context.Context, tx pgx.Tx) (autoRulePolicy, error) {
	get := func(key string) ([]byte, error) {
		raw, err := store.GetSetting(ctx, tx, key)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		return raw, err
	}
	en, err := get(SettingAutoRuleEnabled)
	if err != nil {
		return autoRulePolicy{}, fmt.Errorf("读取自动执行规则开关: %w", err)
	}
	mr, err := get(SettingAutoRuleMaxRisk)
	if err != nil {
		return autoRulePolicy{}, fmt.Errorf("读取自动执行风险上限: %w", err)
	}
	return parseAutoRulePolicy(en, mr), nil
}

func activeAutoRulesTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, now time.Time) ([]autoRule, error) {
	rows, err := tx.Query(ctx, autoRuleQ("auto_rule_active"), userID, now)
	if err != nil {
		return nil, fmt.Errorf("读取自动执行规则: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (autoRule, error) {
		var a autoRule
		err := r.Scan(&a.ID, &a.Scope, &a.App, &a.Object, &a.CapabilityID, &a.Label, &a.ExpiresAt)
		return a, err
	})
}

// agentAutoRuleFor 返回本次能力调用命中的规则；读取失败按未命中处理（落在安全侧：弹卡）。
func (s *Service) agentAutoRuleFor(ctx context.Context, task *Task, info AgentToolInfo) *autoRule {
	if !agentAutoRuleTaskApplies(task) {
		return nil
	}
	// 默认策略是最宽的（开启、上限 medium）：这里不合格的能力在任何策略下都不会命中，免去读库
	if ok, _ := agentAutoRuleCapEligible(info, defaultAutoRulePolicy()); !ok {
		return nil
	}
	var hit *autoRule
	now := s.d.Now()
	_ = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		pol, err := autoRulePolicyTx(ctx, tx)
		if err != nil {
			return err
		}
		if ok, _ := agentAutoRuleCapEligible(info, pol); !ok {
			return nil
		}
		rules, err := activeAutoRulesTx(ctx, tx, task.UserID, now)
		if err != nil {
			return err
		}
		hit = agentAutoRuleMatch(task, info, pol, rules, now)
		return nil
	})
	return hit
}

// recordAutoRuleHit 记录一次按规则自动执行：命中次数、命中记录、审计（同一事务），再写任务事件。
func (s *Service) recordAutoRuleHit(ctx context.Context, task *Task, rule autoRule, info AgentToolInfo, callID string) {
	now := s.d.Now()
	title := strings.TrimSpace(info.Title)
	if title == "" {
		title = info.ID
	}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, autoRuleQ("auto_rule_touch"), rule.ID, now); err != nil {
			return fmt.Errorf("更新规则命中: %w", err)
		}
		var conv *uuid.UUID
		if task.ConversationID != uuid.Nil {
			c := task.ConversationID
			conv = &c
		}
		if _, err := tx.Exec(ctx, autoRuleQ("auto_rule_hit_insert"), s.d.NewID(), rule.ID, task.UserID, task.ID, conv, info.ID, title, now); err != nil {
			return fmt.Errorf("写规则命中记录: %w", err)
		}
		args, _ := json.Marshal(map[string]any{"ruleId": rule.ID, "capabilityId": info.ID, "taskId": task.ID})
		sum, _ := json.Marshal(map[string]any{"ruleId": rule.ID, "label": rule.Label, "title": title})
		uid := task.UserID
		clientID := "agent:" + task.ID.String()
		channel := string(contract.ChannelAgent)
		zero := 0
		if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
			ID: s.d.NewID(), At: now, UserID: &uid, ClientID: &clientID, Channel: &channel,
			CapabilityID: autoRuleAuditApply, Outcome: auditOK, Args: args, ResultSummary: sum, DurationMS: &zero,
		}); err != nil {
			return fmt.Errorf("写规则命中审计: %w", err)
		}
		return nil
	})
	if err != nil {
		// 能力已执行成功：命中记录失败不影响任务，只记日志
		s.d.Logger.WarnContext(ctx, "记录自动执行规则命中失败", "rule", rule.ID, "task", task.ID, "err", err)
	}
	s.agentEmitEvent(ctx, task.ID, TaskEventAutoRuleApplied, map[string]any{
		"ruleId": rule.ID, "label": rule.Label, "capabilityId": info.ID, "title": title, "callId": callID,
	})
}

// agentAutoRulePromptFor 返回系统提示的规则段（任务适用且有生效规则时）。
func (s *Service) agentAutoRulePromptFor(ctx context.Context, task *Task) string {
	if !agentAutoRuleTaskApplies(task) {
		return ""
	}
	var labels []string
	now := s.d.Now()
	_ = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		pol, err := autoRulePolicyTx(ctx, tx)
		if err != nil || !pol.Enabled {
			return err
		}
		rules, err := activeAutoRulesTx(ctx, tx, task.UserID, now)
		if err != nil {
			return err
		}
		for _, r := range rules {
			labels = append(labels, r.Label)
		}
		return nil
	})
	return agentAutoRulePrompt(labels)
}

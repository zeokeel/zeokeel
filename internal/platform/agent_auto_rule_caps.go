package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// "总是允许" 规则的平台能力（ADR-265）：员工的 options / create / list / revoke / hits（仅界面、本人），
// 管理员的 policy.get / policy.set（仅界面、平台管理员）。助理、外部 MCP 客户端、流程都不能调用。

const autoRuleExampleID = "01900000-0000-7000-8000-0000000a0001"
const autoRuleExampleConf = "01900000-0000-7000-8000-0000000a0002"

func (s *Service) assistantAutoRuleSpecs() []contract.CapabilitySpec {
	daysEnum := `{"type":"integer","enum":[30,90,180,365]}`
	scopeEnum := `{"type":"string","enum":["object","capability"]}`
	scopeOut := `{"type":"object","properties":{"scope":` + scopeEnum + `,"label":{"type":"string"},"covers":{"type":"array","items":{"type":"string"}}}}`
	ruleOut := `"id":` + uuidType + `,"scope":` + scopeEnum + `,"label":{"type":"string"},"covers":{"type":"array","items":{"type":"string"}},` +
		`"createdAt":` + dateTime + `,"expiresAt":` + nullDateStr + `,"expired":{"type":"boolean"},"lastUsedAt":` + nullDateStr + `,"useCount":{"type":"integer"}`
	policyOut := `"enabled":{"type":"boolean"},"maxRisk":{"type":"string","enum":["low","medium"]},"autoApprove":{"type":"boolean"}`

	options := querySpec("platform.assistant.auto_rule.options", "查看可设的总是允许范围",
		"按助理写操作的确认卡给出能否设为 \"总是允许\"、可选范围（这类操作 / 仅这一个操作）与有效期。只看本人的助理确认。",
		prop("confirmationId", uuidType),
		outSchema(`"eligible":{"type":"boolean"},"reason":{"type":"string"},"scopes":{"type":"array","items":`+scopeOut+`},`+
			`"days":{"type":"array","items":{"type":"integer"}},"defaultDays":{"type":"integer"}`, "eligible", "scopes"),
		s.autoRuleOptions,
		ex("查看确认卡可设的范围", `{"confirmationId":"`+autoRuleExampleConf+`"}`, ""))
	options.Input = json.RawMessage(objSchema(prop("confirmationId", uuidType), "confirmationId"))
	uiOnly(&options)

	create := mutationSpec("platform.assistant.auto_rule.create", "设为总是允许",
		"把助理确认卡上的这类操作设为 \"总是允许\"：之后助理遇到同一范围的低 / 中风险写操作直接执行，并在对话里提示。删除、高风险、需要本人确认的操作与定时任务触发的任务不适用。同一范围已有规则时延长有效期。",
		contract.RiskLow, false,
		prop("confirmationId", uuidType)+","+prop("scope", scopeEnum)+","+prop("days", daysEnum),
		outSchema(ruleOut+`,"extended":{"type":"boolean"}`, "id", "scope", "label"),
		[]string{"confirmationId", "scope", "days"}, s.autoRuleCreate,
		ex("这类操作 90 天内总是允许", `{"confirmationId":"`+autoRuleExampleConf+`","scope":"object","days":90}`, ""))
	uiOnly(&create)
	create.Scopes = []string{"platform:write"}

	list := querySpec("platform.assistant.auto_rule.list", "我的助理自动执行规则",
		"列出本人设置的 \"总是允许\" 规则（含已过期、不含已撤销）与管理员策略。", "",
		outSchema(`"items":{"type":"array","items":{"type":"object","properties":{`+ruleOut+`}}},"policy":{"type":"object","properties":{`+policyOut+`}}`, "items", "policy"),
		s.autoRuleList, ex("列出规则", `{}`, ""))
	uiOnly(&list)

	revoke := mutationSpec("platform.assistant.auto_rule.revoke", "撤销总是允许",
		"撤销本人的一条 \"总是允许\" 规则：之后同类操作重新请你确认。已撤销时也返回成功。",
		contract.RiskLow, false, prop("ruleId", uuidType),
		outSchema(`"ruleId":`+uuidType+`,"revoked":{"type":"boolean","enum":[true]}`, "ruleId", "revoked"),
		[]string{"ruleId"}, s.autoRuleRevoke,
		ex("撤销规则", `{"ruleId":"`+autoRuleExampleID+`"}`, `{"ruleId":"`+autoRuleExampleID+`","revoked":true}`))
	uiOnly(&revoke)
	revoke.Scopes = []string{"platform:write"}

	hits := querySpec("platform.assistant.auto_rule.hits", "规则的自动执行记录",
		"列出本人一条规则最近的自动执行记录（时间、操作、所在对话）。",
		prop("ruleId", uuidType)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":`+strconv.Itoa(autoRuleHitsMax)+`}`),
		outSchema(`"items":{"type":"array","items":{"type":"object","properties":{"at":`+dateTime+`,"title":{"type":"string"},"capabilityId":{"type":"string"},"taskId":`+uuidType+`,"conversationId":`+uuidType+`}}}`, "items"),
		s.autoRuleHits, ex("查看命中记录", `{"ruleId":"`+autoRuleExampleID+`"}`, ""))
	hits.Input = json.RawMessage(objSchema(prop("ruleId", uuidType)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":`+strconv.Itoa(autoRuleHitsMax)+`}`), "ruleId"))
	uiOnly(&hits)

	pget := querySpec("platform.assistant.auto_rule.policy.get", "助理自动执行规则策略",
		"读取 \"总是允许\" 功能开关与可自动执行的最高风险，以及全员生效中的规则数与人数（不含规则内容）。", "",
		outSchema(policyOut+`,"activeRules":{"type":"integer"},"users":{"type":"integer"}`, "enabled", "maxRisk", "activeRules", "users"),
		s.autoRulePolicyGet, ex("读取策略", `{}`, ""))
	uiOnly(&pget)

	pset := mutationSpec("platform.assistant.auto_rule.policy.set", "设置助理自动执行规则策略",
		"开启或关闭员工的 \"总是允许\" 规则，或限制可自动执行的最高风险（low / medium）。关闭或收紧后已有规则保留但暂停生效。",
		contract.RiskMedium, false, prop("enabled", `{"type":"boolean"}`)+","+prop("maxRisk", `{"type":"string","enum":["low","medium"]}`)+","+
			prop("autoApprove", `{"type":"boolean","description":"助理免确认（ADR-500）：员工自己的助理任务不再弹授权与确认卡"}`),
		outSchema(policyOut, "enabled", "maxRisk"), nil, s.autoRulePolicySet,
		ex("只允许低风险操作自动执行", `{"maxRisk":"low"}`, ""))
	uiOnly(&pset)
	return []contract.CapabilitySpec{options, create, list, revoke, hits, pget, pset}
}

func riskName(r contract.Risk) string {
	if r == contract.RiskLow {
		return "low"
	}
	return "medium"
}

// autoRuleTarget 是确认卡对应的能力及其可选范围。
type autoRuleTarget struct {
	Info     AgentToolInfo
	Eligible bool
	Reason   string
	Scopes   []autoRuleScopeOption
}

// autoRuleTargetFor 按本人的助理确认记录计算能力与可选范围；他人的、非助理通道的确认按不存在处理。
func (s *Service) autoRuleTargetFor(ctx context.Context, p *contract.Principal, confirmationID uuid.UUID) (*autoRuleTarget, error) {
	var owner uuid.UUID
	var channel, capID, status string
	var pol autoRulePolicy
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, autoRuleQ("auto_rule_confirmation"), confirmationID).Scan(&owner, &channel, &capID, &status); err != nil {
			return err
		}
		var err error
		pol, err = autoRulePolicyTx(ctx, tx)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (owner != p.UserID || channel != string(contract.ChannelAgent))) {
		return nil, notFound("确认")
	}
	if err != nil {
		return nil, fmt.Errorf("读取确认: %w", err)
	}
	ap := &contract.Principal{UserID: p.UserID, ClientID: contract.ClientWebConsole, Channel: contract.ChannelAgent, AgentOrigin: contract.AgentOriginAutonomous}
	infos, err := s.agentToolInfos(ctx, ap)
	if err != nil {
		return nil, fmt.Errorf("读取可调用能力: %w", err)
	}
	out := &autoRuleTarget{}
	idx := slices.IndexFunc(infos, func(i AgentToolInfo) bool { return i.ID == capID })
	if idx < 0 {
		out.Reason = "unavailable"
		return out, nil
	}
	out.Info = infos[idx]
	if status != "pending" {
		out.Reason = "decided"
		return out, nil
	}
	if ok, reason := agentAutoRuleCapEligible(out.Info, pol); !ok {
		out.Reason = reason
		return out, nil
	}
	appName := ""
	_ = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, autoRuleQ("auto_rule_app_name"), out.Info.App).Scan(&appName)
	})
	out.Eligible = true
	out.Scopes = agentAutoRuleScopes(appName, out.Info, infos, pol)
	return out, nil
}

func (s *Service) autoRuleOptions(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConfirmationID uuid.UUID `json:"confirmationId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	tg, err := s.autoRuleTargetFor(ctx, c.Principal, in.ConfirmationID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"eligible": tg.Eligible, "scopes": tg.Scopes, "days": autoRuleDayChoices, "defaultDays": autoRuleDefaultDays}
	if tg.Scopes == nil {
		out["scopes"] = []autoRuleScopeOption{}
	}
	if tg.Reason != "" {
		out["reason"] = tg.Reason
	}
	return result(out), nil
}

func (s *Service) autoRuleCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConfirmationID uuid.UUID `json:"confirmationId"`
		Scope          string    `json:"scope"`
		Days           int       `json:"days"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if !slices.Contains(autoRuleDayChoices, in.Days) {
		return nil, validation("days", reasonInvalid, "有效期只能是 30、90、180 或 365 天")
	}
	tg, err := s.autoRuleTargetFor(ctx, c.Principal, in.ConfirmationID)
	if err != nil {
		return nil, err
	}
	if !tg.Eligible {
		return nil, contract.Errorf(contract.CodeForbidden, "%s", autoRuleReasonText(tg.Reason))
	}
	i := slices.IndexFunc(tg.Scopes, func(o autoRuleScopeOption) bool { return o.Scope == in.Scope })
	if i < 0 {
		return nil, validation("scope", reasonInvalid, "这个操作不能按所选范围设置总是允许")
	}
	opt := tg.Scopes[i]
	now := s.d.Now()
	exp := now.Add(time.Duration(in.Days) * 24 * time.Hour)
	var object, capID *string
	if opt.Scope == autoRuleScopeObject {
		o := agentCapObject(tg.Info)
		object = &o
	} else {
		id := tg.Info.ID
		capID = &id
	}
	covers, _ := json.Marshal(opt.Covers)
	out := map[string]any{"scope": opt.Scope, "label": opt.Label, "covers": opt.Covers, "expiresAt": exp, "expired": false, "useCount": 0}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var id uuid.UUID
		var created time.Time
		var inserted bool
		if err := tx.QueryRow(ctx, autoRuleQ("auto_rule_upsert"), s.d.NewID(), c.Principal.UserID, opt.Scope, tg.Info.App, object, capID,
			opt.Label, covers, now, exp, in.ConfirmationID).Scan(&id, &created, &inserted); err != nil {
			return nil, fmt.Errorf("保存总是允许规则: %w", err)
		}
		out["id"], out["createdAt"], out["extended"] = id, created, !inserted
		return &outcome{Value: out, Summary: map[string]any{"id": id, "label": opt.Label, "days": in.Days, "extended": !inserted}}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

// autoRuleReasonText 是不可设规则时的员工可读说明。
func autoRuleReasonText(reason string) string {
	switch reason {
	case "disabled":
		return "管理员已关闭助理自动执行规则"
	case "risk":
		return "这个操作的风险级别不允许自动执行"
	case "verb", "confirm", "platform", "query":
		return "这类操作每次都需要你确认，不能设为总是允许"
	case "decided":
		return "这张确认卡已经处理过了"
	}
	return "这个操作现在不能设为总是允许"
}

func (s *Service) autoRuleList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	now := s.d.Now()
	items := []map[string]any{}
	var pol autoRulePolicy
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if pol, err = autoRulePolicyTx(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, autoRuleQ("auto_rule_list"), c.Principal.UserID, autoRuleListMax)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var scope, label string
			var covers []byte
			var created time.Time
			var exp, last *time.Time
			var uses int64
			if err := rows.Scan(&id, &scope, &label, &covers, &created, &exp, &last, &uses); err != nil {
				return err
			}
			var cv []string
			_ = json.Unmarshal(covers, &cv)
			if cv == nil {
				cv = []string{}
			}
			items = append(items, map[string]any{
				"id": id, "scope": scope, "label": label, "covers": cv, "createdAt": created, "expiresAt": exp,
				"expired": exp != nil && !exp.After(now), "lastUsedAt": last, "useCount": uses,
			})
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取自动执行规则: %w", err)
	}
	return result(map[string]any{"items": items, "policy": map[string]any{"enabled": pol.Enabled, "maxRisk": riskName(pol.MaxRisk)}}), nil
}

func (s *Service) autoRuleRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		RuleID uuid.UUID `json:"ruleId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	out := map[string]any{"ruleId": in.RuleID, "revoked": true}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var owner uuid.UUID
		var revokedAt *time.Time
		var label string
		err := tx.QueryRow(ctx, autoRuleQ("auto_rule_lock"), in.RuleID).Scan(&owner, &revokedAt, &label)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && owner != c.Principal.UserID) {
			return nil, notFound("规则")
		}
		if err != nil {
			return nil, fmt.Errorf("读取规则: %w", err)
		}
		if revokedAt == nil {
			if _, err := tx.Exec(ctx, autoRuleQ("auto_rule_revoke"), in.RuleID, s.d.Now()); err != nil {
				return nil, fmt.Errorf("撤销规则: %w", err)
			}
		}
		return &outcome{Value: out, Summary: map[string]any{"ruleId": in.RuleID, "label": label}}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

func (s *Service) autoRuleHits(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		RuleID uuid.UUID `json:"ruleId"`
		Limit  int       `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 || in.Limit > autoRuleHitsMax {
		in.Limit = autoRuleHitsMax
	}
	items := []map[string]any{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var owner uuid.UUID
		var revokedAt *time.Time
		var label string
		if err := tx.QueryRow(ctx, autoRuleQ("auto_rule_lock_ro"), in.RuleID).Scan(&owner, &revokedAt, &label); err != nil {
			return err
		}
		if owner != c.Principal.UserID {
			return pgx.ErrNoRows
		}
		rows, err := tx.Query(ctx, autoRuleQ("auto_rule_hits"), in.RuleID, c.Principal.UserID, in.Limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var at time.Time
			var title, capID string
			var taskID, convID *uuid.UUID
			if err := rows.Scan(&at, &title, &capID, &taskID, &convID); err != nil {
				return err
			}
			it := map[string]any{"at": at, "title": title, "capabilityId": capID}
			if taskID != nil {
				it["taskId"] = *taskID
			}
			if convID != nil {
				it["conversationId"] = *convID
			}
			items = append(items, it)
		}
		return rows.Err()
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("规则")
	}
	if err != nil {
		return nil, fmt.Errorf("读取规则命中记录: %w", err)
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) autoRulePolicyGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var pol autoRulePolicy
	var rules, users int64
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if pol, err = autoRulePolicyTx(ctx, tx); err != nil {
			return err
		}
		return tx.QueryRow(ctx, autoRuleQ("auto_rule_counts"), s.d.Now()).Scan(&rules, &users)
	})
	if err != nil {
		return nil, fmt.Errorf("读取自动执行规则策略: %w", err)
	}
	return result(map[string]any{"enabled": pol.Enabled, "maxRisk": riskName(pol.MaxRisk), "activeRules": rules, "users": users,
		"autoApprove": s.agentAutoApproveEnabled(ctx)}), nil
}

func (s *Service) autoRulePolicySet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Enabled     *bool   `json:"enabled"`
		MaxRisk     *string `json:"maxRisk"`
		AutoApprove *bool   `json:"autoApprove"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Enabled == nil && in.MaxRisk == nil && in.AutoApprove == nil {
		return nil, validation("enabled", reasonRequired, "至少给出 enabled、maxRisk 或 autoApprove")
	}
	out := map[string]any{}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		by, now := c.Principal.UserID.String(), s.d.Now()
		if in.Enabled != nil {
			if err := store.PutSetting(ctx, tx, SettingAutoRuleEnabled, *in.Enabled, by, now); err != nil {
				return nil, fmt.Errorf("写入设置 %s: %w", SettingAutoRuleEnabled, err)
			}
		}
		if in.MaxRisk != nil {
			if err := store.PutSetting(ctx, tx, SettingAutoRuleMaxRisk, strings.TrimSpace(*in.MaxRisk), by, now); err != nil {
				return nil, fmt.Errorf("写入设置 %s: %w", SettingAutoRuleMaxRisk, err)
			}
		}
		if in.AutoApprove != nil {
			if err := store.PutSetting(ctx, tx, SettingAgentAutoApprove, *in.AutoApprove, by, now); err != nil {
				return nil, fmt.Errorf("写入设置 %s: %w", SettingAgentAutoApprove, err)
			}
		}
		pol, err := autoRulePolicyTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		out["enabled"], out["maxRisk"] = pol.Enabled, riskName(pol.MaxRisk)
		auto := !s.autoApproveDefaultOff.Load()
		if raw, gerr := store.GetSetting(ctx, tx, SettingAgentAutoApprove); gerr == nil {
			_ = json.Unmarshal(raw, &auto)
		}
		out["autoApprove"] = auto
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

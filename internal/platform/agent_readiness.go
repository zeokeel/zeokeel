package platform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// AI 助理就绪清单 platform.agent.readiness（第 20.6.6 节，ADR-209；仅界面，platform_admin）。
// 服务端只返回状态与事实（模型名、缺价目的模型、原因原文），说明文案由界面按 key 业务化。

// 就绪项状态。
const (
	readyOK   = "ok"   // 已就绪
	readyTodo = "todo" // 需要处理
	readyWarn = "warn" // 有问题但不阻塞
	readyOff  = "off"  // 可选能力未开启
	readyInfo = "info" // 信息项
)

// readinessUsageWindow 是「近期用过的模型」的回看窗口（缺价目检查）。
const readinessUsageWindow = 30 * 24 * time.Hour

type readinessItem struct {
	Key      string         `json:"key"`
	Status   string         `json:"status"`
	Blocking bool           `json:"blocking"`
	Facts    map[string]any `json:"facts"`
}

func (s *Service) agentReadinessSpecs() []contract.CapabilitySpec {
	item := outSchema(prop("key", `{"type":"string"}`)+","+
		prop("status", `{"type":"string","enum":["ok","todo","warn","off","info"]}`)+","+
		prop("blocking", `{"type":"boolean"}`)+","+prop("facts", `{"type":"object","additionalProperties":true}`),
		"key", "status", "blocking", "facts")
	sp := querySpec("platform.agent.readiness", "AI 助理就绪清单",
		"返回员工开始使用 AI 助理前的各项准备状态（助理开关、AI 模型、模型价目、计费模式、预算、运行环境、浏览器插件、Skill、MCP 授权、暂停名单）："+
			"每项 {key, status, blocking, facts}，ready 表示没有阻塞项。只读，不含密钥。仅平台管理员。",
		"", outSchema(prop("ready", `{"type":"boolean"}`)+","+prop("billingMode", `{"type":"string","enum":["metering","enforcing"]}`)+","+
			prop("items", `{"type":"array","items":`+item+`}`), "ready", "billingMode", "items"),
		s.agentReadiness, ex("查看就绪清单", `{}`, ""))
	sp.Expose = contract.Exposure{UI: true}
	sp.Tier = contract.TierHidden
	return []contract.CapabilitySpec{sp}
}

func (s *Service) agentReadiness(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if c.Principal == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	if err := s.requirePlatformAdmin(ctx, c.Principal.UserID, "仅平台管理员可查看 AI 助理就绪清单"); err != nil {
		return nil, err
	}
	now := s.d.Now()
	var items []readinessItem
	push := func(key, status string, blocking bool, facts map[string]any) {
		if facts == nil {
			facts = map[string]any{}
		}
		items = append(items, readinessItem{Key: key, Status: status, Blocking: blocking, Facts: facts})
	}

	// 1. 个人助理总开关（配置 assistant.enabled，运维修改）
	if s.AssistantDisabled() {
		push("assistant_enabled", readyTodo, true, map[string]any{"setting": "assistant.enabled"})
	} else {
		push("assistant_enabled", readyOK, false, nil)
	}

	// 2. AI 模型是否已配置
	configured := false
	switch {
	case s.d.AssistantState != nil:
		st, err := s.d.AssistantState(ctx)
		if err != nil {
			return nil, err
		}
		configured = st.Configured
	case s.d.AssistantConfigured != nil:
		ok, err := s.d.AssistantConfigured(ctx)
		if err != nil {
			return nil, err
		}
		configured = ok
	}

	enforcing := false
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		model, err := readinessSettingString(ctx, tx, settingAssistantModel)
		if err != nil {
			return err
		}
		modelFacts := map[string]any{}
		if model != "" {
			modelFacts["model"] = model
		}
		if configured {
			push("model", readyOK, false, modelFacts)
		} else {
			push("model", readyTodo, true, modelFacts)
		}

		enforcing, err = readinessSettingBool(ctx, tx, SettingBillingEnforce)
		if err != nil {
			return err
		}

		// 3. 价目：当前模型 + 近 30 天用过的模型都要有当前生效价目
		models, err := readinessModels(ctx, tx, model, now)
		if err != nil {
			return err
		}
		// 被用途指定的其他模型也要有价目（多模型，ADR-280）
		routed, err := aiModelsInUseTx(ctx, tx, "")
		if err != nil {
			return err
		}
		models = append(models, routed...)
		slices.Sort(models)
		models = slices.Compact(models)
		missing, err := readinessMissingPrices(ctx, tx, models, now)
		if err != nil {
			return err
		}
		priceFacts := map[string]any{"models": models, "missingModels": missing}
		switch {
		case len(models) == 0:
			push("price", readyInfo, false, priceFacts)
		case len(missing) == 0:
			push("price", readyOK, false, priceFacts)
		case enforcing:
			push("price", readyTodo, true, priceFacts)
		default:
			push("price", readyWarn, false, priceFacts)
		}

		// 4. 计费模式（默认只计量不拦截，ADR-196）
		push("billing", readyInfo, false, map[string]any{"enabled": enforcing, "setting": SettingBillingEnforce})

		// 5. 预算：计费开启时当期组织账户须有可用额度
		period := s.billingPeriodOf(now)
		budgetFacts := map[string]any{"period": period.Format("2006-01")}
		available, found, err := readinessOrgAvailable(ctx, tx, s, period)
		if err != nil {
			return err
		}
		if found {
			budgetFacts["orgAvailable"] = json.Number(formatBillingAmount(available))
		}
		switch {
		case !enforcing:
			push("budget", readyInfo, false, budgetFacts)
		case found && available > 0:
			push("budget", readyOK, false, budgetFacts)
		default:
			push("budget", readyTodo, true, budgetFacts)
		}

		// 6. 运行环境（沙箱）：可选
		switch ok, reason := s.RuntimeAvailable(); {
		case ok:
			push("runtime", readyOK, false, nil)
		case s.runtimeEngine() == nil:
			push("runtime", readyOff, false, nil)
		default:
			push("runtime", readyWarn, false, map[string]any{"reason": reason})
		}

		// 7. 浏览器插件：可选
		if s.d.Browser != nil {
			push("browser", readyOK, false, nil)
		} else {
			push("browser", readyOff, false, nil)
		}

		// 8. Skill、MCP 授权、暂停名单：信息项
		var skills, grants int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.skill WHERE enabled AND deleted_at IS NULL AND scope_level <> 'personal'`).Scan(&skills); err != nil {
			return err
		}
		push("skills", readyInfo, false, map[string]any{"enabled": skills})
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.mcp_grant`).Scan(&grants); err != nil {
			return err
		}
		push("mcp", readyInfo, false, map[string]any{"grants": grants})
		suspended, err := loadAssistantSuspensions(ctx, tx)
		if err != nil {
			return err
		}
		push("suspended", readyInfo, false, map[string]any{"count": len(suspended)})
		return nil
	})
	if err != nil {
		return nil, err
	}

	ready := !slices.ContainsFunc(items, func(i readinessItem) bool { return i.Blocking })
	mode := "metering"
	if enforcing {
		mode = "enforcing"
	}
	text := "AI 助理已就绪"
	if !ready {
		text = "AI 助理还有未完成的准备项"
	}
	return &contract.Result{Value: map[string]any{"ready": ready, "billingMode": mode, "items": items}, Text: text}, nil
}

// readinessSettingString 读取字符串设置；未设置返回空串。
func readinessSettingString(ctx context.Context, tx pgx.Tx, key string) (string, error) {
	raw, err := store.GetSetting(ctx, tx, key)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var v string
	if json.Unmarshal(raw, &v) != nil {
		return "", nil
	}
	return strings.TrimSpace(v), nil
}

// readinessSettingBool 读取布尔设置；未设置或不是布尔值视为 false。
func readinessSettingBool(ctx context.Context, tx pgx.Tx, key string) (bool, error) {
	raw, err := store.GetSetting(ctx, tx, key)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var v bool
	if json.Unmarshal(raw, &v) != nil {
		return false, nil
	}
	return v, nil
}

// readinessModels 返回需要价目的模型：当前配置的模型与近 30 天出现在用量中的模型（去重、排序）。
func readinessModels(ctx context.Context, tx pgx.Tx, current string, now time.Time) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT model_id FROM platform.usage_record WHERE at >= $1 AND at < $2`,
		now.Add(-readinessUsageWindow), now.Add(time.Second))
	if err != nil {
		return nil, err
	}
	models, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if current != "" {
		models = append(models, current)
	}
	slices.Sort(models)
	return slices.Compact(models), nil
}

// readinessMissingPrices 返回在 now 时刻没有生效价目的模型。
func readinessMissingPrices(ctx context.Context, tx pgx.Tx, models []string, now time.Time) ([]string, error) {
	if len(models) == 0 {
		return []string{}, nil
	}
	rows, err := tx.Query(ctx, `SELECT m FROM unnest($1::text[]) AS m
WHERE NOT EXISTS (SELECT 1 FROM platform.model_price p
  WHERE p.model_id = m AND p.effective_from <= $2 AND (p.effective_to IS NULL OR p.effective_to > $2))
ORDER BY m`, models, now)
	if err != nil {
		return nil, err
	}
	missing, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if missing == nil {
		missing = []string{}
	}
	return missing, nil
}

// readinessOrgAvailable 返回当期组织账户的可用额度（budget + carry_over - used，微元）。
func readinessOrgAvailable(ctx context.Context, tx pgx.Tx, s *Service, period time.Time) (int64, bool, error) {
	org, err := s.billingOrgOwnerID(ctx, tx)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return 0, false, nil
		}
		return 0, false, err
	}
	var text string
	err = tx.QueryRow(ctx, `SELECT (budget + carry_over - used)::text FROM platform.billing_account
WHERE owner_type = 'org' AND owner_id = $1 AND period = $2`, org, period).Scan(&text)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	v, err := billingAmountFromDB(text)
	if err != nil {
		return 0, false, err
	}
	return v, true, nil
}

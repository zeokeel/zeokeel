package platform

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

//go:embed billing_readiness.sql
var billingReadinessSQLText string

var billingReadinessSQL = parseNamedSQL(billingReadinessSQLText)

// BillingReadiness 是计费前置检查结果（doctor 使用，ADR-196）。
type BillingReadiness struct {
	Enforced       bool   `json:"enforced"`       // billing.enforce
	Period         string `json:"period"`         // 当期（平台时区月初）
	OrgAccount     bool   `json:"orgAccount"`     // 组织在当期或更早账期有账户（预扣时可延续开通）
	OrgAvailable   string `json:"orgAvailable"`   // 当期组织可用额度（budget + carry_over；无当期行为空）
	AssistantModel string `json:"assistantModel"` // assistant.model（空 = 未配置）
	ModelPriced    bool   `json:"modelPriced"`    // assistant.model 当前有生效价目
	PricedModels   int    `json:"pricedModels"`   // 当前有生效价目的模型数
	// UnpricedModels 是在用（默认模型 + 被用途指定的模型，ADR-280）但没有生效价目的模型名。
	UnpricedModels []string `json:"unpricedModels"`
	Problems       []string `json:"problems"` // 开启拦截时会导致调用被拒的问题（业务语言）
	Notes          []string `json:"notes"`    // 只计量模式下的提示
}

// BillingReadiness 检查计费前置是否就绪：开启拦截时组织预算与当前模型价目必须存在（否则模型调用会被拒绝）；
// 只计量模式下这些缺失只影响金额统计，给出提示而不是错误。
func (s *Service) BillingReadiness(ctx context.Context) (BillingReadiness, error) {
	now := s.d.Now()
	out := BillingReadiness{Period: s.billingPeriodOf(now).Format("2006-01-02"), Problems: []string{}, Notes: []string{}, UnpricedModels: []string{}}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if out.Enforced, err = billingEnforced(ctx, tx); err != nil {
			return err
		}
		if model, err := store.GetSettingString(ctx, tx, settingAssistantModel); err == nil {
			out.AssistantModel = strings.TrimSpace(model)
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if out.AssistantModel != "" {
			if err := tx.QueryRow(ctx, billingReadinessSQL["priced_now"], out.AssistantModel, now).Scan(&out.ModelPriced); err != nil {
				return fmt.Errorf("检查模型价目: %w", err)
			}
		}
		inUse, err := aiModelsInUseTx(ctx, tx, out.AssistantModel)
		if err != nil {
			return err
		}
		priced, err := pricedModelsTx(ctx, tx, inUse, now)
		if err != nil {
			return err
		}
		for _, m := range inUse {
			if _, ok := priced[m]; !ok {
				out.UnpricedModels = append(out.UnpricedModels, m)
			}
		}
		if err := tx.QueryRow(ctx, billingReadinessSQL["price_count"], now).Scan(&out.PricedModels); err != nil {
			return fmt.Errorf("统计模型价目: %w", err)
		}
		orgID, err := s.billingOrgOwnerID(ctx, tx)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var avail *string
		if err := tx.QueryRow(ctx, billingReadinessSQL["org_budget"], orgID, out.Period).Scan(&out.OrgAccount, &avail); err != nil {
			return fmt.Errorf("检查组织预算: %w", err)
		}
		if avail != nil {
			out.OrgAvailable = *avail
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if out.Enforced {
		if !out.OrgAccount {
			out.Problems = append(out.Problems, "已开启计费拦截，但还没有设置组织预算：所有模型调用都会被拒绝")
		}
		for _, m := range out.UnpricedModels {
			out.Problems = append(out.Problems, fmt.Sprintf("已开启计费拦截，但模型 %s 没有生效价目：该模型的调用会被拒绝", m))
		}
		return out, nil
	}
	out.Notes = append(out.Notes, "计费拦截未开启（billing.enforce=false）：只记录用量与费用，不会因预算拒绝调用")
	for _, m := range out.UnpricedModels {
		out.Notes = append(out.Notes, fmt.Sprintf("模型 %s 没有生效价目：用量照常记录，金额按 0 计", m))
	}
	return out, nil
}

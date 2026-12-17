package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// BillingReserveInput 是预扣一次的输入。调用方必须在 zeokeel_platform_rw 事务中调用 BillingReserve；
// 调用模型本身发生在事务之外（网络调用不能放在数据库事务里），模型返回后在另一个事务中调用 BillingSettle。
// 任一层额度不足或价目缺失时返回错误，调用方必须回滚该事务。
type BillingReserveInput struct {
	UserID         uuid.UUID
	DepartmentID   *uuid.UUID
	TaskID         *uuid.UUID
	ConversationID *uuid.UUID
	App            string
	Purpose        string
	ModelID        string
	RequestID      string
	EstimateMicros int64
	// Bot 为企业机器人的模型调用（第 23 章 6.2，ADR-395）：UserID 为系统用户，只计到 DepartmentID（机器人所属部门）与组织，
	// 不校验部门归属、不开个人账户、不占个人日限额。
	Bot bool
}

// BillingReservation 是预扣成功后返回的凭据；结算时会以 usage_record 的数据为准并校验这两个字段。
type BillingReservation struct {
	UsageRecordID  int64
	UserID         uuid.UUID
	EstimateMicros int64
}

func (s *Service) totalModelPrice(ctx context.Context, tx pgx.Tx, modelID string, at time.Time) (billingRates, error) {
	rows, err := tx.Query(ctx, `SELECT model_id, input_per_mtok::text, output_per_mtok::text,
coalesce(cache_read_per_mtok::text, ''), coalesce(cache_write_per_mtok::text, ''), currency, effective_from, effective_to
FROM platform.model_price
WHERE model_id = $1 AND effective_from <= $2 AND (effective_to IS NULL OR effective_to > $2)
ORDER BY effective_from DESC LIMIT 2`, modelID, at)
	if err != nil {
		return billingRates{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		rows.Close()
		return billingRates{}, contract.Errorf(contract.CodePriceMissing, "模型 %s 在 %s 没有生效价目，已拒绝调用", modelID, at.Format(time.RFC3339))
	}
	var storedModel, inRate, outRate, cache, cacheWrite, currency string
	var from time.Time
	var to *time.Time
	if err := rows.Scan(&storedModel, &inRate, &outRate, &cache, &cacheWrite, &currency, &from, &to); err != nil {
		return billingRates{}, err
	}
	if rows.Next() {
		return billingRates{}, fmt.Errorf("模型 %s 在 %s 存在重叠的生效价目，请先修复价目数据", modelID, at.Format(time.RFC3339))
	}
	if err := rows.Err(); err != nil {
		return billingRates{}, err
	}
	return billingPriceFromColumns(storedModel, inRate, outRate, cache, cacheWrite, currency, from, to)
}

func billingSettingAmount(ctx context.Context, tx pgx.Tx, key string) (int64, error) {
	raw, err := store.GetSetting(ctx, tx, key)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var num json.Number
	if err := json.Unmarshal(raw, &num); err != nil {
		return 0, fmt.Errorf("%s 不是数字: %w", key, err)
	}
	v, err := parseBillingAmount(string(num))
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	if v < 0 {
		return 0, fmt.Errorf("%s 不能为负", key)
	}
	return v, nil
}

// billingEnforced 读取计费总开关（ADR-196）：未设置 = false（只计量不拦截）。
func billingEnforced(ctx context.Context, tx pgx.Tx) (bool, error) {
	raw, err := store.GetSetting(ctx, tx, SettingBillingEnforce)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false, fmt.Errorf("%s 不是布尔值: %w", SettingBillingEnforce, err)
	}
	return b, nil
}

// billingSettingAmountOpt 读取金额设置；未设置时 ok=false。
func billingSettingAmountOpt(ctx context.Context, tx pgx.Tx, key string) (int64, bool, error) {
	if _, err := store.GetSetting(ctx, tx, key); errors.Is(err, store.ErrNotFound) {
		return 0, false, nil
	} else if err != nil {
		return 0, false, err
	}
	v, err := billingSettingAmount(ctx, tx, key)
	return v, err == nil, err
}

// ensureBillingPeriodAccount 返回 owner 在账期 period（平台时区月初日期）的账户；不存在时按需开通（ADR-196，不允许账期空窗）：
//   - 有更早账期的账户：延续最近一期的预算（组织账户另按紧邻上期计算暂定 carry_over，由月初维护任务在上期结清后定稿并写流水）；
//   - 没有历史账户：用户/部门取默认月预算设置（billing.default_user_budget / billing.default_department_budget）；
//   - 都没有：返回 ok=false，该层不限额（组织层在开启拦截时由调用方拒绝）。
//
// 并发开通用 ON CONFLICT DO NOTHING 收敛到同一行。
func (s *Service) ensureBillingPeriodAccount(ctx context.Context, tx pgx.Tx, ownerType string, ownerID uuid.UUID, period time.Time, at time.Time) (uuid.UUID, bool, error) {
	periodStr := period.Format("2006-01-02")
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM platform.billing_account WHERE owner_type = $1 AND owner_id = $2 AND period = $3::date`,
		ownerType, ownerID, periodStr).Scan(&id)
	if err == nil {
		return id, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, fmt.Errorf("读取%s计费账户: %w", ownerType, err)
	}
	var budget, carry int64
	var prevPeriod time.Time
	var budgetText, usedText, carryText string
	err = tx.QueryRow(ctx, `SELECT period, budget::text, used::text, carry_over::text FROM platform.billing_account
WHERE owner_type = $1 AND owner_id = $2 AND period < $3::date ORDER BY period DESC LIMIT 1`, ownerType, ownerID, periodStr).
		Scan(&prevPeriod, &budgetText, &usedText, &carryText)
	switch {
	case err == nil:
		if budget, err = billingAmountFromDB(budgetText); err != nil {
			return uuid.Nil, false, err
		}
		if ownerType == "org" && prevPeriod.Format("2006-01-02") == period.AddDate(0, -1, 0).Format("2006-01-02") {
			used, err := billingAmountFromDB(usedText)
			if err != nil {
				return uuid.Nil, false, err
			}
			prevCarry, err := billingAmountFromDB(carryText)
			if err != nil {
				return uuid.Nil, false, err
			}
			capAmount, err := billingSettingAmount(ctx, tx, SettingBillingCarryOverLimit)
			if err != nil {
				return uuid.Nil, false, err
			}
			carry = computeBillingCarryOver(budget, prevCarry, used, capAmount)
		}
	case errors.Is(err, pgx.ErrNoRows):
		key := map[string]string{"user": SettingBillingDefaultUserBudget, "department": SettingBillingDefaultDeptBudget}[ownerType]
		if key == "" {
			return uuid.Nil, false, nil
		}
		v, ok, err := billingSettingAmountOpt(ctx, tx, key)
		if err != nil {
			return uuid.Nil, false, err
		}
		if !ok {
			return uuid.Nil, false, nil
		}
		budget = v
	default:
		return uuid.Nil, false, fmt.Errorf("读取%s上期计费账户: %w", ownerType, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO platform.billing_account (id, owner_type, owner_id, period, budget, used, carry_over, updated_at)
VALUES ($1, $2, $3, $4::date, $5::numeric, 0, $6::numeric, $7)
ON CONFLICT (owner_type, owner_id, period) DO NOTHING`, s.d.NewID(), ownerType, ownerID, periodStr,
		formatBillingAmount(budget), formatBillingAmount(carry), at); err != nil {
		return uuid.Nil, false, fmt.Errorf("开通%s当期计费账户: %w", ownerType, err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM platform.billing_account WHERE owner_type = $1 AND owner_id = $2 AND period = $3::date`,
		ownerType, ownerID, periodStr).Scan(&id); err != nil {
		return uuid.Nil, false, fmt.Errorf("读取新开通的%s计费账户: %w", ownerType, err)
	}
	return id, true, nil
}

// reserveBillingAccount 在一层账户上占用预扣额度：enforce=true 时条件 UPDATE（可用额度不足返回 budget_exceeded），
// enforce=false（只计量）时无条件累加 used。
func reserveBillingAccount(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, ownerType string, ownerID uuid.UUID, period string, est int64, at time.Time, reason string, enforce bool) error {
	// 组织账户的可用额度 = budget + carry_over（可结转余额）；部门/用户不结转（carry_over 恒为 0，即使数据异常也不计入）。
	tag, err := tx.Exec(ctx, `UPDATE platform.billing_account
SET used = used + $2::numeric, updated_at = $3
WHERE id = $1
  AND (NOT $4::bool OR used + $2::numeric <= budget + CASE WHEN owner_type = 'org' THEN carry_over ELSE 0 END)`,
		accountID, formatBillingAmount(est), at, enforce)
	if err != nil {
		return fmt.Errorf("预扣 %s 账户: %w", ownerType, err)
	}
	if tag.RowsAffected() == 0 {
		e := billingBudgetExceeded(reason, "预算不足，已拒绝本次调用")
		// 拒绝审计（08.11.1）需要目标账户信息：把账户类型/所有者/账期与账户 ID 放进 Details["target"]。
		e.Details["target"] = map[string]any{"ownerType": ownerType, "ownerId": ownerID, "period": period, "accountId": accountID}
		return e
	}
	return nil
}

// billingReserveMeta 是写进 usage_record.price_snapshot 的预扣元数据（ADR-196）：结算/回收按它找回实际占用的账户与自然日，
// 不再按当前时刻重新推导（避免账户在预扣后才开通、时区口径变化导致错扣）。旧行没有这些键时按旧口径（三层必有、UTC）。
type billingReserveMeta struct {
	Enforced *bool                `json:"enforced,omitempty"`
	Accounts map[string]uuid.UUID `json:"accounts,omitempty"`
	Day      string               `json:"day,omitempty"`
}

func parseBillingReserveMeta(raw []byte) billingReserveMeta {
	var m billingReserveMeta
	_ = json.Unmarshal(raw, &m)
	return m
}

// BillingReserve 按 org → department → user 固定顺序预扣，并落 usage_record 预扣行与 billing_daily。
// 必须在调用方事务中执行；失败时调用方必须回滚。时间取服务时钟（测试用 Deps.Now 注入）。
// 预算 / 日限额拒绝返回的错误携带待写的拒绝审计：调用方在事务结束（回滚、连接归还）**之后**调用
// WriteBillingReserveRejectionAudit 写入（审计 2.1：不在持有事务与账户行锁时再取第二条连接）。
//
// 计费总开关 billing.enforce（ADR-196）：关闭（默认）时只计量——价目缺失按 0 元记录、账户超额与缺失都不拒绝、不检查日限额；
// 开启时组织账户必须存在（或可由上期延续），各层按可用额度条件预扣，用户日限额生效。两种模式都按需开通当期账户。
func (s *Service) BillingReserve(ctx context.Context, tx pgx.Tx, in BillingReserveInput) (*BillingReservation, error) {
	r, err := s.billingReserve(ctx, tx, in)
	if reason, ok := budgetRejectReason(err); ok {
		s.metrics().BudgetRejected(reason) // zeokeel_budget_rejections_total（第 15.7 节）
	}
	return r, err
}

func (s *Service) billingReserve(ctx context.Context, tx pgx.Tx, in BillingReserveInput) (*BillingReservation, error) {
	at := s.d.Now()
	if in.EstimateMicros < 0 {
		return nil, contract.Errorf(contract.CodeInvalidInput, "预扣金额不能为负")
	}
	switch in.Purpose {
	case "build", "data", "personal", "skill", "routine", "knowledge", "light", "bot": // routine：定时任务触发的任务（ADR-254）；knowledge：知识库整理（ADR-356）；light：会话标题等辅助调用（ADR-365）；bot：企业机器人（ADR-395）
	default:
		return nil, contract.Errorf(contract.CodeInvalidInput, "purpose 必须是 build、data、personal、skill 或 routine")
	}
	if in.UserID == uuid.Nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "userId 不能为空")
	}
	if in.ModelID == "" {
		return nil, contract.Errorf(contract.CodeInvalidInput, "modelId 不能为空")
	}
	enforce, err := billingEnforced(ctx, tx)
	if err != nil {
		return nil, err
	}
	priceMissing := false
	price, err := s.totalModelPrice(ctx, tx, in.ModelID, at)
	if err != nil {
		var ce *contract.Error
		if enforce || !errors.As(err, &ce) || ce.Code != contract.CodePriceMissing {
			return nil, err
		}
		// 只计量模式：未定价模型照常放行，按 0 元记录并在快照标记 priceMissing，便于管理员补价目后核对。
		priceMissing = true
		price = billingRates{ModelID: in.ModelID, Currency: "CNY", EffectiveFrom: at}
		in.EstimateMicros = 0
	}
	// 显式传入部门时校验用户归属，防止把用量挂到预算充足的其它部门绕过硬停（企业机器人按机器人所属部门，不校验）。
	if in.DepartmentID != nil && !in.Bot {
		var belongs bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM platform.user_department WHERE user_id = $1 AND dept_id = $2)`,
			in.UserID, *in.DepartmentID).Scan(&belongs); err != nil {
			return nil, err
		}
		if !belongs {
			return nil, contract.Errorf(contract.CodeForbidden, "用户不属于指定部门")
		}
	}
	// 调用方没给部门时按主部门归属（与组织、用户一起形成三层额度）。
	if in.DepartmentID == nil && !in.Bot {
		var d uuid.UUID
		err := tx.QueryRow(ctx, `SELECT dept_id FROM platform.user_department WHERE user_id = $1 AND is_primary = true`, in.UserID).Scan(&d)
		if err == nil {
			in.DepartmentID = &d
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	orgID, err := s.billingOrgOwnerID(ctx, tx)
	if err != nil {
		if enforce || !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		orgID = uuid.Nil // 只计量模式下没有部署 ID（测试/未完成初始化）时跳过组织层
	}
	periodT := s.billingPeriodOf(at)
	period := periodT.Format("2006-01-02")
	est := formatBillingAmount(in.EstimateMicros)
	type billingLayer struct {
		ownerType string
		ownerID   uuid.UUID
		reason    string
	}
	var layers []billingLayer
	if orgID != uuid.Nil {
		layers = append(layers, billingLayer{"org", orgID, "org"})
	}
	if in.DepartmentID != nil {
		layers = append(layers, billingLayer{"department", *in.DepartmentID, "dept"})
	}
	if !in.Bot {
		layers = append(layers, billingLayer{"user", in.UserID, "user_month"})
	}
	accounts := map[string]uuid.UUID{}
	var accountIDs []uuid.UUID
	var userAcctID uuid.UUID
	for _, l := range layers {
		id, ok, err := s.ensureBillingPeriodAccount(ctx, tx, l.ownerType, l.ownerID, periodT, at)
		if err != nil {
			return nil, err
		}
		if !ok {
			if enforce && l.ownerType == "org" {
				e := billingBudgetExceeded(l.reason, "已开启计费拦截但未设置组织预算，已拒绝本次调用；请管理员在「用量与计费」中设置组织预算")
				e.Details["missingAccount"] = true
				e.Details["target"] = map[string]any{"ownerType": l.ownerType, "ownerId": l.ownerID, "period": period}
				return nil, billingRejection(in, e, at)
			}
			continue // 没有预算的层不限额（ADR-196）
		}
		if err := reserveBillingAccount(ctx, tx, id, l.ownerType, l.ownerID, period, in.EstimateMicros, at, l.reason, enforce); err != nil {
			return nil, billingRejection(in, err, at)
		}
		accounts[l.ownerType] = id
		accountIDs = append(accountIDs, id)
		if l.ownerType == "user" {
			userAcctID = id
		}
	}
	day := s.billingDayOf(at)
	limit, err := billingSettingAmount(ctx, tx, SettingBillingUserDailyLimit)
	if err != nil {
		return nil, err
	}
	if in.Bot {
		// 企业机器人不占个人日限额（额度由部门与组织两层控制）。
	} else if enforce && limit > 0 {
		var used string
		err := tx.QueryRow(ctx, `INSERT INTO platform.billing_daily (user_id, day, used)
SELECT $1, $2::date, $3::numeric WHERE $3::numeric <= $4::numeric
ON CONFLICT (user_id, day) DO UPDATE SET used = platform.billing_daily.used + EXCLUDED.used
WHERE platform.billing_daily.used + EXCLUDED.used <= $4::numeric
RETURNING used::text`, in.UserID, day, est, formatBillingAmount(limit)).Scan(&used)
		if errors.Is(err, pgx.ErrNoRows) {
			e := billingBudgetExceeded("user_daily", "用户日限额不足，已拒绝本次调用")
			// 拒绝审计（08.11.1）的目标：用户账户与该自然日；调用方事务会回滚三层账户与日限额。
			target := map[string]any{"ownerType": "user", "ownerId": in.UserID, "period": period, "day": day}
			if userAcctID != uuid.Nil {
				target["accountId"] = userAcctID
			}
			e.Details["target"] = target
			return nil, billingRejection(in, e, at)
		}
		if err != nil {
			return nil, fmt.Errorf("预扣用户日限额: %w", err)
		}
	} else {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.billing_daily (user_id, day, used) VALUES ($1, $2::date, $3::numeric)
ON CONFLICT (user_id, day) DO UPDATE SET used = platform.billing_daily.used + EXCLUDED.used`, in.UserID, day, est); err != nil {
			return nil, fmt.Errorf("记录用户日限额: %w", err)
		}
	}
	for _, id := range accountIDs {
		if err := s.maybeBillingAlert80(ctx, tx, id, at); err != nil {
			return nil, err
		}
	}
	snapshot := billingPriceSnapshot(price)
	snapshot["enforced"], snapshot["accounts"], snapshot["day"] = enforce, accounts, day
	if priceMissing {
		snapshot["priceMissing"] = true
	}
	snapshotJSON, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	var usageID int64
	if err := tx.QueryRow(ctx, `INSERT INTO platform.usage_record
(at, user_id, department_id, task_id, conversation_id, app, purpose, model_id, input_tokens, output_tokens, cache_read_tokens,
 cost, reserved, settled, currency, price_snapshot, request_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 0, 0, 0, 0, $9::numeric, false, $10, $11::jsonb, $12)
RETURNING id`, at, in.UserID, in.DepartmentID, in.TaskID, in.ConversationID, billingNullIfEmpty(in.App), in.Purpose, in.ModelID,
		est, price.Currency, string(snapshotJSON), billingNullIfEmpty(in.RequestID)).Scan(&usageID); err != nil {
		return nil, fmt.Errorf("写用量预扣行: %w", err)
	}
	return &BillingReservation{UsageRecordID: usageID, UserID: in.UserID, EstimateMicros: in.EstimateMicros}, nil
}

func billingNullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// billingPriceSnapshot 是写入 usage_record.price_snapshot 的价目部分（预扣时冻结，结算按它计价）。
func billingPriceSnapshot(price billingRates) map[string]any {
	snapshot := map[string]any{
		"modelId": price.ModelID, "inputPerMtok": json.Number(formatBillingRate(price.InputPerMtok)),
		"outputPerMtok": json.Number(formatBillingRate(price.OutputPerMtok)), "currency": price.Currency,
		"effectiveFrom": price.EffectiveFrom.UTC(),
	}
	if price.CacheReadPerMtok != nil {
		snapshot["cacheReadPerMtok"] = json.Number(formatBillingRate(*price.CacheReadPerMtok))
	}
	if price.CacheWritePerMtok != nil {
		snapshot["cacheWritePerMtok"] = json.Number(formatBillingRate(*price.CacheWritePerMtok))
	}
	return snapshot
}

func billingRatesFromSnapshot(raw []byte) (billingRates, error) {
	var snap struct {
		ModelID           string      `json:"modelId"`
		InputPerMtok      json.Number `json:"inputPerMtok"`
		OutputPerMtok     json.Number `json:"outputPerMtok"`
		CacheReadPerMtok  json.Number `json:"cacheReadPerMtok"`
		CacheWritePerMtok json.Number `json:"cacheWritePerMtok"`
		Currency          string      `json:"currency"`
		EffectiveFrom     time.Time   `json:"effectiveFrom"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return billingRates{}, fmt.Errorf("解析 price_snapshot: %w", err)
	}
	inRate, err := parseBillingRate(string(snap.InputPerMtok))
	if err != nil {
		return billingRates{}, err
	}
	outRate, err := parseBillingRate(string(snap.OutputPerMtok))
	if err != nil {
		return billingRates{}, err
	}
	var cacheRate *int64
	if string(snap.CacheReadPerMtok) != "" {
		v, err := parseBillingRate(string(snap.CacheReadPerMtok))
		if err != nil {
			return billingRates{}, err
		}
		cacheRate = &v
	}
	var writeRate *int64
	if string(snap.CacheWritePerMtok) != "" {
		v, err := parseBillingRate(string(snap.CacheWritePerMtok))
		if err != nil {
			return billingRates{}, err
		}
		writeRate = &v
	}
	return billingRates{ModelID: snap.ModelID, InputPerMtok: inRate, OutputPerMtok: outRate, CacheReadPerMtok: cacheRate,
		CacheWritePerMtok: writeRate, Currency: snap.Currency, EffectiveFrom: snap.EffectiveFrom}, nil
}

func lockBillingAccount(ctx context.Context, tx pgx.Tx, ownerType string, ownerID uuid.UUID, period time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM platform.billing_account
WHERE owner_type = $1 AND owner_id = $2 AND period = $3::date FOR UPDATE`, ownerType, ownerID, period.Format("2006-01-02")).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, contract.Errorf(contract.CodeConflict, "找不到预扣对应的%s计费账户", map[string]string{"org": "组织", "department": "部门", "user": "用户"}[ownerType])
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("锁定 %s 计费账户: %w", ownerType, err)
	}
	return id, nil
}

// settleBillingAccount 结算一层账户：退回预扣、计入实际、钳制非负；只对本次新增的超预算部分写 overdraft 流水。
// enforced=false（只计量模式的预扣）时不写透支流水与审计：超出预算是允许的，只体现在 used 上。
// 返回本层的透支审计（没有透支时为 nil），由调用方在全部账户结算后统一写入。
func (s *Service) settleBillingAccount(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, est, actual int64, at time.Time, userID uuid.UUID, enforced bool) (*store.AuditEntry, error) {
	var od *store.AuditEntry
	var ownerType, oldUsedText, budgetText, carryText string
	if err := tx.QueryRow(ctx, `SELECT owner_type, used::text, budget::text, carry_over::text FROM platform.billing_account WHERE id = $1 FOR UPDATE`,
		accountID).Scan(&ownerType, &oldUsedText, &budgetText, &carryText); err != nil {
		return nil, fmt.Errorf("读取计费账户 %s: %w", accountID, err)
	}
	oldUsed, err := parseBillingAmount(oldUsedText)
	if err != nil {
		return nil, err
	}
	budget, err := parseBillingAmount(budgetText)
	if err != nil {
		return nil, err
	}
	carryOver, err := parseBillingAmount(carryText)
	if err != nil {
		return nil, err
	}
	// 可用额度：组织账户 budget + carry_over；部门/用户仅 budget（carry_over 恒为 0）。
	available := billingAvailableMicros(ownerType, budget, carryOver)
	var newUsedText string
	if err := tx.QueryRow(ctx, `UPDATE platform.billing_account
SET used = GREATEST(used - $1::numeric + $2::numeric, 0), updated_at = $3
WHERE id = $4 RETURNING used::text`, formatBillingAmount(est), formatBillingAmount(actual), at, accountID).Scan(&newUsedText); err != nil {
		return nil, fmt.Errorf("结算计费账户 %s: %w", accountID, err)
	}
	newUsed, err := parseBillingAmount(newUsedText)
	if err != nil {
		return nil, err
	}
	oldOver := oldUsed - available
	if oldOver < 0 {
		oldOver = 0
	}
	newOver := newUsed - available
	if newOver < 0 {
		newOver = 0
	}
	if enforced && newOver > oldOver {
		delta := newOver - oldOver
		if _, err := tx.Exec(ctx, `INSERT INTO platform.billing_ledger (at, account_id, kind, amount, note, actor)
VALUES ($1, $2, 'overdraft', $3::numeric, $4, $5)`, at, accountID, formatBillingAmount(delta), "结算实际金额超过预算", userID); err != nil {
			return nil, fmt.Errorf("写透支流水: %w", err)
		}
		args, _ := json.Marshal(map[string]any{"accountId": accountID, "amount": formatBillingAmount(delta)})
		summary, _ := json.Marshal(map[string]any{"accountId": accountID, "overdraft": formatBillingAmount(delta), "used": formatBillingAmount(newUsed), "budget": formatBillingAmount(budget), "carryOver": formatBillingAmount(carryOver)})
		uid := userID
		od = &store.AuditEntry{
			ID: s.d.NewID(), At: at, UserID: &uid, CapabilityID: billingAuditOverdraft, Outcome: auditOK,
			Args: args, ResultSummary: summary,
		}
	}
	return od, s.maybeBillingAlert80(ctx, tx, accountID, at)
}

// maybeBillingAlert80 在账户首次达到 80% 时写站内通知并标记 alert_80_at（每账户每账期一次）。
func (s *Service) maybeBillingAlert80(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, at time.Time) error {
	var ownerType string
	var ownerID uuid.UUID
	var budgetText, usedText, carryText string
	var alertAt *time.Time
	err := tx.QueryRow(ctx, `SELECT owner_type, owner_id, budget::text, used::text, carry_over::text, alert_80_at
FROM platform.billing_account WHERE id = $1 FOR UPDATE`, accountID).Scan(&ownerType, &ownerID, &budgetText, &usedText, &carryText, &alertAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取计费账户告警状态: %w", err)
	}
	if alertAt != nil {
		return nil
	}
	budget, err := parseBillingAmount(budgetText)
	if err != nil {
		return err
	}
	used, err := parseBillingAmount(usedText)
	if err != nil {
		return err
	}
	carryOver, err := parseBillingAmount(carryText)
	if err != nil {
		return err
	}
	// 80% 告警的分母为可用额度：组织账户 budget + carry_over；部门/用户仅 budget。
	available := billingAvailableMicros(ownerType, budget, carryOver)
	if available <= 0 || used*5 < available*4 {
		return nil
	}
	tag, err := tx.Exec(ctx, `UPDATE platform.billing_account SET alert_80_at = $2 WHERE id = $1 AND alert_80_at IS NULL`, accountID, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	recipients, err := s.billingAlertRecipients(ctx, tx, ownerType, ownerID)
	if err != nil {
		return err
	}
	if len(recipients) == 0 {
		return nil
	}
	label := map[string]string{"org": "组织", "department": "部门", "user": "用户"}[ownerType]
	title := label + "计费账户预算已使用 80%"
	trimAmt := func(v int64) string { return strings.TrimRight(strings.TrimRight(formatBillingAmount(v), "0"), ".") }
	body := fmt.Sprintf("账户 %s 已用 ¥%s / 可用 ¥%s，请留意后续调用。", label, trimAmt(used), trimAmt(available))
	if ownerType == "org" && carryOver > 0 {
		body = fmt.Sprintf("账户 %s 已用 ¥%s / 可用 ¥%s（预算 ¥%s + 结转 ¥%s），请留意后续调用。", label, trimAmt(used), trimAmt(available), trimAmt(budget), trimAmt(carryOver))
	}
	// 告警可点开（ADR-245）：员工 → 我的用量；部门 → 计费的预算页签；组织 → 计费概览
	link := `{"page":"admin_billing"}`
	switch ownerType {
	case "user":
		link = `{"page":"me_usage"}`
	case "department":
		link = `{"page":"admin_billing","tab":"budgets"}`
	}
	for _, uid := range recipients {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.notification (id, user_id, app_key, kind, title, body, link, read_at, created_at)
VALUES ($1, $2, NULL, 'system', $3, $4, $6::jsonb, NULL, $5)`, s.d.NewID(), uid, title, body, at, link); err != nil {
			return fmt.Errorf("写计费告警通知: %w", err)
		}
	}
	return nil
}

func (s *Service) billingAlertRecipients(ctx context.Context, tx pgx.Tx, ownerType string, ownerID uuid.UUID) ([]uuid.UUID, error) {
	if ownerType == "user" {
		return []uuid.UUID{ownerID}, nil
	}
	q := `SELECT DISTINCT u.id FROM platform.users u WHERE u.status = 'active' AND (
  EXISTS (SELECT 1 FROM platform.role_binding rb WHERE rb.role = 'platform_admin'
    AND ((rb.subject_type = 'user' AND rb.subject_id = u.id)
      OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = u.id))))
)`
	args := []any{}
	if ownerType == "department" {
		q = `SELECT DISTINCT u.id FROM platform.users u WHERE u.status = 'active' AND (
  EXISTS (SELECT 1 FROM platform.role_binding rb WHERE rb.role = 'platform_admin'
    AND ((rb.subject_type = 'user' AND rb.subject_id = u.id)
      OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = u.id))))
  OR EXISTS (SELECT 1 FROM platform.role_binding rb
    JOIN platform.department_closure dc ON dc.ancestor_id = rb.scope_dept_id
    WHERE rb.role = 'org_admin' AND dc.descendant_id = $1
      AND ((rb.subject_type = 'user' AND rb.subject_id = u.id)
        OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = u.id))))
)`
		args = append(args, ownerID)
	}
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// BillingSettle 以数据库中的 usage_record（reserved、user_id、department_id、at、price_snapshot）为准结算实际用量。
// 必须在调用方事务中执行；重复结算返回 conflict；传入的凭据与行内数据不一致也返回 conflict。
func (s *Service) BillingSettle(ctx context.Context, tx pgx.Tx, r *BillingReservation, u BillingUsage) error {
	if r == nil {
		return contract.Errorf(contract.CodeInvalidInput, "缺少预扣凭据")
	}
	var userID uuid.UUID
	var deptID *uuid.UUID
	var reservedText string
	var snapshotRaw []byte
	var settled bool
	var at time.Time
	err := tx.QueryRow(ctx, `SELECT user_id, department_id, reserved::text, price_snapshot, settled, at
FROM platform.usage_record WHERE id = $1 FOR UPDATE`, r.UsageRecordID).
		Scan(&userID, &deptID, &reservedText, &snapshotRaw, &settled, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return contract.Errorf(contract.CodeNotFound, "用量记录不存在")
	}
	if err != nil {
		return err
	}
	// 超时回收把行置为 settled=true 并在 price_snapshot 写 reclaimed 标记；迟到结算必须拒绝且不能再次回滚/扣费。
	if billingSnapshotReclaimed(snapshotRaw) {
		return contract.Errorf(contract.CodeConflict, "该用量记录已超时回收，不能结算")
	}
	if settled {
		return contract.Errorf(contract.CodeConflict, "该用量记录已结算")
	}
	reserved, err := parseBillingAmount(reservedText)
	if err != nil {
		return err
	}
	if r.UserID != userID || r.EstimateMicros != reserved {
		return contract.Errorf(contract.CodeConflict, "预扣凭据与用量记录不一致")
	}
	rates, err := billingRatesFromSnapshot(snapshotRaw)
	if err != nil {
		return err
	}
	actual, err := calculateBillingCost(u, rates)
	if err != nil {
		return contract.Errorf(contract.CodeInvalidInput, "%v", err)
	}
	accounts, day, enforced, err := s.billingReservedAccounts(ctx, tx, snapshotRaw, at, userID, deptID, false)
	if err != nil {
		return err
	}
	now := s.d.Now()
	// 透支审计收集起来，三层账户结算完后统一写：不在锁着某层账户时去拿全局审计链头锁，再去锁下一层（审计 2.2，ADR-320）。
	var overdrafts []store.AuditEntry
	for _, acct := range accounts {
		od, err := s.settleBillingAccount(ctx, tx, acct, reserved, actual, now, userID, enforced)
		if err != nil {
			return err
		}
		if od != nil {
			overdrafts = append(overdrafts, *od)
		}
	}
	for _, a := range overdrafts {
		if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), a); err != nil {
			return fmt.Errorf("写透支审计: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.billing_daily
SET used = GREATEST(used - $1::numeric + $2::numeric, 0)
WHERE user_id = $3 AND day = $4::date`, formatBillingAmount(reserved), formatBillingAmount(actual), userID, day); err != nil {
		return fmt.Errorf("结算用户日用量: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.usage_record
SET input_tokens = $1, output_tokens = $2, cache_read_tokens = $3, cost = $4::numeric, settled = true, estimated = $6,
    cache_write_tokens = $7
WHERE id = $5`, u.InputTokens, u.OutputTokens, u.CacheReadTokens, formatBillingAmount(actual), r.UsageRecordID, u.Estimated,
		u.CacheWriteTokens); err != nil {
		return fmt.Errorf("回写用量记录: %w", err)
	}
	return nil
}

// billingReservedAccounts 按固定顺序（org → department → user）锁定一条预扣实际占用的账户，并返回其自然日与是否拦截模式。
// 新预扣行按 price_snapshot 记录的账户 ID 与自然日（ADR-196）；旧行按旧口径（UTC 账期、三层账户）：
// optional=false 时旧行缺账户返回 conflict（结算），optional=true 时跳过缺失层（超时回收，不阻塞整批）。
func (s *Service) billingReservedAccounts(ctx context.Context, tx pgx.Tx, snapshotRaw []byte, at time.Time, userID uuid.UUID, deptID *uuid.UUID, optional bool) ([]uuid.UUID, string, bool, error) {
	meta := parseBillingReserveMeta(snapshotRaw)
	if meta.Enforced != nil {
		var out []uuid.UUID
		for _, typ := range []string{"org", "department", "user"} {
			id, ok := meta.Accounts[typ]
			if !ok {
				continue
			}
			var got uuid.UUID
			err := tx.QueryRow(ctx, `SELECT id FROM platform.billing_account WHERE id = $1 FOR UPDATE`, id).Scan(&got)
			if errors.Is(err, pgx.ErrNoRows) {
				continue // 账户被清理（数据异常）：跳过该层
			}
			if err != nil {
				return nil, "", false, fmt.Errorf("锁定 %s 计费账户: %w", typ, err)
			}
			out = append(out, got)
		}
		day := meta.Day
		if day == "" {
			day = s.billingDayOf(at)
		}
		return out, day, *meta.Enforced, nil
	}
	// 旧口径（0017 之前的预扣行）。
	period := billingPeriodStart(at)
	orgID, err := s.billingOrgOwnerID(ctx, tx)
	if err != nil {
		return nil, "", false, err
	}
	lock := func(ownerType string, ownerID uuid.UUID) (uuid.UUID, bool, error) {
		id, err := lockBillingAccount(ctx, tx, ownerType, ownerID, period)
		if err != nil {
			var ce *contract.Error
			if optional && errors.As(err, &ce) && ce.Code == contract.CodeConflict {
				return uuid.Nil, false, nil
			}
			return uuid.Nil, false, err
		}
		return id, true, nil
	}
	var out []uuid.UUID
	owners := []struct {
		typ string
		id  uuid.UUID
	}{{"org", orgID}}
	if deptID != nil {
		owners = append(owners, struct {
			typ string
			id  uuid.UUID
		}{"department", *deptID})
	}
	owners = append(owners, struct {
		typ string
		id  uuid.UUID
	}{"user", userID})
	for _, o := range owners {
		id, ok, err := lock(o.typ, o.id)
		if err != nil {
			return nil, "", false, err
		}
		if ok {
			out = append(out, id)
		}
	}
	return out, at.UTC().Format("2006-01-02"), true, nil
}

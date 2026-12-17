package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 计费（第 20.5 节、ADR-162）。金额在 Go 内统一用「微元」（1 CNY = 1,000,000）的 int64 表示，
// 数据库以 numeric(14,6) 保存；模型单价以 micros per million tokens 保存（2.0000 CNY/Mtok = 2,000,000）。
const (
	SettingBillingUserDailyLimit = "billing.user_daily_limit"
	SettingBillingCarryOverLimit = "billing.carry_over_limit"
	// SettingBillingEnforce 是计费总开关（ADR-196）：false/未设 = 只计量不拦截（默认）；true = 预扣并按预算拦截。
	SettingBillingEnforce = "billing.enforce"
	// SettingBillingDefaultUserBudget / SettingBillingDefaultDeptBudget 是按需开通账户时的默认月预算（金额）；
	// 未设置时没有上期账户的用户/部门该层不限额（不建账户）。
	SettingBillingDefaultUserBudget = "billing.default_user_budget"
	SettingBillingDefaultDeptBudget = "billing.default_department_budget"

	billingExampleAccountID = "0193a5c0-0000-7000-8000-00000000f001"

	// 与列精度一致：numeric(14,6) 最大 99,999,999.999999；numeric(12,4) 最大 99,999,999.9999。
	maxBillingAmountMicros int64 = 99_999_999_999_999
	maxBillingRateMicros   int64 = 99_999_999_999_900
)

// BillingUsage 是一次模型调用的实际 token 用量（结算时使用）。
type BillingUsage struct {
	InputTokens     int64 `json:"inputTokens"`
	OutputTokens    int64 `json:"outputTokens"`
	CacheReadTokens int64 `json:"cacheReadTokens"`
	// CacheWriteTokens 是写入提示缓存的输入 token（ADR-281），按 cache_write_per_mtok 计价。
	CacheWriteTokens int64 `json:"cacheWriteTokens,omitempty"`
	// Estimated 表示 token 数是按字节估算的（提供方未返回 usage，ADR-197），结算时写入 usage_record.estimated。
	Estimated bool `json:"estimated,omitempty"`
}

// billingBytesPerToken 是提供方不返回 usage 时的估算口径（约 4 字节 / token，与预扣估算一致）。
const billingBytesPerToken = 4

// EstimateMissingUsage 在提供方没有返回 usage（输入输出 token 均为 0）时按请求/响应字节数估算 token 并标记 Estimated（ADR-197）；
// 提供方返回了任一非零 token 时原样返回。promptBytes 为发送给模型的系统提示 + 消息 + 工具定义字节数，outputBytes 为模型输出字节数。
func EstimateMissingUsage(u BillingUsage, promptBytes, outputBytes int) BillingUsage {
	if u.InputTokens != 0 || u.OutputTokens != 0 || (promptBytes <= 0 && outputBytes <= 0) {
		return u
	}
	est := func(n int) int64 {
		if n <= 0 {
			return 0
		}
		return int64((n + billingBytesPerToken - 1) / billingBytesPerToken)
	}
	u.InputTokens, u.OutputTokens, u.Estimated = est(promptBytes), est(outputBytes), true
	return u
}

// billingRates 是某一时刻生效的模型费率（micros / 百万 token）。
type billingRates struct {
	ModelID          string
	InputPerMtok     int64
	OutputPerMtok    int64
	CacheReadPerMtok *int64
	// CacheWritePerMtok 为空时缓存写按输入单价计（ADR-281）。
	CacheWritePerMtok *int64
	Currency          string
	EffectiveFrom     time.Time
	EffectiveTo       *time.Time
}

// calculateBillingCost 按费率计算本次调用的金额（微元），使用 big.Int 防止中间溢出；结果四舍五入到微元。
// cacheReadTokens 与 inputTokens 视为不重叠的两类 token；没有缓存单价时按输入单价计。
func calculateBillingCost(u BillingUsage, r billingRates) (int64, error) {
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.CacheReadTokens < 0 || u.CacheWriteTokens < 0 {
		return 0, errors.New("token 数不能为负")
	}
	if r.InputPerMtok < 0 || r.OutputPerMtok < 0 || (r.CacheReadPerMtok != nil && *r.CacheReadPerMtok < 0) ||
		(r.CacheWritePerMtok != nil && *r.CacheWritePerMtok < 0) {
		return 0, errors.New("单价不能为负")
	}
	total := new(big.Int)
	add := func(tokens, rate int64) {
		if tokens == 0 || rate == 0 {
			return
		}
		p := new(big.Int).Mul(big.NewInt(tokens), big.NewInt(rate))
		total.Add(total, p)
	}
	add(u.InputTokens, r.InputPerMtok)
	add(u.OutputTokens, r.OutputPerMtok)
	cacheRate := r.InputPerMtok
	if r.CacheReadPerMtok != nil {
		cacheRate = *r.CacheReadPerMtok
	}
	add(u.CacheReadTokens, cacheRate)
	writeRate := r.InputPerMtok
	if r.CacheWritePerMtok != nil {
		writeRate = *r.CacheWritePerMtok
	}
	add(u.CacheWriteTokens, writeRate)
	// 除以 1e6，四舍五入到最近一微元
	total.Add(total, big.NewInt(500_000))
	total.Quo(total, big.NewInt(1_000_000))
	if !total.IsInt64() {
		return 0, errors.New("金额超出范围")
	}
	v := total.Int64()
	if v > maxBillingAmountMicros {
		return 0, errors.New("金额超出范围")
	}
	return v, nil
}

// parseBillingAmount 解析金额（最多 6 位小数），返回微元；范围与 numeric(14,6) 一致。
func parseBillingAmount(s string) (int64, error) {
	v, err := parseBillingDecimal(s, 6)
	if err != nil {
		return 0, err
	}
	if v > maxBillingAmountMicros || v < -maxBillingAmountMicros {
		return 0, errors.New("金额超出 numeric(14,6) 范围")
	}
	return v, nil
}

// parseBillingRate 解析每百万 token 单价（最多 4 位小数），返回 micros/Mtok。
func parseBillingRate(s string) (int64, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0, errors.New("单价为空")
	}
	body := strings.TrimPrefix(strings.TrimPrefix(trimmed, "-"), "+")
	if i := strings.IndexByte(body, '.'); i >= 0 && len(body)-i-1 > 4 {
		return 0, errors.New("单价最多 4 位小数")
	}
	v, err := parseBillingDecimal(trimmed, 6)
	if err != nil {
		return 0, err
	}
	if v > maxBillingRateMicros || v < -maxBillingRateMicros {
		return 0, errors.New("单价超出 numeric(12,4) 范围")
	}
	return v, nil
}

func parseBillingDecimal(s string, scale int) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("金额为空")
	}
	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	if s == "" {
		return 0, errors.New("金额格式错误")
	}
	parts := strings.SplitN(s, ".", 2)
	intPart := parts[0]
	if intPart == "" {
		intPart = "0"
	}
	frac := ""
	if len(parts) == 2 {
		frac = parts[1]
	}
	if len(frac) > scale {
		return 0, fmt.Errorf("金额最多 %d 位小数", scale)
	}
	for _, r := range intPart + frac {
		if r < '0' || r > '9' {
			return 0, errors.New("金额格式错误")
		}
	}
	whole, err := strconv.ParseInt(intPart, 10, 64)
	if err != nil {
		return 0, errors.New("金额过大")
	}
	frac = frac + strings.Repeat("0", scale-len(frac))
	fracVal, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, errors.New("金额格式错误")
	}
	pow := int64(1)
	for i := 0; i < scale; i++ {
		pow *= 10
	}
	if whole > (1<<63-1-fracVal)/pow {
		return 0, errors.New("金额过大")
	}
	v := whole*pow + fracVal
	if neg {
		v = -v
	}
	return v, nil
}

// formatBillingAmount 把微元格式化为 6 位小数文本（numeric(14,6) 的输入）。
func formatBillingAmount(micros int64) string { return formatBillingDecimal(micros, 6) }

// formatBillingRate 把 micros/Mtok 格式化为 4 位小数文本（numeric(12,4) 的输入）。
func formatBillingRate(micros int64) string { return formatBillingDecimal(micros/100, 4) }

func formatBillingDecimal(v int64, scale int) string {
	neg := v < 0
	if neg {
		v = -v
	}
	pow := int64(1)
	for i := 0; i < scale; i++ {
		pow *= 10
	}
	sign := ""
	if neg {
		sign = "-"
	}
	return fmt.Sprintf("%s%d.%0*d", sign, v/pow, scale, v%pow)
}

// billingAddAmount 在金额范围内做加法，防止 int64 溢出。
func billingAddAmount(a, b int64) (int64, error) {
	bigSum := new(big.Int).Add(big.NewInt(a), big.NewInt(b))
	if !bigSum.IsInt64() {
		return 0, errors.New("金额溢出")
	}
	sum := bigSum.Int64()
	if sum > maxBillingAmountMicros || sum < -maxBillingAmountMicros {
		return 0, errors.New("金额超出范围")
	}
	return sum, nil
}

// billingPeriodStart 返回 t 所在 UTC 自然月的月初（日期值，UTC 零点表示）。运行期请用 Service.billingPeriodOf（按平台时区）。
func billingPeriodStart(t time.Time) time.Time { return billingPeriodStartIn(t, time.UTC) }

// billingPeriodStartIn 返回 t 在 loc 时区所在自然月的月初日期（以 UTC 零点表示的日期值，用于 date 列）。
func billingPeriodStartIn(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	y, m, _ := t.In(loc).Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
}

// billingLoc 返回平台时区（server.timezone；未注入时 UTC）。
func (s *Service) billingLoc() *time.Location {
	if s.d.Location != nil {
		return s.d.Location
	}
	return time.UTC
}

// billingPeriodOf 返回 t 所在账期（平台时区自然月，ADR-196）。
func (s *Service) billingPeriodOf(t time.Time) time.Time {
	return billingPeriodStartIn(t, s.billingLoc())
}

// billingDayOf 返回 t 所在的平台时区自然日（YYYY-MM-DD；用户日限额与每日 token 配额同口径）。
func (s *Service) billingDayOf(t time.Time) string { return t.In(s.billingLoc()).Format("2006-01-02") }

// billingPeriodInstant 把账期日期值换成平台时区的月初时刻（用于按 at 范围查询 usage_record）。
func (s *Service) billingPeriodInstant(period time.Time) time.Time {
	return time.Date(period.Year(), period.Month(), 1, 0, 0, 0, 0, s.billingLoc())
}

func parseBillingPeriod(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{"2006-01", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			if t.Day() != 1 {
				return time.Time{}, errors.New("账期必须是月初（YYYY-MM 或 YYYY-MM-01）")
			}
			return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC), nil
		}
	}
	return time.Time{}, errors.New("账期格式必须是 YYYY-MM 或 YYYY-MM-01")
}

// parseBillingTimeIn 解析用量查询 / 报表 / 导出的时间边界：RFC3339 原样；YYYY-MM-DD 表示 loc（平台时区）当天零点。
func parseBillingTimeIn(s string, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return t.UTC(), nil
	}
	return parseBillingTime(s)
}

func parseBillingTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, errors.New("时间不能为空")
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, errors.New("时间格式必须是 RFC3339 或 YYYY-MM-DD")
}

func billingAmountFromDB(s string) (int64, error) {
	v, err := parseBillingAmount(s)
	if err != nil {
		return 0, fmt.Errorf("读取金额 %q: %w", s, err)
	}
	return v, nil
}

func billingPriceFromColumns(modelID, in, out, cache, cacheWrite, currency string, from time.Time, to *time.Time) (billingRates, error) {
	inRate, err := parseBillingRate(in)
	if err != nil {
		return billingRates{}, err
	}
	outRate, err := parseBillingRate(out)
	if err != nil {
		return billingRates{}, err
	}
	var cacheRate *int64
	if strings.TrimSpace(cache) != "" {
		v, err := parseBillingRate(cache)
		if err != nil {
			return billingRates{}, err
		}
		cacheRate = &v
	}
	var writeRate *int64
	if strings.TrimSpace(cacheWrite) != "" {
		v, err := parseBillingRate(cacheWrite)
		if err != nil {
			return billingRates{}, err
		}
		writeRate = &v
	}
	return billingRates{ModelID: modelID, InputPerMtok: inRate, OutputPerMtok: outRate, CacheReadPerMtok: cacheRate,
		CacheWritePerMtok: writeRate, Currency: currency, EffectiveFrom: from, EffectiveTo: to}, nil
}

// billingPriceOut 将费率转换为能力输出项。
func billingPriceOut(p billingRates) map[string]any {
	m := map[string]any{
		"modelId":       p.ModelID,
		"inputPerMtok":  json.Number(formatBillingRate(p.InputPerMtok)),
		"outputPerMtok": json.Number(formatBillingRate(p.OutputPerMtok)),
		"currency":      p.Currency,
		"effectiveFrom": p.EffectiveFrom.UTC(),
		"effectiveTo":   nil,
	}
	if p.CacheReadPerMtok != nil {
		m["cacheReadPerMtok"] = json.Number(formatBillingRate(*p.CacheReadPerMtok))
	} else {
		m["cacheReadPerMtok"] = nil
	}
	if p.CacheWritePerMtok != nil {
		m["cacheWritePerMtok"] = json.Number(formatBillingRate(*p.CacheWritePerMtok))
	} else {
		m["cacheWritePerMtok"] = nil
	}
	if p.EffectiveTo != nil {
		m["effectiveTo"] = p.EffectiveTo.UTC()
	}
	return m
}

type billingAccountOut struct {
	ID        uuid.UUID
	OwnerType string
	OwnerID   uuid.UUID
	Period    string
	Budget    int64
	Used      int64
	CarryOver int64
	UpdatedAt time.Time
}

func (a *billingAccountOut) toMap() map[string]any {
	return map[string]any{
		"id": a.ID, "ownerType": a.OwnerType, "ownerId": a.OwnerID, "period": a.Period,
		"budget": json.Number(formatBillingAmount(a.Budget)), "used": json.Number(formatBillingAmount(a.Used)),
		"carryOver": json.Number(formatBillingAmount(a.CarryOver)), "updatedAt": a.UpdatedAt.UTC(),
	}
}

func loadBillingAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (*billingAccountOut, error) {
	q := `SELECT id, owner_type, owner_id, period::text, budget::text, used::text, carry_over::text, updated_at
FROM platform.billing_account WHERE id = $1`
	if forUpdate {
		q += " FOR UPDATE"
	}
	var a billingAccountOut
	var budget, used, carry string
	if err := tx.QueryRow(ctx, q, id).Scan(&a.ID, &a.OwnerType, &a.OwnerID, &a.Period, &budget, &used, &carry, &a.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("计费账户")
		}
		return nil, err
	}
	var err error
	if a.Budget, err = billingAmountFromDB(budget); err != nil {
		return nil, err
	}
	if a.Used, err = billingAmountFromDB(used); err != nil {
		return nil, err
	}
	if a.CarryOver, err = billingAmountFromDB(carry); err != nil {
		return nil, err
	}
	return &a, nil
}

func loadBillingAccountByOwner(ctx context.Context, tx pgx.Tx, ownerType string, ownerID uuid.UUID, period time.Time, forUpdate bool) (*billingAccountOut, error) {
	q := `SELECT id, owner_type, owner_id, period::text, budget::text, used::text, carry_over::text, updated_at
FROM platform.billing_account WHERE owner_type = $1 AND owner_id = $2 AND period = $3::date`
	if forUpdate {
		q += " FOR UPDATE"
	}
	var a billingAccountOut
	var budget, used, carry string
	if err := tx.QueryRow(ctx, q, ownerType, ownerID, period.Format("2006-01-02")).Scan(&a.ID, &a.OwnerType, &a.OwnerID, &a.Period, &budget, &used, &carry, &a.UpdatedAt); err != nil {
		return nil, err
	}
	var err error
	if a.Budget, err = billingAmountFromDB(budget); err != nil {
		return nil, err
	}
	if a.Used, err = billingAmountFromDB(used); err != nil {
		return nil, err
	}
	if a.CarryOver, err = billingAmountFromDB(carry); err != nil {
		return nil, err
	}
	return &a, nil
}

func billingBudgetExceeded(reason, msg string) *contract.Error {
	e := contract.Errorf(contract.CodeBudgetExceeded, "%s", msg)
	e.Details = map[string]any{"reason": reason}
	return e
}

// 输入的金额字段用 json.Number，避免 float64 带来的精度漂移。
type billingPriceIn struct {
	ModelID           string      `json:"modelId"`
	InputPerMtok      json.Number `json:"inputPerMtok"`
	OutputPerMtok     json.Number `json:"outputPerMtok"`
	CacheReadPerMtok  json.Number `json:"cacheReadPerMtok"`
	CacheWritePerMtok json.Number `json:"cacheWritePerMtok"`
	Currency          string      `json:"currency"`
	EffectiveFrom     string      `json:"effectiveFrom"`
}

func (in *billingPriceIn) toRates() (billingRates, error) {
	modelID := strings.TrimSpace(in.ModelID)
	if modelID == "" {
		return billingRates{}, validation("modelId", reasonRequired, "modelId 不能为空")
	}
	if utf8.RuneCountInString(modelID) > 200 {
		return billingRates{}, validation("modelId", reasonInvalid, "modelId 最长 200 字符")
	}
	inRate, err := parseBillingRate(string(in.InputPerMtok))
	if err != nil || inRate < 0 {
		if err != nil {
			return billingRates{}, validation("inputPerMtok", reasonInvalid, err.Error())
		}
		return billingRates{}, validation("inputPerMtok", reasonInvalid, "inputPerMtok 不能为负")
	}
	outRate, err := parseBillingRate(string(in.OutputPerMtok))
	if err != nil || outRate < 0 {
		if err != nil {
			return billingRates{}, validation("outputPerMtok", reasonInvalid, err.Error())
		}
		return billingRates{}, validation("outputPerMtok", reasonInvalid, "outputPerMtok 不能为负")
	}
	var cacheRate *int64
	if strings.TrimSpace(string(in.CacheReadPerMtok)) != "" {
		v, err := parseBillingRate(string(in.CacheReadPerMtok))
		if err != nil {
			return billingRates{}, validation("cacheReadPerMtok", reasonInvalid, err.Error())
		}
		if v < 0 {
			return billingRates{}, validation("cacheReadPerMtok", reasonInvalid, "cacheReadPerMtok 不能为负")
		}
		cacheRate = &v
	}
	var writeRate *int64
	if strings.TrimSpace(string(in.CacheWritePerMtok)) != "" {
		v, err := parseBillingRate(string(in.CacheWritePerMtok))
		if err != nil {
			return billingRates{}, validation("cacheWritePerMtok", reasonInvalid, err.Error())
		}
		if v < 0 {
			return billingRates{}, validation("cacheWritePerMtok", reasonInvalid, "cacheWritePerMtok 不能为负")
		}
		writeRate = &v
	}
	currency := strings.ToUpper(strings.TrimSpace(in.Currency))
	if currency == "" {
		currency = "CNY"
	}
	if len(currency) != 3 || strings.Trim(currency, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return billingRates{}, validation("currency", reasonInvalid, "currency 必须是 3 位大写货币代码")
	}
	return billingRates{ModelID: modelID, InputPerMtok: inRate, OutputPerMtok: outRate, CacheReadPerMtok: cacheRate,
		CacheWritePerMtok: writeRate, Currency: currency}, nil
}

func (s *Service) billingSpecs() []contract.CapabilitySpec {
	priceProps := prop("modelId", `{"type":"string"}`) + "," +
		prop("inputPerMtok", `{"type":"number","minimum":0,"description":"每百万输入 token 的价格（currency 计）"}`) + "," +
		prop("outputPerMtok", `{"type":"number","minimum":0,"description":"每百万输出 token 的价格"}`) + "," +
		prop("cacheReadPerMtok", `{"type":["number","null"],"minimum":0,"description":"每百万缓存读取 token 的价格；空表示按输入价计"}`) + "," +
		prop("cacheWritePerMtok", `{"type":["number","null"],"minimum":0,"description":"每百万缓存写入 token 的价格；空表示按输入价计"}`) + "," +
		prop("currency", `{"type":"string","pattern":"^[A-Z]{3}$"}`) + "," +
		prop("effectiveFrom", dateTime) + "," + prop("effectiveTo", nullDateStr)
	priceOut := outSchema(priceProps, "modelId", "inputPerMtok", "outputPerMtok", "currency", "effectiveFrom")
	accountProps := prop("id", uuidType) + "," + prop("ownerType", `{"type":"string","enum":["org","department","user"]}`) + "," +
		prop("ownerId", uuidType) + "," + prop("period", `{"type":"string"}`) + "," +
		prop("budget", `{"type":"number"}`) + "," + prop("used", `{"type":"number"}`) + "," +
		prop("carryOver", `{"type":"number"}`) + "," + prop("updatedAt", dateTime)
	accountOut := outSchema(accountProps, "id", "ownerType", "ownerId", "period", "budget", "used", "carryOver", "updatedAt")
	usageItem := outSchema(prop("id", `{"type":"integer"}`)+","+prop("at", dateTime)+","+prop("userId", uuidType)+","+
		prop("departmentId", uuidType)+","+prop("taskId", uuidType)+","+prop("conversationId", uuidType)+","+prop("app", `{"type":"string"}`)+","+
		prop("purpose", `{"type":"string"}`)+","+prop("modelId", `{"type":"string"}`)+","+
		prop("inputTokens", `{"type":"integer"}`)+","+prop("outputTokens", `{"type":"integer"}`)+","+
		prop("cacheReadTokens", `{"type":"integer"}`)+","+prop("cost", `{"type":"number"}`)+","+prop("currency", `{"type":"string"}`)+","+
		prop("estimated", `{"type":"boolean"}`),
		"id", "at", "userId", "purpose", "modelId", "inputTokens", "outputTokens", "cacheReadTokens", "cost", "currency")

	priceList := querySpec("platform.billing.price.list", "查看模型价目",
		"列出模型价目区间（按模型与生效时间倒序）。价目按区间保留历史；没有生效价目的模型不能调用。",
		prop("modelId", `{"type":"string","maxLength":200}`), outSchema(`"items":{"type":"array","items":`+priceOut+`}`, "items"), s.billingPriceList,
		ex("全部价目", `{}`, ""))
	priceSet := mutationSpec("platform.billing.price.set", "设置模型价目",
		"为模型设置新的价目区间：关闭当前生效区间并开新区间（首批只支持立即生效，effectiveFrom 可选但不能晚于当前时间）；不能制造重叠区间。改价只影响之后的预扣，历史用量使用当时的快照。",
		contract.RiskHigh, false, prop("modelId", `{"type":"string","minLength":1,"maxLength":200}`)+","+
			prop("inputPerMtok", `{"type":"number","minimum":0}`)+","+prop("outputPerMtok", `{"type":"number","minimum":0}`)+","+
			prop("cacheReadPerMtok", `{"type":"number","minimum":0}`)+","+
			prop("cacheWritePerMtok", `{"type":"number","minimum":0,"description":"每百万缓存写入 token 的价格；省略表示按输入价计（ADR-281）"}`)+","+
			prop("currency", `{"type":"string","pattern":"^[A-Z]{3}$"}`)+","+
			prop("effectiveFrom", dateTime), priceOut, []string{"modelId", "inputPerMtok", "outputPerMtok"}, s.billingPriceSet,
		ex("设置示例模型价目", `{"modelId":"example-model","inputPerMtok":2,"outputPerMtok":8}`, ""))

	accountList := querySpec("platform.billing.account.list", "查看计费账户",
		"列出计费账户（组织/部门/用户 × 账期）。平台管理员可看全部；分级管理员看所辖部门；其他用户只看自己的用户账户。",
		prop("ownerType", `{"type":"string","enum":["org","department","user"]}`)+","+prop("period", `{"type":"string","pattern":"^(\\d{4}-(0[1-9]|1[0-2])|\\d{4}-(0[1-9]|1[0-2])-01)$"}`),
		outSchema(`"items":{"type":"array","items":`+accountOut+`}`, "items"), s.billingAccountList,
		ex("我的计费账户", `{}`, ""))
	accountGet := querySpec("platform.billing.account.get", "查看单个计费账户", "按账户 ID 读取一个计费账户；越权访问返回 forbidden。",
		prop("accountId", uuidType), accountOut, s.billingAccountGet,
		ex("查看示例账户", `{"accountId":"`+billingExampleAccountID+`"}`, ""))
	accountGet.Input = json.RawMessage(objSchema(prop("accountId", uuidType), "accountId"))

	setBudget := mutationSpec("platform.billing.account.set_budget", "设置预算",
		"创建或修改组织/部门/用户账户的月度预算。平台管理员可设置任意账户；分级管理员只能设置所辖部门账户且只能调低，不能超过组织预算。",
		contract.RiskHigh, false, prop("ownerType", `{"type":"string","enum":["org","department","user"]}`)+","+
			prop("ownerId", uuidType)+","+prop("period", `{"type":"string","pattern":"^(\\d{4}-(0[1-9]|1[0-2])|\\d{4}-(0[1-9]|1[0-2])-01)$"}`)+","+
			prop("budget", `{"type":"number","minimum":0}`), accountOut, []string{"ownerType", "budget"}, s.billingAccountSetBudget,
		ex("设置示例部门预算", `{"ownerType":"department","ownerId":"`+exDeptSales+`","period":"2026-12","budget":100}`, ""))
	topup := mutationSpec("platform.billing.account.topup", "账户充值",
		"为正数金额向账户追加预算并写一条 topup 资金流水。只允许平台管理员。",
		contract.RiskHigh, false, prop("accountId", uuidType)+","+prop("amount", `{"type":"number","exclusiveMinimum":0}`)+","+
			prop("note", `{"type":"string","maxLength":500}`), accountOut, []string{"accountId", "amount"}, s.billingAccountTopup,
		ex("给示例账户充值", `{"accountId":"`+billingExampleAccountID+`","amount":10,"note":"示例充值"}`, ""))
	adjust := mutationSpec("platform.billing.account.adjust", "调整预算",
		"对账户预算做正负调整并写一条 adjust 流水；调整后预算不能为负。只允许平台管理员。",
		contract.RiskHigh, false, prop("accountId", uuidType)+","+prop("amount", `{"type":"number"}`)+","+
			prop("note", `{"type":"string","maxLength":500}`), accountOut, []string{"accountId", "amount"}, s.billingAccountAdjust,
		ex("调整示例账户预算", `{"accountId":"`+billingExampleAccountID+`","amount":-5,"note":"示例调整"}`, ""))
	usageQuery := querySpec("platform.billing.usage.query", "查询用量明细",
		"按时间范围查询模型调用用量。平台管理员看全部；分级管理员看所辖部门；其他用户只看本人。返回按时间倒序的明细与下一页游标。",
		prop("userId", uuidType)+","+prop("departmentId", uuidType)+","+
			prop("purpose", usagePurposeEnum)+","+prop("modelId", `{"type":"string","maxLength":200}`)+","+usageExtraFilterProps+","+
			prop("from", dateTime)+","+prop("to", dateTime)+","+
			prop("limit", `{"type":"integer","minimum":1,"maximum":500}`)+","+prop("cursor", `{"type":"string"}`),
		outSchema(`"items":{"type":"array","items":`+usageItem+`},"nextCursor":{"type":"string"}`, "items"), s.billingUsageQuery,
		ex("查询示例时间段用量", `{"from":"2026-01-01T00:00:00Z","to":"2026-01-02T00:00:00Z"}`, ""))
	usageQuery.Input = json.RawMessage(objSchema(prop("userId", uuidType)+","+prop("departmentId", uuidType)+","+
		prop("purpose", usagePurposeEnum)+","+prop("modelId", `{"type":"string","maxLength":200}`)+","+usageExtraFilterProps+","+
		prop("from", dateTime)+","+prop("to", dateTime)+","+
		prop("limit", `{"type":"integer","minimum":1,"maximum":500}`)+","+prop("cursor", `{"type":"string"}`), "from", "to"))

	usageExport := mutationSpec("platform.billing.usage.export", "导出对账 CSV",
		"按时间范围 [from, to) 与条件导出用量明细 CSV（平台管理员）。当前平台没有通用文件存储，本能力为同步导出（偏离 10.13 的 job + fileId 方案）："+
			"时间范围 ≤ 93 天、数据行数 ≤ 10000，超过限制返回 validation_failed 且不静默截断；输出 {csv, rows, bytes, sha256}，"+
			"sha256 为 UTF-8 CSV 字节的 SHA-256。列（18 列）：id,at,userId,departmentId,taskId,conversationId,app,purpose,modelId,"+
			"inputTokens,outputTokens,cacheReadTokens,cost,reserved,currency,settled,reclaimed,requestId；按 at、id 升序稳定排序；"+
			"文本单元格以 = + - @ 开头、前导空白后为公式字符、或以制表/回车/换行开头时加单引号防公式注入；成功调用写平台审计（不保存 CSV 正文），支持 idempotency_key。",
		contract.RiskMedium, false,
		prop("from", dateTime)+","+prop("to", dateTime)+","+
			prop("userId", uuidType)+","+prop("departmentId", uuidType)+","+
			prop("purpose", usagePurposeEnum)+","+prop("modelId", `{"type":"string","maxLength":200}`)+","+
			usageExtraFilterProps,
		outSchema(prop("csv", `{"type":"string"}`)+","+prop("rows", `{"type":"integer","minimum":0}`)+","+
			prop("bytes", `{"type":"integer","minimum":0}`)+","+prop("sha256", `{"type":"string","pattern":"^[0-9a-f]{64}$"}`), "csv", "rows", "bytes", "sha256"),
		[]string{"from", "to"}, s.billingUsageExport,
		ex("导出 2026 年 12 月对账 CSV", `{"from":"2026-12-01T00:00:00Z","to":"2027-01-01T00:00:00Z"}`, ""))

	return []contract.CapabilitySpec{priceList, priceSet, accountList, accountGet, setBudget, topup, adjust, usageQuery, usageExport}
}

func (s *Service) billingPriceList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ModelID string `json:"modelId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var items []any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT model_id, input_per_mtok::text, output_per_mtok::text,
coalesce(cache_read_per_mtok::text, ''), coalesce(cache_write_per_mtok::text, ''), currency, effective_from, effective_to
FROM platform.model_price WHERE ($1 = '' OR model_id = $1) ORDER BY model_id, effective_from DESC`, strings.TrimSpace(in.ModelID))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var model, inRate, outRate, cache, cacheWrite, currency string
			var from time.Time
			var to *time.Time
			if err := rows.Scan(&model, &inRate, &outRate, &cache, &cacheWrite, &currency, &from, &to); err != nil {
				return err
			}
			p, err := billingPriceFromColumns(model, inRate, outRate, cache, cacheWrite, currency, from, to)
			if err != nil {
				return err
			}
			items = append(items, billingPriceOut(p))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []any{}
	}
	return &contract.Result{Value: map[string]any{"items": items}, Text: "模型价目"}, nil
}

func (s *Service) billingPriceSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in billingPriceIn
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	p, err := in.toRates()
	if err != nil {
		return nil, err
	}
	now := s.d.Now().UTC()
	effectiveFrom := now
	if strings.TrimSpace(in.EffectiveFrom) != "" {
		t, err := parseBillingTime(in.EffectiveFrom)
		if err != nil {
			return nil, validation("effectiveFrom", reasonInvalid, err.Error())
		}
		if t.After(now) {
			return nil, validation("effectiveFrom", reasonInvalid, "首批只支持立即生效，effectiveFrom 不能晚于当前时间")
		}
		effectiveFrom = t
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		// 同一模型的价目变更串行化，避免并发改价制造重叠区间。
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('platform.model_price:' || $1))`, p.ModelID); err != nil {
			return nil, err
		}
		var openFrom time.Time
		err := tx.QueryRow(ctx, `SELECT effective_from FROM platform.model_price
WHERE model_id = $1 AND effective_to IS NULL FOR UPDATE`, p.ModelID).Scan(&openFrom)
		switch {
		case err == nil:
			if !effectiveFrom.After(openFrom) {
				return nil, contract.Errorf(contract.CodeConflict, "模型 %s 在 %s 已有生效区间的价目，不能制造重叠区间", p.ModelID, effectiveFrom.Format(time.RFC3339))
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.model_price SET effective_to = $2
WHERE model_id = $1 AND effective_to IS NULL`, p.ModelID, effectiveFrom); err != nil {
				return nil, err
			}
		case errors.Is(err, pgx.ErrNoRows):
			var overlaps bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM platform.model_price
WHERE model_id = $1 AND (effective_to IS NULL OR effective_to > $2))`, p.ModelID, effectiveFrom).Scan(&overlaps); err != nil {
				return nil, err
			}
			if overlaps {
				return nil, contract.Errorf(contract.CodeConflict, "模型 %s 的新价目与已有价目区间重叠", p.ModelID)
			}
		default:
			return nil, err
		}
		var cache, cacheWrite any
		if p.CacheReadPerMtok != nil {
			cache = formatBillingRate(*p.CacheReadPerMtok)
		}
		if p.CacheWritePerMtok != nil {
			cacheWrite = formatBillingRate(*p.CacheWritePerMtok)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.model_price
(model_id, input_per_mtok, output_per_mtok, cache_read_per_mtok, cache_write_per_mtok, currency, effective_from, effective_to, updated_by)
VALUES ($1, $2::numeric, $3::numeric, $4::numeric, $8::numeric, $5, $6, NULL, $7)`,
			p.ModelID, formatBillingRate(p.InputPerMtok), formatBillingRate(p.OutputPerMtok), cache, p.Currency, effectiveFrom, c.Principal.UserID, cacheWrite); err != nil {
			var pe *pgconn.PgError
			if errors.As(err, &pe) && (pe.Code == "23P01" || pe.Code == "23505") {
				return nil, contract.Errorf(contract.CodeConflict, "模型 %s 的价目区间重叠", p.ModelID)
			}
			return nil, err
		}
		p.EffectiveFrom = effectiveFrom
		p.EffectiveTo = nil
		return &outcome{Value: billingPriceOut(p), Ident: map[string]any{"modelId": p.ModelID, "effectiveFrom": effectiveFrom}}, nil
	})
}

func (s *Service) billingAccountList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		OwnerType string `json:"ownerType"`
		Period    string `json:"period"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var period *time.Time
	if in.Period != "" {
		t, err := parseBillingPeriod(in.Period)
		if err != nil {
			return nil, validation("period", reasonInvalid, err.Error())
		}
		period = &t
	}
	var items []map[string]any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		sc, admin, err := billingReadScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return err
		}
		conds := []string{"1=1"}
		args := []any{}
		add := func(v any) string {
			args = append(args, v)
			return "$" + strconv.Itoa(len(args))
		}
		if in.OwnerType != "" {
			if in.OwnerType != "org" && in.OwnerType != "department" && in.OwnerType != "user" {
				return validation("ownerType", reasonInvalid, "ownerType 必须是 org、department 或 user")
			}
			conds = append(conds, "owner_type = "+add(in.OwnerType))
		}
		if period != nil {
			conds = append(conds, "period = "+add(period.Format("2006-01-02"))+"::date")
		}
		if !admin {
			if sc != nil {
				conds = append(conds, "((owner_type = 'department' AND owner_id = ANY("+add(sc.ids())+"::uuid[])) OR (owner_type = 'user' AND owner_id = "+add(c.Principal.UserID)+"))")
			} else {
				conds = append(conds, "owner_type = 'user' AND owner_id = "+add(c.Principal.UserID))
			}
		}
		rows, err := tx.Query(ctx, `SELECT id, owner_type, owner_id, period::text, budget::text, used::text, carry_over::text, updated_at
FROM platform.billing_account WHERE `+strings.Join(conds, " AND ")+` ORDER BY owner_type, owner_id, period, id`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanBillingAccount(rows)
			if err != nil {
				return err
			}
			items = append(items, a.toMap())
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []map[string]any{}
	}
	return &contract.Result{Value: map[string]any{"items": items}, Text: "计费账户"}, nil
}

func scanBillingAccount(rows pgx.Rows) (*billingAccountOut, error) {
	var a billingAccountOut
	var budget, used, carry string
	if err := rows.Scan(&a.ID, &a.OwnerType, &a.OwnerID, &a.Period, &budget, &used, &carry, &a.UpdatedAt); err != nil {
		return nil, err
	}
	var err error
	if a.Budget, err = billingAmountFromDB(budget); err != nil {
		return nil, err
	}
	if a.Used, err = billingAmountFromDB(used); err != nil {
		return nil, err
	}
	if a.CarryOver, err = billingAmountFromDB(carry); err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Service) billingAccountGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		AccountID uuid.UUID `json:"accountId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var out map[string]any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		a, err := loadBillingAccount(ctx, tx, in.AccountID, false)
		if err != nil {
			return err
		}
		sc, admin, err := billingReadScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return err
		}
		if !admin {
			ok := a.OwnerType == "user" && a.OwnerID == c.Principal.UserID
			if sc != nil && a.OwnerType == "department" {
				ok = sc.has(a.OwnerID)
			}
			if !ok {
				return contract.Errorf(contract.CodeForbidden, "无权查看该计费账户")
			}
		}
		out = a.toMap()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: out, Text: "计费账户"}, nil
}

// billingOrgIDForDeployment 把部署标识（ULID 等字符串）映射为稳定的组织账户 owner_id（UUID v5）。
// 部署只有一个组织账户，但 deployment_id 本身不是 UUID，不能直接写入 owner_id uuid 列。
func billingOrgIDForDeployment(deploymentID string) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("zeokeel:org-account:"+deploymentID))
}

func (s *Service) billingOrgOwnerID(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
	raw, err := store.GetSettingString(ctx, tx, store.SettingDeploymentID)
	if err != nil {
		return uuid.Nil, err
	}
	return billingOrgIDForDeployment(raw), nil
}

func (s *Service) billingAccountSetBudget(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		OwnerType string      `json:"ownerType"`
		OwnerID   *uuid.UUID  `json:"ownerId"`
		Period    string      `json:"period"`
		Budget    json.Number `json:"budget"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.OwnerType != "org" && in.OwnerType != "department" && in.OwnerType != "user" {
		return nil, validation("ownerType", reasonInvalid, "ownerType 必须是 org、department 或 user")
	}
	budget, err := parseBillingAmount(string(in.Budget))
	if err != nil || budget < 0 {
		return nil, validation("budget", reasonInvalid, "budget 必须是不小于 0 的金额（最多 6 位小数）")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		period := s.billingPeriodOf(s.d.Now())
		if strings.TrimSpace(in.Period) != "" {
			t, err := parseBillingPeriod(in.Period)
			if err != nil {
				return nil, validation("period", reasonInvalid, err.Error())
			}
			period = t
		}
		ownerID := uuid.Nil
		if in.OwnerID != nil {
			ownerID = *in.OwnerID
		}
		if in.OwnerType == "org" && ownerID == uuid.Nil {
			id, err := s.billingOrgOwnerID(ctx, tx)
			if err != nil {
				return nil, err
			}
			ownerID = id
		}
		if ownerID == uuid.Nil {
			return nil, validation("ownerId", reasonRequired, "部门与用户账户必须提供 ownerId")
		}
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		if !admin {
			if sc == nil {
				return nil, contract.Errorf(contract.CodeForbidden, "无权设置预算")
			}
			if in.OwnerType != "department" || !sc.has(ownerID) {
				return nil, contract.Errorf(contract.CodeForbidden, "分级管理员只能设置所辖部门的预算")
			}
			existing, err := loadBillingAccountByOwner(ctx, tx, "department", ownerID, period, true)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
			if existing != nil && budget > existing.Budget {
				return nil, contract.Errorf(contract.CodeForbidden, "分级管理员只能调低部门预算，不能调高")
			}
			orgID, err := s.billingOrgOwnerID(ctx, tx)
			if err != nil {
				return nil, err
			}
			orgAcct, err := loadBillingAccountByOwner(ctx, tx, "org", orgID, period, false)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
			// 组织可用额度 = budget + carry_over（可结转余额）；部门预算不能超过它。
			// 组织目标账期账户尚未开启时无法校验上限：拒绝 org_admin 设置部门预算，避免月初绕过（审计 H1）。
			if orgAcct == nil {
				return nil, contract.Errorf(contract.CodeForbidden, "组织账期账户尚未开启，暂不能设置部门预算")
			}
			if budget > billingAvailableMicros("org", orgAcct.Budget, orgAcct.CarryOver) {
				return nil, contract.Errorf(contract.CodeForbidden, "部门预算不能超过组织预算（含结转余额）")
			}
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx, `INSERT INTO platform.billing_account
(id, owner_type, owner_id, period, budget, used, carry_over, updated_at)
VALUES ($1, $2, $3, $4::date, $5::numeric, 0, 0, $6)
ON CONFLICT (owner_type, owner_id, period) DO UPDATE SET budget = EXCLUDED.budget, updated_at = EXCLUDED.updated_at
RETURNING id`, s.d.NewID(), in.OwnerType, ownerID, period.Format("2006-01-02"), formatBillingAmount(budget), s.d.Now()).Scan(&id)
		if err != nil {
			return nil, err
		}
		a, err := loadBillingAccount(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: a.toMap(), Ident: map[string]any{"id": a.ID}}, nil
	})
}

func (s *Service) billingAccountTopup(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.billingAccountFundChange(ctx, c, true)
}

func (s *Service) billingAccountAdjust(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.billingAccountFundChange(ctx, c, false)
}

func (s *Service) billingAccountFundChange(ctx context.Context, c *contract.Call, topup bool) (*contract.Result, error) {
	var in struct {
		AccountID uuid.UUID   `json:"accountId"`
		Amount    json.Number `json:"amount"`
		Note      string      `json:"note"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	amount, err := parseBillingAmount(string(in.Amount))
	if err != nil {
		return nil, validation("amount", reasonInvalid, "amount 必须是最多 6 位小数的金额")
	}
	if topup && amount <= 0 {
		return nil, validation("amount", reasonInvalid, "充值金额必须大于 0")
	}
	if !topup && amount == 0 {
		return nil, validation("amount", reasonInvalid, "调整金额不能为 0")
	}
	kind := "adjust"
	if topup {
		kind = "topup"
	}
	note := strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(note) > 500 {
		return nil, validation("note", reasonInvalid, "note 最长 500 字符")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		a, err := loadBillingAccount(ctx, tx, in.AccountID, true)
		if err != nil {
			return nil, err
		}
		newBudget, err := billingAddAmount(a.Budget, amount)
		if err != nil || newBudget < 0 {
			return nil, validation("amount", reasonInvalid, "调整后预算不能为负或超出范围")
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.billing_account SET budget = $2::numeric, updated_at = $3 WHERE id = $1`,
			a.ID, formatBillingAmount(newBudget), s.d.Now()); err != nil {
			return nil, err
		}
		var noteArg any
		if note != "" {
			noteArg = note
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.billing_ledger (at, account_id, kind, amount, note, actor)
VALUES ($1, $2, $3, $4::numeric, $5, $6)`, s.d.Now(), a.ID, kind, formatBillingAmount(amount), noteArg, c.Principal.UserID); err != nil {
			return nil, err
		}
		updated, err := loadBillingAccount(ctx, tx, a.ID, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: updated.toMap(), Ident: map[string]any{"id": updated.ID}}, nil
	})
}

func (s *Service) billingUsageQuery(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID       *uuid.UUID `json:"userId"`
		DepartmentID *uuid.UUID `json:"departmentId"`
		Purpose      string     `json:"purpose"`
		ModelID      string     `json:"modelId"`
		From         string     `json:"from"`
		To           string     `json:"to"`
		Limit        int        `json:"limit"`
		Cursor       string     `json:"cursor"`
		// ADR-211：应用与含下级部门筛选
		App             string `json:"app"`
		IncludeChildren bool   `json:"includeChildren"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	from, err := parseBillingTimeIn(in.From, s.billingLoc())
	if err != nil {
		return nil, validation("from", reasonInvalid, err.Error())
	}
	to, err := parseBillingTimeIn(in.To, s.billingLoc())
	if err != nil {
		return nil, validation("to", reasonInvalid, err.Error())
	}
	if !to.After(from) {
		return nil, validation("to", reasonInvalid, "to 必须晚于 from")
	}
	if err := validUsagePurpose(in.Purpose); err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit == 0 {
		limit = 100
	}
	if limit < 1 || limit > 500 {
		return nil, validation("limit", reasonInvalid, "limit 必须在 1–500 之间")
	}
	var cursorID int64
	var cursorAt time.Time
	if in.Cursor != "" {
		atPart, idPart, ok := strings.Cut(in.Cursor, ":")
		if !ok {
			return nil, validation("cursor", reasonInvalid, "cursor 无效")
		}
		nano, err1 := strconv.ParseInt(atPart, 10, 64)
		id, err2 := strconv.ParseInt(idPart, 10, 64)
		if err1 != nil || err2 != nil || id <= 0 {
			return nil, validation("cursor", reasonInvalid, "cursor 无效")
		}
		cursorAt = time.Unix(0, nano).UTC()
		cursorID = id
	}
	var items []map[string]any
	var nextCursor string
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		conds := []string{"at >= $1", "at < $2"}
		args := []any{from, to}
		add := func(v any) string {
			args = append(args, v)
			return "$" + strconv.Itoa(len(args))
		}
		// 筛选与可见范围（平台管理员全部 / 分级管理员所辖部门 + 本人 / 其他用户本人）与 usage.summary 共用（billing_report.go）
		scoped, err := usageScopeConds(ctx, tx, c.Principal.UserID, usageFilter{UserID: in.UserID, DepartmentID: in.DepartmentID,
			IncludeChildren: in.IncludeChildren, Purpose: in.Purpose, ModelID: in.ModelID, App: strings.TrimSpace(in.App)}, add)
		if err != nil {
			return err
		}
		conds = append(conds, scoped...)
		if cursorID > 0 {
			atArg := add(cursorAt)
			idArg := add(cursorID)
			conds = append(conds, "(at < "+atArg+" OR (at = "+atArg+" AND id < "+idArg+"))")
		}
		args = append(args, limit+1)
		q := `SELECT id, at, user_id, department_id, task_id, conversation_id, app, purpose, model_id,
input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost::text, currency, estimated
FROM platform.usage_record WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY at DESC, id DESC LIMIT $` + strconv.Itoa(len(args))
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		count := 0
		var lastID int64
		var lastAt time.Time
		hasMore := false
		for rows.Next() {
			count++
			if count > limit {
				hasMore = true
				break
			}
			var id int64
			var at time.Time
			var userID uuid.UUID
			var deptID, taskID, convID *uuid.UUID
			var app *string
			var purpose, model, costText, currency string
			var inTok, outTok, cacheTok, cacheWriteTok int64
			var estimated bool
			if err := rows.Scan(&id, &at, &userID, &deptID, &taskID, &convID, &app, &purpose, &model,
				&inTok, &outTok, &cacheTok, &cacheWriteTok, &costText, &currency, &estimated); err != nil {
				return err
			}
			cost, err := billingAmountFromDB(costText)
			if err != nil {
				return err
			}
			item := map[string]any{"id": id, "at": at.UTC(), "userId": userID, "purpose": purpose, "modelId": model,
				"inputTokens": inTok, "outputTokens": outTok, "cacheReadTokens": cacheTok, "cacheWriteTokens": cacheWriteTok,
				"cost": json.Number(formatBillingAmount(cost)), "currency": currency}
			if deptID != nil {
				item["departmentId"] = *deptID
			}
			if taskID != nil {
				item["taskId"] = *taskID
			}
			if convID != nil {
				item["conversationId"] = *convID
			}
			if app != nil {
				item["app"] = *app
			}
			if estimated { // ADR-197：按字节估算的用量，界面标「估算」
				item["estimated"] = true
			}
			items = append(items, item)
			lastID = id
			lastAt = at.UTC()
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if hasMore {
			nextCursor = strconv.FormatInt(lastAt.UnixNano(), 10) + ":" + strconv.FormatInt(lastID, 10)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []map[string]any{}
	}
	out := map[string]any{"items": items}
	if nextCursor != "" {
		out["nextCursor"] = nextCursor
	}
	return &contract.Result{Value: out, Text: "用量明细"}, nil
}

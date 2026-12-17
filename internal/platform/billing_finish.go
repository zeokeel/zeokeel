package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 计费收尾（第 20.5、10.13、8.11.1 节）：对账 CSV 导出、月初账期与 carry_over、超时预扣回收、预扣拒绝审计。
//
// 设计要点：
//   - usage.export 当前为**同步 CSV**（10.13 原定 job + fileId 的偏离）：平台没有通用文件存储，附件存储按应用隔离
//     （app_<key>_sys.files、fileId 形如 <应用 key>/<文件 ID>），对账导出没有应用可挂；platform.job.result 约定 ≤ 1 MB，
//     也不适合作为文件存储。因此按同步导出实现，以时间范围（≤ 93 天）与行数（≤ 10000）限制响应大小，超限明确报错不截断。
//   - 账期与结转：只对 org 账户结转；新账期 org 行 budget 不自动复制（由 carry_over 承接上期余额，新资金走 topup/adjust/set_budget），
//     部门/用户新账期复制上期 budget、carry_over 恒为 0。预扣、透支判定与 80% 告警把 org 的 carry_over 计入可用额度
//     （budget + carry_over），否则可结转余额无法使用。
//   - 超时回收：usage_record 行锁定后按 org → department → user 固定顺序回滚三层账户与日限额；置 settled=true、cost=0，
//     并在 price_snapshot 写 reclaimed/reclaimedAt 标记，同事务写 platform.audit（platform.billing.reclaim）。
//   - 预扣拒绝审计：BillingReserve 的预算/日限额拒绝不能写进调用方事务（调用方回滚会丢弃），因此失败路径用独立事务
//     （s.d.DB，带短超时）写 platform.audit（capability_id = platform.billing.reserve，outcome = denied）。

const (
	// MaxBillingUsageExportRows 是同步对账导出一次返回的最大数据行数（不含表头）；超过时报错而非截断。
	MaxBillingUsageExportRows = 10_000
	// MaxBillingUsageExportRange 是同步对账导出的最大时间范围（93 天，覆盖整月/整季对账）。
	MaxBillingUsageExportRange = 93 * 24 * time.Hour

	// billingUsageExportHeader 是对账 CSV 的固定表头（18 列）。
	billingUsageExportHeader = "id,at,userId,departmentId,taskId,conversationId,app,purpose,modelId," +
		"inputTokens,outputTokens,cacheReadTokens,cost,reserved,currency,settled,reclaimed,requestId"
	// billingExportAtLayout 是 CSV 中 at 列的固定 UTC 格式（微秒精度，与 PG timestamptz 一致，便于稳定排序与对账）。
	billingExportAtLayout = "2006-01-02T15:04:05.000000Z"

	// billingAuditReserve 是预扣被拒时的审计 capability_id（outcome = denied）；
	// billingAuditReclaim 是超时预扣回收的审计 capability_id（outcome = ok）；
	// billingAuditOverdraft 是结算超额时的审计 capability_id（outcome = ok，20.5.3）。
	billingAuditReserve   = "platform.billing.reserve"
	billingAuditReclaim   = "platform.billing.reclaim"
	billingAuditOverdraft = "platform.billing.overdraft"
	// auditDenied 是审计的拒绝结果（platform.audit.outcome 枚举之一；成功为 auditOK）。
	auditDenied = "denied"

	// billingReserveAuditTimeout 是预扣拒绝审计独立事务的超时：
	// 失败路径在调用方事务持有连接时另开事务写审计；超时避免连接池被全部占满时无限等待（审计失败会记错误日志，不掩盖预算拒绝）。
	billingReserveAuditTimeout = 5 * time.Second
)

// billingCSVField 对写入对账 CSV 的单个单元格做公式注入防护：以 = + - @ 开头，或以空白/制表符/回车/换行开头且
// 去掉前导空白后仍以公式字符开头的文本，前面加单引号（Excel/表格软件不会当公式执行）；其余值原样返回。
// 逗号、引号与换行由 encoding/csv 负责转义与引用。
func billingCSVField(s string) string {
	if s == "" {
		return s
	}
	if trimmed := strings.TrimLeft(s, " \t\r\n"); trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@':
			return "'" + s
		}
	}
	switch s[0] {
	case '\t', '\r', '\n':
		return "'" + s
	}
	return s
}

func billingCSVFields(row []string) []string {
	out := make([]string, len(row))
	for i, v := range row {
		out[i] = billingCSVField(v)
	}
	return out
}

func billingUUIDPtr(p *uuid.UUID) string {
	if p == nil {
		return ""
	}
	return p.String()
}

func billingStrPtr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// billingUsageExport 实现 platform.billing.usage.export：同步对账 CSV（平台管理员；范围/过滤；稳定排序；审计；幂等）。
func (s *Service) billingUsageExport(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if c.Principal == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	// 8.11.1 / 10.13：对账导出仅 platform_admin；Authorizer 默认拒绝未登记平台能力，这里再显式校验一次（纵深防御）。
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	if !admin {
		return nil, contract.Errorf(contract.CodeForbidden, "仅平台管理员可以导出对账 CSV")
	}
	var in struct {
		UserID       *uuid.UUID `json:"userId"`
		DepartmentID *uuid.UUID `json:"departmentId"`
		Purpose      string     `json:"purpose"`
		ModelID      string     `json:"modelId"`
		From         string     `json:"from"`
		To           string     `json:"to"`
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
	if to.Sub(from) > MaxBillingUsageExportRange {
		return nil, validation("to", reasonInvalid, "导出时间范围不能超过 93 天，请缩小时间范围后分次导出")
	}
	if err := validUsagePurpose(in.Purpose); err != nil {
		return nil, err
	}
	modelID := strings.TrimSpace(in.ModelID)

	type exportSummary struct {
		From  string `json:"from"`
		To    string `json:"to"`
		Rows  int    `json:"rows"`
		Bytes int    `json:"bytes"`
		SHA   string `json:"sha256"`
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		conds := []string{"at >= $1", "at < $2"}
		args := []any{from, to}
		add := func(v any) string {
			args = append(args, v)
			return "$" + strconv.Itoa(len(args))
		}
		// 与 usage.query / usage.summary 共用筛选（调用者已校验为平台管理员，范围即全部）
		scoped, err := usageScopeConds(ctx, tx, c.Principal.UserID, usageFilter{UserID: in.UserID, DepartmentID: in.DepartmentID,
			IncludeChildren: in.IncludeChildren, Purpose: in.Purpose, ModelID: modelID, App: strings.TrimSpace(in.App)}, add)
		if err != nil {
			return nil, err
		}
		conds = append(conds, scoped...)
		args = append(args, MaxBillingUsageExportRows+1)
		q := `SELECT id, at, user_id, department_id, task_id, conversation_id, app, purpose, model_id,
input_tokens, output_tokens, cache_read_tokens, cost::text, reserved::text, currency, settled,
COALESCE((price_snapshot->>'reclaimed') = 'true', false), request_id
FROM platform.usage_record WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY at ASC, id ASC LIMIT $` + strconv.Itoa(len(args))
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return nil, fmt.Errorf("查询导出用量: %w", err)
		}
		defer rows.Close()

		var buf bytes.Buffer
		w := csv.NewWriter(&buf)
		if err := w.Write(strings.Split(billingUsageExportHeader, ",")); err != nil {
			return nil, fmt.Errorf("写 CSV 表头: %w", err)
		}
		count := 0
		for rows.Next() {
			count++
			if count > MaxBillingUsageExportRows {
				e := validation("to", reasonInvalid, fmt.Sprintf("导出结果超过 %d 行上限，请缩小时间范围或增加筛选条件（如 userId、departmentId、modelId）后重试", MaxBillingUsageExportRows))
				e.Details = map[string]any{"maxRows": MaxBillingUsageExportRows, "rows": MaxBillingUsageExportRows + 1}
				return nil, e
			}
			var id int64
			var at time.Time
			var userID uuid.UUID
			var deptID, taskID, convID *uuid.UUID
			var app, reqID *string
			var purpose, model, costText, reservedText, currency string
			var inTok, outTok, cacheTok int64
			var settled, reclaimed bool
			if err := rows.Scan(&id, &at, &userID, &deptID, &taskID, &convID, &app, &purpose, &model,
				&inTok, &outTok, &cacheTok, &costText, &reservedText, &currency, &settled, &reclaimed, &reqID); err != nil {
				return nil, err
			}
			cost, err := billingAmountFromDB(costText)
			if err != nil {
				return nil, err
			}
			reserved, err := billingAmountFromDB(reservedText)
			if err != nil {
				return nil, err
			}
			row := []string{
				strconv.FormatInt(id, 10),
				at.UTC().Format(billingExportAtLayout),
				userID.String(),
				billingUUIDPtr(deptID),
				billingUUIDPtr(taskID),
				billingUUIDPtr(convID),
				billingStrPtr(app),
				purpose,
				model,
				strconv.FormatInt(inTok, 10),
				strconv.FormatInt(outTok, 10),
				strconv.FormatInt(cacheTok, 10),
				formatBillingAmount(cost),
				formatBillingAmount(reserved),
				currency,
				strconv.FormatBool(settled),
				strconv.FormatBool(reclaimed),
				billingStrPtr(reqID),
			}
			if err := w.Write(billingCSVFields(row)); err != nil {
				return nil, fmt.Errorf("写 CSV 行: %w", err)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return nil, fmt.Errorf("写 CSV: %w", err)
		}
		csvText := buf.String()
		sum := sha256.Sum256([]byte(csvText))
		value := map[string]any{
			"csv":    csvText,
			"rows":   count,
			"bytes":  len(csvText),
			"sha256": hex.EncodeToString(sum[:]),
		}
		// 审计只保存摘要（不保存 CSV 正文）：result_summary = {from, to, rows, bytes, sha256}。
		summary := exportSummary{From: from.Format(time.RFC3339Nano), To: to.Format(time.RFC3339Nano), Rows: count, Bytes: len(csvText), SHA: value["sha256"].(string)}
		return &outcome{
			Value:   value,
			Ident:   value, // 幂等重放返回完整结果（含 CSV）
			Summary: summary,
		}, nil
	})
}

// ---- 月初账期与 carry_over（第 20.5.4 节） ----

// BillingPeriodOpenResult 是开启一个账期并执行结转的结果（幂等：已开启/已结转的账户不计入计数）。
type BillingPeriodOpenResult struct {
	Period             string `json:"period"`             // 目标账期（月初 YYYY-MM-DD，UTC）
	OrgAccounts        int    `json:"orgAccounts"`        // 本次应用了结转的组织账户数
	DepartmentAccounts int    `json:"departmentAccounts"` // 本次新建的部门账期行数
	UserAccounts       int    `json:"userAccounts"`       // 本次新建的用户账期行数
	CarryOverMicros    int64  `json:"carryOverMicros"`    // 本次结转金额合计（微元）
	LedgerEntries      int    `json:"ledgerEntries"`      // 本次写入的 carry_over 流水数
}

// billingPrevPeriod 返回 p 所在账期的上一个账期（UTC 月初）。
func billingPrevPeriod(p time.Time) time.Time { return billingPeriodStart(p).AddDate(0, -1, 0) }

// billingAvailableMicros 返回账户的可用额度（微元）：组织账户为 budget + carry_over（可结转余额）；
// 部门与用户账户的 carry_over 恒为 0，只看 budget。
func billingAvailableMicros(ownerType string, budget, carryOver int64) int64 {
	if ownerType == "org" {
		return budget + carryOver
	}
	return budget
}

// computeBillingCarryOver 计算月初结转金额（微元）：
//
//	carry_over = min(cap, max(0, 上期 budget + 上期 carry_over - 上期 used))
//
// cap 取 platform.setting 的 billing.carry_over_limit（0 = 不结转）；上期超支或 cap 为负时返回 0。
func computeBillingCarryOver(prevBudget, prevCarryOver, prevUsed, capAmount int64) int64 {
	remaining := prevBudget + prevCarryOver - prevUsed
	if remaining <= 0 || capAmount <= 0 {
		return 0
	}
	if remaining > capAmount {
		return capAmount
	}
	return remaining
}

// ErrBillingPeriodNotReady 表示上一账期仍有未结算用量，暂缓开启新账期与结转（等待结算/超时回收后重试），
// 避免把未结算预扣冻结进错误的 carry_over 且无法再修正（ADR-169 审计修订 / 审计 B2）。
var ErrBillingPeriodNotReady = errors.New("上一账期仍有未结算用量，暂缓开启新账期并结转")

// errBillingRowData 标记确定性的「行数据不可回收」错误（如预扣金额为负/无法解析）；只有这类错误才隔离坏行。
// 账户锁/更新/审计/DB 暂态错误属于系统性失败：必须返回并重试，不能把合法预扣静默置为 settled/cost=0（审计 B3-H）。
var errBillingRowData = errors.New("计费行数据不可回收")

// errBillingLayerSkipped 表示该层在预扣时就没有占用账户（不限额层，ADR-196），回收时直接跳过、不算缺失。
var errBillingLayerSkipped = errors.New("该层未占用计费账户")

// OpenBillingPeriod 开启指定账期（缺省平台时区当前自然月）并执行结转，可由维护任务重复调用（幂等）。
// 预扣时已按需懒开通当期账户（ensureBillingPeriodAccount，ADR-196），本函数负责定稿组织结转与补齐未发生调用的账户：
//   - 对上一账期的每个 org 账户：新账期行 budget 复制上期（ADR-196；此前为 0），
//     carry_over = min(cap, max(0, 上期 budget + 上期 carry_over - 上期 used))，写 billing_ledger(kind='carry_over')。
//     若新账期行已被管理员预置预算，保留其 budget，只补 carry_over；carry_over 流水已存在则跳过（幂等）。
//   - 对上一账期的每个 department / user 账户：新建新账期行，budget 复制上期 budget、used=0、carry_over=0；
//     目标账期已有行（如管理员预置）时不覆盖 budget。
//   - 部门/用户账户若存在非 0 的 carry_over，归零（恒为 0）。
//
// 上一账期账户按 org → department → user、owner_id 顺序加锁，与预扣/结算的固定锁顺序一致；无待办时先只读检查直接返回。
func (s *Service) OpenBillingPeriod(ctx context.Context, period time.Time) (BillingPeriodOpenResult, error) {
	now := s.d.Now().UTC()
	// 缺省为平台时区（server.timezone）的当前自然月；显式传入的 period 视为账期日期值（月初）。
	target := billingPeriodStart(period)
	if period.IsZero() {
		target = s.billingPeriodOf(now)
	}
	prev := billingPrevPeriod(target)
	prevStr, targetStr := prev.Format("2006-01-02"), target.Format("2006-01-02")
	res := BillingPeriodOpenResult{Period: targetStr}

	// 快速检查：是否还有上期账户缺少新账期行，或 org 账户缺少 carry_over 流水（已结转标记）。
	// 维护任务周期执行，稳态下这里直接返回，不获取任何行锁。
	var pending int
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT
  (SELECT count(*) FROM platform.billing_account p
   LEFT JOIN platform.billing_account n ON n.owner_type = p.owner_type AND n.owner_id = p.owner_id AND n.period = $2::date
   WHERE p.period = $1::date
     AND (n.id IS NULL
          OR (p.owner_type = 'org' AND NOT EXISTS (
                SELECT 1 FROM platform.billing_ledger l WHERE l.account_id = n.id AND l.kind = 'carry_over'))
          OR (p.owner_type <> 'org' AND n.carry_over <> 0)))
  + (SELECT count(*) FROM platform.billing_account t
     WHERE t.period = $2::date AND t.owner_type <> 'org' AND t.carry_over <> 0)`,
			prevStr, targetStr).Scan(&pending)
	})
	if err != nil {
		return res, fmt.Errorf("检查待开启账期: %w", err)
	}
	if pending == 0 {
		return res, nil
	}
	// 上一账期仍有未结算用量（含月末最后一小时尚未超过回收阈值的预扣）时不得结转：否则 carry_over 被冻结后
	// 迟到结算/超时回收会改变上期 used，而 carry_over 流水已存在导致永远无法重算（审计 B2）。
	var unsettled int
	err = store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		// 显式按平台时区的月初时刻比较（账期按 server.timezone 自然月，ADR-196）：不依赖数据库会话 TimeZone（审计 M7）。
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.usage_record
WHERE settled = false AND at >= $1 AND at < $2`, s.billingPeriodInstant(prev), s.billingPeriodInstant(target)).Scan(&unsettled)
	})
	if err != nil {
		return res, fmt.Errorf("检查上一账期未结算用量: %w", err)
	}
	if unsettled > 0 {
		return res, fmt.Errorf("%w（上一账期尚有 %d 条未结算用量）", ErrBillingPeriodNotReady, unsettled)
	}

	type prevAccount struct {
		ownerType string
		ownerID   uuid.UUID
		budget    int64
		carry     int64
		used      int64
	}
	err = store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{
		UserID: contract.SystemUserID.String(), RequestID: s.d.NewID().String(),
	}}, func(ctx context.Context, tx pgx.Tx) error {
		capAmount, err := billingSettingAmount(ctx, tx, SettingBillingCarryOverLimit)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT owner_type, owner_id, budget::text, used::text, carry_over::text
FROM platform.billing_account WHERE period = $1::date
ORDER BY CASE owner_type WHEN 'org' THEN 0 WHEN 'department' THEN 1 ELSE 2 END, owner_id
FOR UPDATE`, prevStr)
		if err != nil {
			return fmt.Errorf("读取上期账户: %w", err)
		}
		var prevs []prevAccount
		for rows.Next() {
			var p prevAccount
			var budget, used, carry string
			if err := rows.Scan(&p.ownerType, &p.ownerID, &budget, &used, &carry); err != nil {
				rows.Close()
				return err
			}
			if p.budget, err = billingAmountFromDB(budget); err != nil {
				rows.Close()
				return err
			}
			if p.used, err = billingAmountFromDB(used); err != nil {
				rows.Close()
				return err
			}
			if p.carry, err = billingAmountFromDB(carry); err != nil {
				rows.Close()
				return err
			}
			prevs = append(prevs, p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		for _, p := range prevs {
			switch p.ownerType {
			case "org":
				carry := computeBillingCarryOver(p.budget, p.carry, p.used, capAmount)
				// 组织月预算延续上期（ADR-196：不允许新账期因预算为 0 出现空窗）；已由预扣懒开通或管理员预置的行不覆盖 budget。
				if _, err := tx.Exec(ctx, `INSERT INTO platform.billing_account (id, owner_type, owner_id, period, budget, used, carry_over, updated_at)
VALUES ($1, 'org', $2, $3::date, $5::numeric, 0, 0, $4)
ON CONFLICT (owner_type, owner_id, period) DO NOTHING`, s.d.NewID(), p.ownerID, targetStr, now, formatBillingAmount(p.budget)); err != nil {
					return fmt.Errorf("创建组织新账期: %w", err)
				}
				var acctID uuid.UUID
				if err := tx.QueryRow(ctx, `SELECT id FROM platform.billing_account
WHERE owner_type = 'org' AND owner_id = $1 AND period = $2::date FOR UPDATE`, p.ownerID, targetStr).Scan(&acctID); err != nil {
					return fmt.Errorf("锁定组织新账期: %w", err)
				}
				var applied bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM platform.billing_ledger WHERE account_id = $1 AND kind = 'carry_over')`, acctID).Scan(&applied); err != nil {
					return err
				}
				if applied {
					continue
				}
				// 新行首次创建时 carry_over 先置 0，统一在这里写入（已预置预算的既有行同样只改 carry_over，不动 budget/used）。
				if _, err := tx.Exec(ctx, `UPDATE platform.billing_account SET carry_over = $2::numeric, updated_at = $3 WHERE id = $1`,
					acctID, formatBillingAmount(carry), now); err != nil {
					return fmt.Errorf("写入组织结转: %w", err)
				}
				note := fmt.Sprintf("期初结转 %s → %s", prevStr[:7], targetStr[:7])
				if _, err := tx.Exec(ctx, `INSERT INTO platform.billing_ledger (at, account_id, kind, amount, note, actor)
VALUES ($1, $2, 'carry_over', $3::numeric, $4, $5)`, now, acctID, formatBillingAmount(carry), note, contract.SystemUserID); err != nil {
					return fmt.Errorf("写 carry_over 流水: %w", err)
				}
				res.OrgAccounts++
				res.CarryOverMicros += carry
				res.LedgerEntries++
			case "department", "user":
				// 复制上期 budget（月度预算延续）；目标账期已有行（预置预算）时不覆盖。
				tag, err := tx.Exec(ctx, `INSERT INTO platform.billing_account (id, owner_type, owner_id, period, budget, used, carry_over, updated_at)
VALUES ($1, $2, $3, $4::date, $5::numeric, 0, 0, $6)
ON CONFLICT (owner_type, owner_id, period) DO NOTHING`, s.d.NewID(), p.ownerType, p.ownerID, targetStr, formatBillingAmount(p.budget), now)
				if err != nil {
					return fmt.Errorf("创建%s新账期: %w", p.ownerType, err)
				}
				if tag.RowsAffected() > 0 {
					if p.ownerType == "department" {
						res.DepartmentAccounts++
					} else {
						res.UserAccounts++
					}
				}
			}
		}
		// 部门与用户账户的 carry_over 恒为 0（新账期行即使已有数据异常也归零）。
		if _, err := tx.Exec(ctx, `UPDATE platform.billing_account SET carry_over = 0, updated_at = $2
WHERE period = $1::date AND owner_type <> 'org' AND carry_over <> 0`, targetStr, now); err != nil {
			return fmt.Errorf("归零部门/用户结转: %w", err)
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	return res, nil
}

// ---- 超时预扣回收（第 20.5.3、20.5.6 节） ----

const (
	// BillingReservationTimeout 是预扣行超过多久仍未结算即视为超时（默认 1 小时；模型调用总超时上限为 30 分钟）。
	BillingReservationTimeout = time.Hour
	// billingReclaimBatch 是每次候选查询的批大小（逐行独立事务回收，避免长事务与大批量行锁）。
	billingReclaimBatch = 500
)

// BillingReclaimResult 是一次超时预扣回收的结果。
type BillingReclaimResult struct {
	Reclaimed      int     `json:"reclaimed"`                // 本次回收的预扣行数
	AmountMicros   int64   `json:"amountMicros"`             // 本次回滚的预扣金额合计（微元）
	UsageRecordIDs []int64 `json:"usageRecordIds,omitempty"` // 本次回收的 usage_record.id
	Quarantined    int     `json:"quarantined"`              // 本次隔离的坏数据行数（settled=true + quarantined 标记，不再阻塞后续回收/开账期）
	QuarantinedIDs []int64 `json:"quarantinedIds,omitempty"` // 本次隔离的 usage_record.id
}

// billingSnapshotReclaimed 报告 price_snapshot 是否带超时回收标记（reclaimed=true）。
func billingSnapshotReclaimed(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	var snap struct {
		Reclaimed bool `json:"reclaimed"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return false
	}
	return snap.Reclaimed
}

// billingExpiredReservationIDs 返回 settled=false、超过阈值且未带回收标记的 usage_record.id（按 id 升序，最多 limit 条）。
func (s *Service) billingExpiredReservationIDs(ctx context.Context, cutoff time.Time, afterID int64, limit int) ([]int64, error) {
	var ids []int64
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM platform.usage_record
WHERE settled = false AND at < $1 AND id > $2 AND COALESCE((price_snapshot->>'reclaimed') = 'true', false) = false
ORDER BY id ASC LIMIT $3`, cutoff, afterID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// reclaimBillingReservation 在独立事务中回收一条超时预扣：锁 usage_record（与结算同序）→ 复核未结算且已超时 →
// 按 org → department → user 固定顺序锁定并回滚三层账户 used（GREATEST 防负）→ 回滚日限额 →
// 置 settled=true、cost=0 并在 price_snapshot 写 reclaimed/reclaimedAt → 同事务写 platform.audit（platform.billing.reclaim）。
// 与 BillingSettle 通过 usage_record 行锁串行化：谁先取得行锁谁生效；结算先到则本函数跳过，回收先到则迟到结算返回 conflict。
// 返回 (是否回收, 回收金额, error)；重复调用幂等（已 settled 或已标记时返回 false）。
func (s *Service) reclaimBillingReservation(ctx context.Context, recordID int64, cutoff, now time.Time) (bool, int64, error) {
	var reclaimed bool
	var amount int64
	session := store.Session{UserID: contract.SystemUserID.String(), RequestID: s.d.NewID().String()}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: session}, func(ctx context.Context, tx pgx.Tx) error {
		var at time.Time
		var userID uuid.UUID
		var deptID *uuid.UUID
		var reservedText string
		var settled, marked bool
		var snapRaw []byte
		err := tx.QueryRow(ctx, `SELECT at, user_id, department_id, reserved::text, settled,
  COALESCE((price_snapshot->>'reclaimed') = 'true', false), price_snapshot
FROM platform.usage_record WHERE id = $1 FOR UPDATE`, recordID).Scan(&at, &userID, &deptID, &reservedText, &settled, &marked, &snapRaw)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if settled || marked || !at.Before(cutoff) {
			return nil // 已结算 / 已回收 / 尚未超过阈值
		}
		reserved, err := parseBillingAmount(reservedText)
		if err != nil {
			return fmt.Errorf("%w: 解析预扣金额: %v", errBillingRowData, err)
		}
		if reserved < 0 {
			return fmt.Errorf("%w: 预扣金额不能为负: %s", errBillingRowData, reservedText)
		}
		period := billingPeriodStart(at)
		// 新预扣行（ADR-196）按快照记录的账户 ID 回滚：没有记录的层（不限额）不回滚，也不算缺失。
		meta := parseBillingReserveMeta(snapRaw)
		orgID, err := s.billingOrgOwnerID(ctx, tx)
		if err != nil {
			if meta.Enforced == nil {
				return err
			}
			orgID = uuid.Nil
		}
		// 固定锁顺序：org → department → user（与 BillingReserve / BillingSettle 一致，避免死锁）。
		// 账户缺失（如历史/手工数据被清理）时不阻塞整批回收：跳过缺失层并在审计中记录 missingAccounts；
		// 正常预扣都有三层账户，缺失只会在数据异常时出现。
		var missing []string
		lockOptional := func(ownerType string, ownerID uuid.UUID) (uuid.UUID, bool, error) {
			var id uuid.UUID
			if meta.Enforced != nil {
				recorded, ok := meta.Accounts[ownerType]
				if !ok {
					return uuid.Nil, false, errBillingLayerSkipped
				}
				err := tx.QueryRow(ctx, `SELECT id FROM platform.billing_account WHERE id = $1 FOR UPDATE`, recorded).Scan(&id)
				if errors.Is(err, pgx.ErrNoRows) {
					return uuid.Nil, false, nil
				}
				if err != nil {
					return uuid.Nil, false, fmt.Errorf("锁定 %s 计费账户: %w", ownerType, err)
				}
				return id, true, nil
			}
			err := tx.QueryRow(ctx, `SELECT id FROM platform.billing_account
WHERE owner_type = $1 AND owner_id = $2 AND period = $3::date FOR UPDATE`, ownerType, ownerID, period.Format("2006-01-02")).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return uuid.Nil, false, nil
			}
			if err != nil {
				return uuid.Nil, false, fmt.Errorf("锁定 %s 计费账户: %w", ownerType, err)
			}
			return id, true, nil
		}
		lockLayer := func(ownerType string, ownerID uuid.UUID) (uuid.UUID, bool, error) {
			id, ok, err := lockOptional(ownerType, ownerID)
			if errors.Is(err, errBillingLayerSkipped) {
				return uuid.Nil, false, nil
			}
			if err != nil {
				return uuid.Nil, false, err
			}
			if !ok {
				missing = append(missing, ownerType)
			}
			return id, ok, nil
		}
		orgAcct, okOrg, err := lockLayer("org", orgID)
		if err != nil {
			return err
		}
		var deptAcct uuid.UUID
		hasDept := false
		if deptID != nil {
			deptAcct, hasDept, err = lockLayer("department", *deptID)
			if err != nil {
				return err
			}
		}
		userAcct, okUser, err := lockLayer("user", userID)
		if err != nil {
			return err
		}
		var accounts []uuid.UUID
		if okOrg {
			accounts = append(accounts, orgAcct)
		}
		if hasDept {
			accounts = append(accounts, deptAcct)
		}
		if okUser {
			accounts = append(accounts, userAcct)
		}
		for _, acct := range accounts {
			if _, err := tx.Exec(ctx, `UPDATE platform.billing_account SET used = GREATEST(used - $2::numeric, 0), updated_at = $3 WHERE id = $1`,
				acct, formatBillingAmount(reserved), now); err != nil {
				return fmt.Errorf("回滚账户预扣 %s: %w", acct, err)
			}
		}
		day := at.UTC().Format("2006-01-02")
		if meta.Day != "" {
			day = meta.Day
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.billing_daily SET used = GREATEST(used - $1::numeric, 0) WHERE user_id = $2 AND day = $3::date`,
			formatBillingAmount(reserved), userID, day); err != nil {
			return fmt.Errorf("回滚用户日用量: %w", err)
		}
		marker, err := json.Marshal(map[string]any{"reclaimed": true, "reclaimedAt": now.Format(time.RFC3339Nano)})
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE platform.usage_record SET settled = true, cost = 0, price_snapshot = price_snapshot || $2::jsonb
WHERE id = $1 AND settled = false`, recordID, string(marker))
		if err != nil {
			return fmt.Errorf("标记回收记录: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("标记回收记录影响 %d 行", tag.RowsAffected())
		}
		// 审计与回收同事务：失败则整体回滚，不会出现「已回滚却查无审计」。
		argsMap := map[string]any{
			"usageRecordId": recordID, "userId": userID, "reserved": formatBillingAmount(reserved),
			"at": at.UTC().Format(time.RFC3339Nano), "reason": "expired_reservation", "day": day,
		}
		acctList := []map[string]any{}
		if okOrg {
			argsMap["orgAccountId"] = orgAcct
			acctList = append(acctList, map[string]any{"id": orgAcct, "ownerType": "org"})
		}
		if hasDept {
			argsMap["departmentAccountId"] = deptAcct
			acctList = append(acctList, map[string]any{"id": deptAcct, "ownerType": "department"})
		}
		if okUser {
			argsMap["userAccountId"] = userAcct
			acctList = append(acctList, map[string]any{"id": userAcct, "ownerType": "user"})
		}
		if len(missing) > 0 {
			argsMap["missingAccounts"] = missing
		}
		args, err := json.Marshal(argsMap)
		if err != nil {
			return err
		}
		summaryMap := map[string]any{
			"usageRecordId": recordID, "userId": userID, "reserved": formatBillingAmount(reserved),
			"reclaimedAt": now.Format(time.RFC3339Nano), "accounts": acctList,
		}
		if len(missing) > 0 {
			summaryMap["missingAccounts"] = missing
		}
		summary, err := json.Marshal(summaryMap)
		if err != nil {
			return err
		}
		sys := contract.SystemUserID
		ch := string(contract.ChannelWorkflow)
		if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
			ID: s.d.NewID(), At: now, UserID: &sys, Channel: &ch, CapabilityID: billingAuditReclaim, Outcome: auditOK,
			Args: args, ResultSummary: summary,
		}); err != nil {
			return fmt.Errorf("写回收审计: %w", err)
		}
		reclaimed, amount = true, reserved
		return nil
	})
	return reclaimed, amount, err
}

// quarantineBillingReservation 把不可回收的单行坏数据隔离（审计 B3）：置 settled=true、cost=0，
// price_snapshot 写 quarantined/quarantinedAt/quarantineReason，并写 platform.audit（outcome=error, capability=platform.billing.reclaim）。
// 隔离后该行不再被回收候选与「上一账期未结算」检查命中，避免坏行永久阻塞维护/开账期；若隔离事务自身失败则返回错误（系统性失败重试）。
func (s *Service) quarantineBillingReservation(ctx context.Context, recordID int64, now time.Time, cause error) (bool, error) {
	reason := cause.Error()
	if r := []rune(reason); len(r) > 500 {
		reason = string(r[:500])
	}
	quarantined := false
	session := store.Session{UserID: contract.SystemUserID.String(), RequestID: s.d.NewID().String()}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: session}, func(ctx context.Context, tx pgx.Tx) error {
		var settled bool
		err := tx.QueryRow(ctx, `SELECT settled FROM platform.usage_record WHERE id = $1 FOR UPDATE`, recordID).Scan(&settled)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if settled {
			return nil
		}
		marker, err := json.Marshal(map[string]any{
			"quarantined": true, "quarantinedAt": now.UTC().Format(time.RFC3339Nano), "quarantineReason": reason,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.usage_record SET settled = true, cost = 0, price_snapshot = price_snapshot || $2::jsonb
WHERE id = $1 AND settled = false`, recordID, string(marker)); err != nil {
			return fmt.Errorf("隔离坏数据行: %w", err)
		}
		args, err := json.Marshal(map[string]any{"usageRecordId": recordID, "reason": "quarantine", "error": reason})
		if err != nil {
			return err
		}
		summary, err := json.Marshal(map[string]any{"usageRecordId": recordID, "quarantined": true, "reason": reason, "quarantinedAt": now.UTC().Format(time.RFC3339Nano)})
		if err != nil {
			return err
		}
		sys := contract.SystemUserID
		ch := string(contract.ChannelWorkflow)
		if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
			ID: s.d.NewID(), At: now, UserID: &sys, Channel: &ch, CapabilityID: billingAuditReclaim, Outcome: "error",
			Args: args, ResultSummary: summary,
		}); err != nil {
			return fmt.Errorf("写隔离审计: %w", err)
		}
		quarantined = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return quarantined, nil
}

// ReclaimExpiredReservations 回收超过 timeout 仍未结算的预扣行（缺省 BillingReservationTimeout）。
// 逐行独立事务、可重复调用（幂等）、与 BillingSettle 通过 usage_record 行锁串行化；返回回收摘要。
func (s *Service) ReclaimExpiredReservations(ctx context.Context, timeout time.Duration) (BillingReclaimResult, error) {
	if timeout <= 0 {
		timeout = BillingReservationTimeout
	}
	now := s.d.Now().UTC()
	cutoff := now.Add(-timeout)
	res := BillingReclaimResult{}
	afterID := int64(0)
	var rowErrs []error
	for {
		ids, err := s.billingExpiredReservationIDs(ctx, cutoff, afterID, billingReclaimBatch)
		if err != nil {
			return res, fmt.Errorf("查询超时预扣: %w", err)
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			afterID = id
			ok, amount, err := s.reclaimBillingReservation(ctx, id, cutoff, now)
			if err != nil {
				if errors.Is(err, errBillingRowData) {
					// 仅确定性坏数据隔离后继续（不阻塞整批/维护/开账期，审计 B3）；隔离自身失败则累积返回。
					q, qerr := s.quarantineBillingReservation(ctx, id, now, err)
					if qerr != nil {
						rowErrs = append(rowErrs, fmt.Errorf("回收预扣 %d: %w（隔离失败: %v）", id, err, qerr))
						continue
					}
					if q {
						res.Quarantined++
						res.QuarantinedIDs = append(res.QuarantinedIDs, id)
					}
					continue
				}
				// 系统性/暂态错误：不隔离、不改写记录，返回错误让维护任务重试（保留账户预扣与后续结算可能）。
				rowErrs = append(rowErrs, fmt.Errorf("回收预扣 %d: %w", id, err))
				continue
			}
			if ok {
				res.Reclaimed++
				res.AmountMicros += amount
				res.UsageRecordIDs = append(res.UsageRecordIDs, id)
			}
		}
		// 按 id 游标前进：不足一批说明已扫完；整批坏行也因 afterID 前进而不会死循环。
		if len(ids) < billingReclaimBatch {
			break
		}
	}
	if len(rowErrs) > 0 {
		return res, errors.Join(rowErrs...)
	}
	return res, nil
}

// ---- 预扣拒绝审计（08.11.1 / 20.5.3：预算与日限额拒绝不静默） ----

// billingReserveRejected 是 BillingReserve 的预算 / 日限额拒绝：包着返回给调用方的 *contract.Error，并携带待写的拒绝审计。
type billingReserveRejected struct {
	ce *contract.Error
	in BillingReserveInput
	at time.Time
}

func (e *billingReserveRejected) Error() string { return e.ce.Error() }
func (e *billingReserveRejected) Unwrap() error { return e.ce }

// billingRejection 为 budget_exceeded 错误附上待写的拒绝审计；其他错误原样返回。
func billingRejection(in BillingReserveInput, err error, at time.Time) error {
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeBudgetExceeded {
		return err
	}
	return &billingReserveRejected{ce: ce, in: in, at: at}
}

// WriteBillingReserveRejectionAudit 在 BillingReserve 所在事务结束之后写预扣拒绝审计（若 err 携带），
// 返回去掉审计载荷的原始错误（*contract.Error）。调用方必须先结束事务、归还连接再调用（ADR-320）。
func (s *Service) WriteBillingReserveRejectionAudit(ctx context.Context, err error) error {
	var rej *billingReserveRejected
	if !errors.As(err, &rej) {
		return err
	}
	s.auditBillingReserveRejected(ctx, rej.in, rej.ce, rej.at)
	return rej.ce
}

// auditBillingReserveRejected 在失败路径写预扣拒绝审计（capability_id = platform.billing.reserve，outcome = denied）。
// 关键约束：BillingReserve 在调用方事务中执行，预算/日限额拒绝后调用方必须回滚该事务；若把审计写进同一事务会被回滚丢弃，
// 因此这里用独立事务（s.d.DB）写入审计，并且只在调用方事务结束后（WriteBillingReserveRejectionAudit）调用，
// 不会出现「持有调用方事务连接与组织账户行锁 + 等待第二个连接」的池自锁（审计 2.1，ADR-320）。
// 独立审计事务带 billingReserveAuditTimeout 超时；失败只记错误日志，不掩盖原始 budget_exceeded 错误。
// 仅对 budget_exceeded（org / dept / user_month / user_daily，含缺账户）写审计；price_missing、参数/权限错误不写。
func (s *Service) auditBillingReserveRejected(ctx context.Context, in BillingReserveInput, cause error, at time.Time) {
	var ce *contract.Error
	if !errors.As(cause, &ce) || ce.Code != contract.CodeBudgetExceeded {
		return
	}
	args := map[string]any{
		"userId": in.UserID, "purpose": in.Purpose, "modelId": in.ModelID,
		"estimate": formatBillingAmount(in.EstimateMicros),
	}
	if in.DepartmentID != nil {
		args["departmentId"] = *in.DepartmentID
	}
	if in.TaskID != nil {
		args["taskId"] = *in.TaskID
	}
	if in.ConversationID != nil {
		args["conversationId"] = *in.ConversationID
	}
	if in.App != "" {
		args["app"] = in.App
	}
	if in.RequestID != "" {
		args["requestId"] = in.RequestID
	}
	summary := map[string]any{
		"reason": ce.Details["reason"], "message": ce.Message,
		"estimate": formatBillingAmount(in.EstimateMicros),
	}
	if t, ok := ce.Details["target"]; ok {
		summary["target"] = t
	}
	if m, ok := ce.Details["missingAccount"]; ok {
		summary["missingAccount"] = m
	}
	argsJSON, err := json.Marshal(args)
	if err != nil {
		s.d.Logger.ErrorContext(ctx, "编码预扣拒绝审计参数失败", "err", err)
		return
	}
	sumJSON, err := json.Marshal(summary)
	if err != nil {
		s.d.Logger.ErrorContext(ctx, "编码预扣拒绝审计摘要失败", "err", err)
		return
	}
	uid := in.UserID
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), billingReserveAuditTimeout)
	defer cancel()
	err = store.InTx(auditCtx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{
		UserID: in.UserID.String(), RequestID: in.RequestID,
	}}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
			ID: s.d.NewID(), At: at, UserID: &uid, CapabilityID: billingAuditReserve, Outcome: auditDenied,
			Args: argsJSON, ResultSummary: sumJSON,
		})
		return err
	})
	if err != nil {
		s.d.Logger.ErrorContext(ctx, "写预扣拒绝审计失败", "userId", in.UserID, "reason", ce.Details["reason"], "err", err)
	}
}

// ---- 维护入口（可由 cmd/zeokeel 维护任务周期调用） ----

// BillingMaintenanceResult 是一次计费维护（回收超时预扣 + 开启当前账期并结转）的结果。
type BillingMaintenanceResult struct {
	Reclaim BillingReclaimResult    `json:"reclaim"`
	Period  BillingPeriodOpenResult `json:"period"`
	// UsageDaily 是日账本汇总与明细清理的结果（ADR-282）。
	UsageDaily UsageDailyResult `json:"usageDaily"`
}

// MaintainBilling 执行一次计费维护：先回收超时未结算的预扣，再开启当前 UTC 账期并执行 carry_over 结转。
// 先回收再结转：过期预扣被回滚后才能按真实用量计算上期剩余，避免把未结算占用算成「已用」而少结转。
// 两步都可独立重试且幂等；返回结果与 errors.Join 错误（运维任务应记录错误并在下一轮重试）。
func (s *Service) MaintainBilling(ctx context.Context) (BillingMaintenanceResult, error) {
	var res BillingMaintenanceResult
	var errs []error
	rec, err := s.ReclaimExpiredReservations(ctx, 0)
	res.Reclaim = rec
	if err != nil {
		// 回收失败时不开启账期/结转：避免把未回收的预扣冻结进错误的 carry_over（审计 B1）；下一轮重试。
		errs = append(errs, fmt.Errorf("回收超时预扣: %w", err))
		return res, errors.Join(errs...)
	}
	per, err := s.OpenBillingPeriod(ctx, time.Time{})
	res.Period = per
	if err != nil {
		errs = append(errs, fmt.Errorf("开启账期: %w", err))
	}
	// 回收之后再汇总日账本：被回收的预扣已按 0 结清（ADR-282）。
	daily, err := s.RollupUsageDaily(ctx)
	res.UsageDaily = daily
	if err != nil {
		errs = append(errs, fmt.Errorf("汇总日账本: %w", err))
	}
	return res, errors.Join(errs...)
}

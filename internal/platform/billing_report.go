package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 用量报表（第 20.5.5 节，ADR-211）：platform.billing.usage.summary 与 usage.query / usage.export 共用的筛选与可见范围。

//go:embed billing_report.sql
var billingReportSQLText string

var billingReportSQL = parseNamedSQL(billingReportSQLText)

func billingReportQ(name string) string { return namedQ(billingReportSQL, "billing_report.sql", name) }

const (
	maxUsageSummaryRange = 366 * 24 * time.Hour
	defaultSummaryTZ     = "Asia/Shanghai"
)

// usageFilter 是用量查询、导出与汇总的公共筛选条件。
type usageFilter struct {
	UserID          *uuid.UUID
	DepartmentID    *uuid.UUID
	IncludeChildren bool
	Purpose         string
	ModelID         string
	App             string
}

// validUsagePurpose 校验 purpose 筛选值（空表示不过滤）。
func validUsagePurpose(p string) error {
	if p != "" && p != "build" && p != "data" && p != "personal" && p != "skill" && p != "routine" && p != "web_search" && p != "knowledge" && p != "light" {
		return validation("purpose", reasonInvalid, "purpose 必须是 build、data、personal、skill、routine、web_search、knowledge 或 light")
	}
	return nil
}

// usagePurposeEnum 是用量筛选 purpose 的 Schema（web_search：联网搜索次数，ADR-274）。
const usagePurposeEnum = `{"type":"string","enum":["build","data","personal","skill","routine","web_search","knowledge","light"]}`

// deptCond 返回部门筛选条件：includeChildren 时按 department_closure 展开下级部门。
func (f usageFilter) deptCond(add func(any) string) string {
	if f.IncludeChildren {
		return "department_id IN (SELECT descendant_id FROM platform.department_closure WHERE ancestor_id = " + add(*f.DepartmentID) + ")"
	}
	return "department_id = " + add(*f.DepartmentID)
}

// usageScopeConds 返回 usage_record 的筛选条件（不含时间范围），并按调用者裁剪可见范围：
// 平台管理员与审计员（只读，ADR-237）全部；分级管理员所辖部门 + 本人（指定 departmentId / userId 时必须在范围内）；其他用户只看本人。
// add 把参数追加到参数列表并返回占位符。
func usageScopeConds(ctx context.Context, tx pgx.Tx, me uuid.UUID, f usageFilter, add func(any) string) ([]string, error) {
	var conds []string
	if f.Purpose != "" {
		conds = append(conds, "purpose = "+add(f.Purpose))
	}
	if f.ModelID != "" {
		conds = append(conds, "model_id = "+add(f.ModelID))
	}
	if f.App != "" {
		conds = append(conds, "app = "+add(f.App))
	}
	sc, admin, err := billingReadScope(ctx, tx, me)
	if err != nil {
		return nil, err
	}
	switch {
	case admin:
		if f.UserID != nil {
			conds = append(conds, "user_id = "+add(*f.UserID))
		}
		if f.DepartmentID != nil {
			conds = append(conds, f.deptCond(add))
		}
	case sc != nil:
		if f.DepartmentID != nil && !sc.has(*f.DepartmentID) {
			return nil, contract.Errorf(contract.CodeForbidden, "超出你的管理范围")
		}
		if f.UserID != nil {
			if *f.UserID != me {
				if err := sc.checkUserVisible(ctx, tx, *f.UserID); err != nil {
					return nil, err
				}
			}
			conds = append(conds, "user_id = "+add(*f.UserID))
		} else {
			deptCond := "department_id = ANY(" + add(sc.ids()) + "::uuid[])"
			conds = append(conds, "(user_id = "+add(me)+" OR "+deptCond+")")
		}
		if f.DepartmentID != nil {
			conds = append(conds, f.deptCond(add))
		}
	default:
		if f.UserID != nil && *f.UserID != me {
			return nil, contract.Errorf(contract.CodeForbidden, "只能查看本人的用量")
		}
		if f.DepartmentID != nil {
			var belongs bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM platform.user_department WHERE user_id = $1 AND dept_id = $2)`,
				me, *f.DepartmentID).Scan(&belongs); err != nil {
				return nil, err
			}
			if !belongs {
				return nil, contract.Errorf(contract.CodeForbidden, "不能查询你不在的部门")
			}
			conds = append(conds, f.deptCond(add))
		}
		conds = append(conds, "user_id = "+add(me))
	}
	return conds, nil
}

// summaryKeyExpr 是各分组的键表达式（白名单，作用于明细与日账本统一后的 src，见 billing_report.sql）。
func summaryKeyExpr(groupBy string) (string, bool) {
	switch groupBy {
	case "user":
		return "user_id::text", true
	case "department":
		return "coalesce(department_id::text, '')", true
	case "model":
		return "model_id", true
	case "app":
		return "app", true
	case "purpose":
		return "purpose", true
	case "day":
		return "to_char(day, 'YYYY-MM-DD')", true
	}
	return "", false
}

// isLocalMidnight 报告 t 是否为 loc 的零点。
func isLocalMidnight(t time.Time, loc *time.Location) bool {
	l := t.In(loc)
	return l.Hour() == 0 && l.Minute() == 0 && l.Second() == 0 && l.Nanosecond() == 0
}

// summarySplit 决定汇总的数据来源（ADR-282）：from/to 都是平台时区零点且 tz 为平台时区、日账本已有水位时，
// [from, 水位) 读日账本，[水位, to) 读明细；否则全读明细。返回日账本的日期区间（ledgerTo ≤ ledgerFrom 表示不读）与明细起点。
func summarySplit(from, to time.Time, loc *time.Location, tz, platformTZ string, through time.Time, hasThrough bool) (ledgerFrom, ledgerTo string, detailFrom time.Time, source string) {
	if !hasThrough || tz != platformTZ || !isLocalMidnight(from, loc) || !isLocalMidnight(to, loc) {
		return "", "", from, "detail"
	}
	// through 是平台时区的日期（以 UTC 零点表示）；换算为该日在平台时区的零点。
	cut := time.Date(through.Year(), through.Month(), through.Day(), 0, 0, 0, 0, loc)
	if !cut.After(from) {
		return "", "", from, "detail"
	}
	f := from.In(loc)
	ledgerFrom = f.Format("2006-01-02")
	if !cut.Before(to) {
		return ledgerFrom, to.In(loc).Format("2006-01-02"), to, "ledger"
	}
	return ledgerFrom, cut.Format("2006-01-02"), cut, "mixed"
}

// usageExtraFilterProps 是 usage.query / usage.export 在 ADR-211 增加的筛选属性。
const usageExtraFilterProps = `"app":{"type":"string","maxLength":100},"includeChildren":{"type":"boolean","description":"与 departmentId 同用：包含下级部门"}`

const usageSummaryGroupEnum = `{"type":"string","enum":["user","department","model","app","purpose","day"]}`

func (s *Service) billingReportSpecs() []contract.CapabilitySpec {
	filterProps := prop("userId", uuidType) + "," + prop("departmentId", uuidType) + "," +
		prop("includeChildren", `{"type":"boolean","description":"与 departmentId 同用：包含下级部门"}`) + "," +
		prop("purpose", usagePurposeEnum) + "," +
		prop("modelId", `{"type":"string","maxLength":200}`) + "," +
		prop("app", `{"type":"string","maxLength":100}`)
	item := outSchema(prop("key", `{"type":"string"}`)+","+prop("calls", `{"type":"integer"}`)+","+
		prop("inputTokens", `{"type":"integer"}`)+","+prop("outputTokens", `{"type":"integer"}`)+","+
		prop("cacheReadTokens", `{"type":"integer"}`)+","+prop("cacheWriteTokens", `{"type":"integer"}`)+","+
		prop("cost", `{"type":"number"}`)+","+prop("currency", `{"type":"string"}`),
		"key", "calls", "inputTokens", "outputTokens", "cacheReadTokens", "cost", "currency")
	totals := outSchema(prop("calls", `{"type":"integer"}`)+","+prop("inputTokens", `{"type":"integer"}`)+","+
		prop("outputTokens", `{"type":"integer"}`)+","+prop("cacheReadTokens", `{"type":"integer"}`)+","+
		prop("cacheWriteTokens", `{"type":"integer"}`)+","+
		prop("costs", `{"type":"array","items":`+outSchema(prop("currency", `{"type":"string"}`)+","+prop("cost", `{"type":"number"}`), "currency", "cost")+`}`),
		"calls", "inputTokens", "outputTokens", "cacheReadTokens", "costs")
	sp := querySpec("platform.billing.usage.summary", "用量汇总",
		"按员工、部门、模型、应用、用途或天汇总时间范围 [from, to)（≤ 366 天）内的模型调用用量：次数、tokens 与金额。"+
			"可见范围与 platform.billing.usage.query 相同（平台管理员全部、分级管理员所辖部门与本人、其他用户本人）。"+
			"day 分组按 timeZone（默认平台时区）划分日界并按日期升序，其余分组按金额降序；超过 limit 截断并置 truncated=true，totals 始终是全量合计。"+
			"整日范围（平台时区零点）时已汇总的日子读永久日账本（明细过保留期后仍可查），source 说明数据来源。",
		prop("from", dateTime)+","+prop("to", dateTime)+","+prop("groupBy", usageSummaryGroupEnum)+","+filterProps+","+
			prop("timeZone", `{"type":"string","minLength":1,"maxLength":64}`)+","+
			prop("limit", `{"type":"integer","minimum":1,"maximum":500}`),
		outSchema(prop("groupBy", `{"type":"string"}`)+","+prop("items", `{"type":"array","items":`+item+`}`)+","+
			prop("totals", totals)+","+prop("truncated", `{"type":"boolean"}`)+","+
			prop("source", `{"type":"string","enum":["ledger","mixed","detail"],"description":"数据来源：日账本 / 日账本 + 今日明细 / 明细"}`),
			"groupBy", "items", "totals", "truncated"),
		s.billingUsageSummary,
		ex("本月按员工汇总", `{"from":"2026-12-01T00:00:00Z","to":"2027-01-01T00:00:00Z","groupBy":"user"}`, ""))
	sp.Input = json.RawMessage(objSchema(prop("from", dateTime)+","+prop("to", dateTime)+","+prop("groupBy", usageSummaryGroupEnum)+","+filterProps+","+
		prop("timeZone", `{"type":"string","minLength":1,"maxLength":64}`)+","+
		prop("limit", `{"type":"integer","minimum":1,"maximum":500}`), "from", "to", "groupBy"))
	return []contract.CapabilitySpec{sp}
}

// summaryLoc 是 day 分组的默认时区：平台时区（server.timezone）；未注入时 Asia/Shanghai。
func (s *Service) summaryLoc() string {
	if s.d.Location != nil && s.d.Location.String() != "Local" {
		return s.d.Location.String()
	}
	return defaultSummaryTZ
}

func (s *Service) billingUsageSummary(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if c.Principal == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	var in struct {
		From            string     `json:"from"`
		To              string     `json:"to"`
		GroupBy         string     `json:"groupBy"`
		UserID          *uuid.UUID `json:"userId"`
		DepartmentID    *uuid.UUID `json:"departmentId"`
		IncludeChildren bool       `json:"includeChildren"`
		Purpose         string     `json:"purpose"`
		ModelID         string     `json:"modelId"`
		App             string     `json:"app"`
		TimeZone        string     `json:"timeZone"`
		Limit           int        `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	tz := strings.TrimSpace(in.TimeZone)
	if tz == "" {
		tz = s.summaryLoc()
	}
	loc, err := time.LoadLocation(tz)
	if err != nil || tz == "Local" {
		return nil, validation("timeZone", reasonInvalid, "timeZone 必须是 IANA 时区名，例如 Asia/Shanghai")
	}
	// 日期边界（YYYY-MM-DD）与 day 分组同口径：按 timeZone（默认平台时区）的零点
	from, err := parseBillingTimeIn(in.From, loc)
	if err != nil {
		return nil, validation("from", reasonInvalid, err.Error())
	}
	to, err := parseBillingTimeIn(in.To, loc)
	if err != nil {
		return nil, validation("to", reasonInvalid, err.Error())
	}
	if !to.After(from) {
		return nil, validation("to", reasonInvalid, "to 必须晚于 from")
	}
	if to.Sub(from) > maxUsageSummaryRange {
		return nil, validation("to", reasonInvalid, "汇总时间范围不能超过 366 天")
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
	f := usageFilter{UserID: in.UserID, DepartmentID: in.DepartmentID, IncludeChildren: in.IncludeChildren,
		Purpose: in.Purpose, ModelID: strings.TrimSpace(in.ModelID), App: strings.TrimSpace(in.App)}

	items := []map[string]any{}
	costs := []map[string]any{}
	var tCalls, tIn, tOut, tCache, tCacheW int64
	truncated := false
	source := "detail"
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		args := []any{from, to}
		add := func(v any) string {
			args = append(args, v)
			return "$" + strconv.Itoa(len(args))
		}
		conds, err := usageScopeConds(ctx, tx, c.Principal.UserID, f, add)
		if err != nil {
			return err
		}
		keyExpr, ok := summaryKeyExpr(in.GroupBy)
		if !ok {
			return validation("groupBy", reasonInvalid, "groupBy 必须是 user、department、model、app、purpose 或 day")
		}
		through, hasThrough, err := usageDailyThroughTx(ctx, tx)
		if err != nil {
			return err
		}
		ledgerFrom, ledgerTo, detailFrom, src := summarySplit(from, to, loc, tz, s.summaryLoc(), through, hasThrough)
		source = src
		tzArg := add(tz)
		detailWhere, ledgerWhere := "false", "false"
		if detailFrom.Before(to) {
			detailWhere = strings.Join(append([]string{"at >= " + add(detailFrom), "at < $2"}, conds...), " AND ")
		}
		if ledgerFrom != "" && ledgerFrom < ledgerTo {
			ledgerWhere = strings.Join(append([]string{"day >= " + add(ledgerFrom) + "::date", "day < " + add(ledgerTo) + "::date"}, conds...), " AND ")
		}
		// 用 g. 限定输入列：外层 cost 输出为 ::text，裸名排序会按文本比较
		order := "g.cost DESC, g.calls DESC, g.key ASC, g.currency ASC"
		if in.GroupBy == "day" {
			order = "g.key ASC, g.currency ASC"
		}
		// 明细段可能为空（false）：用恒真条件引用 from、to 与时区参数，保证两条查询中每个参数的类型都可推断。
		detailWhere = "$1::timestamptz IS NOT NULL AND $2::timestamptz IS NOT NULL AND " + tzArg + "::text IS NOT NULL AND (" + detailWhere + ")"
		repl := strings.NewReplacer("{{key}}", keyExpr, "{{detail_where}}", detailWhere, "{{ledger_where}}", ledgerWhere,
			"{{order}}", order, "{{limit}}", strconv.Itoa(limit), "{{tz}}", tzArg+"::text")
		q := repl.Replace(billingReportQ("usage_summary_groups"))
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var key, currency, costText string
			var calls, inTok, outTok, cacheTok, cacheWTok, totalGroups int64
			if err := rows.Scan(&key, &currency, &calls, &inTok, &outTok, &cacheTok, &cacheWTok, &costText, &totalGroups); err != nil {
				return err
			}
			cost, err := billingAmountFromDB(costText)
			if err != nil {
				return err
			}
			if totalGroups > int64(limit) {
				truncated = true
			}
			items = append(items, map[string]any{"key": key, "calls": calls, "inputTokens": inTok, "outputTokens": outTok,
				"cacheReadTokens": cacheTok, "cacheWriteTokens": cacheWTok, "cost": json.Number(formatBillingAmount(cost)), "currency": currency})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		tq := repl.Replace(billingReportQ("usage_summary_totals"))
		trows, err := tx.Query(ctx, tq, args...)
		if err != nil {
			return err
		}
		defer trows.Close()
		for trows.Next() {
			var currency, costText string
			var calls, inTok, outTok, cacheTok, cacheWTok int64
			if err := trows.Scan(&currency, &calls, &inTok, &outTok, &cacheTok, &cacheWTok, &costText); err != nil {
				return err
			}
			cost, err := billingAmountFromDB(costText)
			if err != nil {
				return err
			}
			tCalls += calls
			tIn += inTok
			tOut += outTok
			tCache += cacheTok
			tCacheW += cacheWTok
			costs = append(costs, map[string]any{"currency": currency, "cost": json.Number(formatBillingAmount(cost))})
		}
		return trows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"groupBy": in.GroupBy, "items": items, "truncated": truncated, "source": source,
		"totals": map[string]any{"calls": tCalls, "inputTokens": tIn, "outputTokens": tOut, "cacheReadTokens": tCache,
			"cacheWriteTokens": tCacheW, "costs": costs},
	}
	return &contract.Result{Value: out, Text: "用量汇总"}, nil
}

// billingReadScope 是计费只读能力（account.list / get、usage.query / summary）的可见范围：
// all 为 true 表示平台管理员或审计员（审计员只读全部，写能力在能力级拒绝，第 8.11.1 节 ③、ADR-237）；
// 否则 sc 为分级管理员的管理范围（nil 表示只看本人）。
func billingReadScope(ctx context.Context, tx pgx.Tx, me uuid.UUID) (sc *orgScope, all bool, err error) {
	sc, all, err = loadAdminScope(ctx, tx, me)
	if err != nil || all {
		return sc, all, err
	}
	roles, err := platformRoles(ctx, tx, me)
	if err != nil {
		return nil, false, err
	}
	if slices.Contains(roles, RoleAuditor) {
		return nil, true, nil
	}
	return sc, false, nil
}

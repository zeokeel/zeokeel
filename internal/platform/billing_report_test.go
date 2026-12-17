package platform

import (
	"strings"
	"testing"
	"time"
)

// summaryKeyExpr 只接受白名单分组，不拼接输入；day 分组取 src 中已按平台时区换算的 day 列（明细与日账本统一口径，ADR-281）。
func TestSummaryKeyExpr(t *testing.T) {
	for _, g := range []string{"user", "department", "model", "app", "purpose", "day"} {
		expr, ok := summaryKeyExpr(g)
		if !ok || expr == "" {
			t.Fatalf("%s 应为合法分组", g)
		}
	}
	for _, g := range []string{"", "users", "user_id; DROP TABLE x", "Day"} {
		if _, ok := summaryKeyExpr(g); ok {
			t.Fatalf("%q 不应是合法分组", g)
		}
	}
	for _, name := range []string{"usage_summary_groups", "usage_summary_totals"} {
		q := billingReportQ(name)
		for _, ph := range []string{"{{detail_where}}", "{{ledger_where}}"} {
			if !strings.Contains(q, ph) {
				t.Fatalf("%s 缺少 %s 占位", name, ph)
			}
		}
	}
	// 分组查询需把明细换算到平台时区的自然日（与日账本 day 口径一致）。
	if !strings.Contains(billingReportQ("usage_summary_groups"), "{{tz}}") {
		t.Fatal("usage_summary_groups 缺少 {{tz}} 占位")
	}
}

// 用量查询 / 报表 / 导出的日期边界按平台时区：YYYY-MM-DD 表示平台时区当天零点；RFC3339 原样（带偏移）。
func TestParseBillingTimeIn(t *testing.T) {
	sh, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Skip("缺少时区数据")
	}
	got, err := parseBillingTimeIn("2026-12-01", sh)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("日期应按平台时区零点：got %s want %s", got, want)
	}
	got, err = parseBillingTimeIn("2026-12-01T00:00:00+08:00", sh)
	if err != nil || !got.Equal(time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("RFC3339 应原样解析：%s %v", got, err)
	}
	if got, _ := parseBillingTimeIn("2026-12-01", nil); !got.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("未注入时区时按 UTC：%s", got)
	}
	if _, err := parseBillingTimeIn("12/01/2026", sh); err == nil {
		t.Fatal("非法格式应报错")
	}
}

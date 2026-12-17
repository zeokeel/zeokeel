package platform

import (
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

// TestBillingCSVField 验证对账 CSV 的公式注入防护：以 = + - @ 或制表符/回车/换行开头的文本前加单引号，
// 其余内容保持不变（由 encoding/csv 负责引号与逗号转义）。
func TestBillingCSVField(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"gpt-4o", "gpt-4o"},
		{"0.600000", "0.600000"},
		{"2026-12-14T10:00:00.000000Z", "2026-12-14T10:00:00.000000Z"},
		{"a,b", "a,b"},
		{`a"b`, `a"b`},
		{"=1+1", "'=1+1"},
		{"+SUM(A1)", "'+SUM(A1)"},
		{"-2+3", "'-2+3"},
		{"@SUM(A1)", "'@SUM(A1)"},
		{"\t=1", "'\t=1"},
		{"\r=1", "'\r=1"},
		{"\n=1", "'\n=1"},
		{" =1+1", "' =1+1"},
		{"  +cmd", "'  +cmd"},
		{"'=already", "'=already"},
	}
	for _, tc := range cases {
		if got := billingCSVField(tc.in); got != tc.want {
			t.Fatalf("billingCSVField(%q) = %q，want %q", tc.in, got, tc.want)
		}
	}
	// 防护必须使输出不再以公式字符开头（空白开头时也不以空白后的公式字符直接暴露）。
	for _, bad := range []string{"=1", "+1", "-1", "@x", "\t1", "\r1", "\n1", " =1"} {
		got := billingCSVField(bad)
		if got == bad || !strings.HasPrefix(got, "'") {
			t.Fatalf("billingCSVField(%q) 未加防护: %q", bad, got)
		}
	}
}

// TestBillingUsageExportSpec 验证 usage.export 能力描述：平台管理员专属、幂等、无需人工确认、静态不变式通过。
func TestBillingUsageExportSpec(t *testing.T) {
	var export *contract.CapabilitySpec
	for _, s := range (&Service{}).billingSpecs() {
		if s.ID == "platform.billing.usage.export" {
			sp := s
			export = &sp
			break
		}
	}
	if export == nil {
		t.Fatal("billingSpecs 缺少 platform.billing.usage.export")
	}
	if errs := contracttest.CheckSpecStatic(*export); len(errs) > 0 {
		t.Fatalf("静态检查失败: %v", errs)
	}
	if !export.Idempotent {
		t.Fatal("usage.export 应幂等")
	}
	if export.Confirm != contract.ConfirmNone {
		t.Fatalf("usage.export 不应要求人工确认，得到 %v", export.Confirm)
	}
	// 未在 authz.requirements 登记时默认仅 platform_admin；8.11.1 要求 platform_admin 专属。
	if got := RequirementFor("platform.billing.usage.export"); got != RequirePlatformAdmin {
		t.Fatalf("RequirementFor(usage.export) = %v，want platform_admin", got)
	}
	for _, want := range []string{`"from"`, `"to"`, `"userId"`, `"departmentId"`, `"purpose"`, `"modelId"`, `"idempotency_key"`} {
		if !strings.Contains(string(export.Input), want) {
			t.Fatalf("输入 schema 缺少 %s: %s", want, export.Input)
		}
	}
	for _, want := range []string{`"csv"`, `"rows"`, `"bytes"`, `"sha256"`} {
		if !strings.Contains(string(export.Output), want) {
			t.Fatalf("输出 schema 缺少 %s: %s", want, export.Output)
		}
	}
}

// TestBillingCarryOverFormula 验证月初结转公式：carry_over = min(cap, max(0, prev.budget + prev.carry_over - prev.used))。
func TestBillingCarryOverFormula(t *testing.T) {
	cases := []struct {
		budget, carry, used, cap int64
		want                     int64
	}{
		{100_000_000, 10_000_000, 30_000_000, 50_000_000, 50_000_000},  // 剩余 80，cap 50 生效
		{100_000_000, 10_000_000, 30_000_000, 100_000_000, 80_000_000}, // 剩余 80，cap 不生效
		{100_000_000, 0, 0, 0, 0},                                      // cap=0 默认不结转
		{5_000_000, 0, 10_000_000, 100_000_000, 0},                     // 超支：剩余为负 → 0
		{0, 0, 0, 100_000_000, 0},
		{100_000_000, 50_000_000, 0, 200_000_000, 150_000_000}, // 上期 carry_over 计入余额
		{100_000_000, 10_000_000, 30_000_000, -1, 0},           // 非法 cap 按 0
	}
	for _, tc := range cases {
		if got := computeBillingCarryOver(tc.budget, tc.carry, tc.used, tc.cap); got != tc.want {
			t.Fatalf("computeBillingCarryOver(%d,%d,%d,%d) = %d，want %d", tc.budget, tc.carry, tc.used, tc.cap, got, tc.want)
		}
	}
}

func TestBillingAvailableMicros(t *testing.T) {
	if got := billingAvailableMicros("org", 100_000_000, 50_000_000); got != 150_000_000 {
		t.Fatalf("org 可用额度 = %d，want 150000000", got)
	}
	if got := billingAvailableMicros("department", 100_000_000, 50_000_000); got != 100_000_000 {
		t.Fatalf("部门不应计入 carry_over: %d", got)
	}
	if got := billingAvailableMicros("user", 100_000_000, 50_000_000); got != 100_000_000 {
		t.Fatalf("用户不应计入 carry_over: %d", got)
	}
}

func TestBillingPrevPeriod(t *testing.T) {
	cases := []struct{ in, want string }{
		{"2027-01-01T00:00:00Z", "2026-12-01"},
		{"2026-03-15T10:00:00Z", "2026-02-01"},
		{"2026-01-01T00:00:00Z", "2025-12-01"},
	}
	for _, tc := range cases {
		in, err := time.Parse(time.RFC3339, tc.in)
		if err != nil {
			t.Fatal(err)
		}
		if got := billingPrevPeriod(in).Format("2006-01-02"); got != tc.want {
			t.Fatalf("billingPrevPeriod(%s) = %s，want %s", tc.in, got, tc.want)
		}
	}
}

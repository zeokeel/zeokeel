package platform

import "testing"

func TestBillingDecimalAndCost(t *testing.T) {
	cases := []struct {
		in     string
		amount int64
		rate   int64
	}{
		{"0", 0, 0},
		{"2", 2_000_000, 2_000_000},
		{"2.5", 2_500_000, 2_500_000},
		{"2.5000", 2_500_000, 2_500_000},
		{"0.000001", 1, -1},
		{"1.23456", 1_234_560, -1}, // 超过价目 4 位小数
	}
	for _, tc := range cases {
		got, err := parseBillingAmount(tc.in)
		if tc.amount < 0 {
			if err == nil || got != 0 {
				t.Fatalf("parseBillingAmount(%q) = %d, %v；期望报错", tc.in, got, err)
			}
		} else if err != nil || got != tc.amount {
			t.Fatalf("parseBillingAmount(%q) = %d, %v；want %d", tc.in, got, err, tc.amount)
		}
		if tc.rate >= 0 {
			rate, err := parseBillingRate(tc.in)
			if tc.in == "1.23456" {
				if err == nil {
					t.Fatalf("parseBillingRate(%q) 应拒绝超过 4 位小数", tc.in)
				}
				continue
			}
			if err != nil || rate != tc.rate {
				t.Fatalf("parseBillingRate(%q) = %d, %v；want %d", tc.in, rate, err, tc.rate)
			}
		}
	}
	if got, err := parseBillingAmount("-1"); err != nil || got != -1_000_000 {
		t.Fatalf("parseBillingAmount(-1) = %d, %v", got, err)
	}
	if _, err := parseBillingAmount("abc"); err == nil {
		t.Fatal("parseBillingAmount(abc) 应报错")
	}
	if _, err := parseBillingRate("1.23456"); err == nil {
		t.Fatal("parseBillingRate 应拒绝超过 4 位小数")
	}
	if err := validateSetting(SettingBillingUserDailyLimit, []byte("-1")); err == nil {
		t.Fatal("billing.user_daily_limit 为负应校验失败")
	}
	if err := validateSetting(SettingBillingUserDailyLimit, []byte("0")); err != nil {
		t.Fatalf("billing.user_daily_limit=0 应合法: %v", err)
	}
	if err := validateSetting(SettingBillingUserDailyLimit, []byte("1e-7")); err == nil {
		t.Fatal("billing.user_daily_limit 指数/7 位小数应校验失败")
	}
	if err := validateSetting(SettingBillingUserDailyLimit, []byte(`"1.5"`)); err == nil {
		t.Fatal("billing.user_daily_limit 字符串应校验失败")
	}
	if err := validateSetting(SettingBillingUserDailyLimit, []byte("100000000")); err == nil {
		t.Fatal("billing.user_daily_limit 超出 numeric(14,6) 范围应校验失败")
	}
	if got := formatBillingAmount(2_900_000); got != "2.900000" {
		t.Fatalf("formatBillingAmount = %q", got)
	}
	if got := formatBillingRate(2_500_000); got != "2.5000" {
		t.Fatalf("formatBillingRate = %q", got)
	}
}

func TestBillingCalculateCost(t *testing.T) {
	r := billingRates{InputPerMtok: 2_000_000, OutputPerMtok: 8_000_000}
	cache := int64(500_000)
	r.CacheReadPerMtok = &cache

	got, err := calculateBillingCost(BillingUsage{InputTokens: 1_000_000, OutputTokens: 100_000, CacheReadTokens: 200_000}, r)
	if err != nil {
		t.Fatal(err)
	}
	// 2 + 0.8 + 0.1（缓存读取按 0.5/Mtok）
	if got != 2_900_000 {
		t.Fatalf("cost = %d，want 2900000", got)
	}

	// 没有缓存单价时按输入单价计（这里是 2/Mtok）：2 + 0.8 + 0.4
	r.CacheReadPerMtok = nil
	got, err = calculateBillingCost(BillingUsage{InputTokens: 1_000_000, OutputTokens: 100_000, CacheReadTokens: 200_000}, r)
	if err != nil {
		t.Fatal(err)
	}
	if got != 3_200_000 {
		t.Fatalf("无缓存价 cost = %d，want 3200000", got)
	}

	if _, err := calculateBillingCost(BillingUsage{InputTokens: -1}, r); err == nil {
		t.Fatal("负数 token 应报错")
	}

	// 极端大数在计算后超出 numeric(14,6) 范围时返回错误，不静默溢出
	r2 := billingRates{InputPerMtok: 1_000_000_000_000_000} // 1e9 CNY/Mtok 的极端单价
	if _, err := calculateBillingCost(BillingUsage{InputTokens: 2_000_000_000}, r2); err == nil {
		t.Fatal("超出金额范围应返回错误")
	}
	// 负数单价拒绝
	if _, err := calculateBillingCost(BillingUsage{InputTokens: 1}, billingRates{InputPerMtok: -1}); err == nil {
		t.Fatal("负单价应返回错误")
	}
}

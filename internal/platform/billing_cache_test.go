package platform

import "testing"

// 缓存读 / 写 token 分别按缓存读、写单价计价，未设置时按输入单价（ADR-281）。
func TestBillingCostCacheTokens(t *testing.T) {
	read, write := int64(200_000), int64(3_750_000) // 0.2 元 / 3.75 元 每百万
	r := billingRates{InputPerMtok: 3_000_000, OutputPerMtok: 15_000_000, CacheReadPerMtok: &read, CacheWritePerMtok: &write}
	u := BillingUsage{InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000, CacheWriteTokens: 1_000_000}
	got, err := calculateBillingCost(u, r)
	if err != nil || got != 3_000_000+15_000_000+200_000+3_750_000 {
		t.Fatalf("cost = %d, %v", got, err)
	}
	// 没有缓存单价：都按输入单价
	got, err = calculateBillingCost(u, billingRates{InputPerMtok: 3_000_000, OutputPerMtok: 15_000_000})
	if err != nil || got != 3_000_000*3+15_000_000 {
		t.Fatalf("无缓存单价 cost = %d, %v", got, err)
	}
	if _, err := calculateBillingCost(BillingUsage{CacheWriteTokens: -1}, r); err == nil {
		t.Fatal("负的缓存写 token 应报错")
	}
	// 快照往返保留缓存写单价
	snap := billingPriceSnapshot(r)
	if snap["cacheWritePerMtok"] == nil {
		t.Fatalf("价目快照应含 cacheWritePerMtok: %v", snap)
	}
}

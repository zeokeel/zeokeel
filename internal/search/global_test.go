package search

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakeDir struct{ apps []AppRef }

func (f fakeDir) SearchableApps(context.Context, *contract.Principal) ([]AppRef, error) {
	return f.apps, nil
}

func hit(obj string, score float64) Hit {
	return Hit{Object: obj, ID: uuid.New(), Title: obj, Snippet: "【x】", Score: score}
}

func TestSearchAllMergesAndLimits(t *testing.T) {
	dir := fakeDir{apps: []AppRef{
		{Key: "crm", Title: "客户管理", Objects: map[string]string{"contract": "合同", "customer": "客户"}},
		{Key: "oa", Title: "办公", Objects: map[string]string{"leave": "请假"}},
		{Key: "slow", Title: "很慢", Objects: map[string]string{"x": "X"}},
		{Key: "bad", Title: "出错", Objects: map[string]string{"x": "X"}},
	}}
	var gotLimit atomic.Int64 // 各应用并发调用
	search := func(ctx context.Context, app string, _ *contract.Principal, q Query) ([]Hit, error) {
		gotLimit.Store(int64(q.Limit))
		switch app {
		case "crm":
			return []Hit{hit("contract", 0.9), hit("customer", 0.3), hit("contract", 0.2)}, nil
		case "oa":
			return []Hit{hit("leave", 0.5), hit("leave", 0.1)}, nil
		case "slow":
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil, errors.New("boom")
	}
	g := &globalSearcher{dir: dir, search: search, perApp: 50 * time.Millisecond, total: time.Second, concurrency: 8}
	start := time.Now()
	res, err := g.run(context.Background(), &contract.Principal{UserID: uuid.New()}, GlobalQuery{Query: "合同", Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("单应用超时未生效: %s", time.Since(start))
	}
	if gotLimit.Load() != 3 {
		t.Fatalf("各应用取前 limit 条: %d", gotLimit.Load())
	}
	if len(res.Results) != 3 || res.Results[0].App != "crm" || res.Results[0].ObjectTitle != "合同" || res.Results[0].AppTitle != "客户管理" ||
		res.Results[1].App != "oa" || res.Results[1].Score != 0.5 || res.Results[2].Score != 0.3 {
		t.Fatalf("合并排序: %+v", res.Results)
	}
	if !res.Partial || len(res.Skipped) != 2 {
		t.Fatalf("partial / skipped: %+v", res)
	}
	reasons := map[string]string{}
	for _, s := range res.Skipped {
		reasons[s.App] = s.Reason
	}
	if reasons["slow"] != "timeout" || reasons["bad"] != "error" {
		t.Fatalf("skipped 原因: %v", reasons)
	}
}

func TestSearchAllAppsNarrowOnly(t *testing.T) {
	dir := fakeDir{apps: []AppRef{{Key: "crm", Title: "客户管理"}, {Key: "oa", Title: "办公"}}}
	var called []string
	search := func(_ context.Context, app string, _ *contract.Principal, _ Query) ([]Hit, error) {
		called = append(called, app)
		return nil, nil
	}
	g := &globalSearcher{dir: dir, search: search, perApp: time.Second, total: time.Second, concurrency: 1}
	res, err := g.run(context.Background(), &contract.Principal{}, GlobalQuery{Query: "x", Apps: []string{"oa", "hr"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(called) != 1 || called[0] != "oa" || res.Partial || res.Results == nil {
		t.Fatalf("apps 只能缩小范围: %v %+v", called, res)
	}
}

func TestSearchAllTotalTimeout(t *testing.T) {
	var apps []AppRef
	for _, k := range []string{"a1", "a2", "a3"} {
		apps = append(apps, AppRef{Key: k, Title: k})
	}
	search := func(ctx context.Context, app string, _ *contract.Principal, _ Query) ([]Hit, error) {
		if app == "a1" {
			return []Hit{hit("o", 1)}, nil
		}
		time.Sleep(200 * time.Millisecond) // 不响应取消的应用
		return []Hit{hit("o", 2)}, nil
	}
	g := &globalSearcher{dir: fakeDir{apps: apps}, search: search, perApp: time.Second, total: 60 * time.Millisecond, concurrency: 8}
	start := time.Now()
	res, err := g.run(context.Background(), &contract.Principal{}, GlobalQuery{Query: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 150*time.Millisecond {
		t.Fatalf("总超时未生效: %s", time.Since(start))
	}
	if len(res.Results) != 1 || !res.Partial || len(res.Skipped) != 2 {
		t.Fatalf("总超时: %+v", res)
	}
}

func TestPlatformSearchSpec(t *testing.T) {
	s := &Service{}
	specs := s.PlatformSpecs(fakeDir{})
	if len(specs) != 1 || specs[0].ID != "platform.search" || specs[0].Scope != contract.ScopePlatform || specs[0].RateClass != contract.RateHeavy {
		t.Fatalf("spec: %+v", specs)
	}
}

// 越权修复（ADR-523）：经 MCP / API 调用时，只检索令牌 scope 覆盖（app:<key>:read 或更高）的应用。
func TestSearchAllRespectsTokenScopes(t *testing.T) {
	dir := fakeDir{apps: []AppRef{{Key: "crm", Title: "客户管理"}, {Key: "oa", Title: "办公"}, {Key: "hr", Title: "人事"}}}
	run := func(p *contract.Principal) []string {
		var called []string
		search := func(_ context.Context, app string, _ *contract.Principal, _ Query) ([]Hit, error) {
			called = append(called, app)
			return nil, nil
		}
		g := &globalSearcher{dir: dir, search: search, perApp: time.Second, total: time.Second, concurrency: 1}
		if _, err := g.run(context.Background(), p, GlobalQuery{Query: "x"}); err != nil {
			t.Fatal(err)
		}
		slices.Sort(called)
		return called
	}
	if got := run(&contract.Principal{Channel: contract.ChannelMCP, Scopes: []string{"platform:read"}}); len(got) != 0 {
		t.Fatalf("只有 platform:read 不应检索任何应用: %v", got)
	}
	if got := run(&contract.Principal{Channel: contract.ChannelAPI, Scopes: []string{"platform:read", "app:crm:read", "app:hr:write"}}); !slices.Equal(got, []string{"crm", "hr"}) {
		t.Fatalf("按 scope 过滤: %v", got)
	}
	if got := run(&contract.Principal{Channel: contract.ChannelUI}); len(got) != 3 {
		t.Fatalf("界面会话不受 scope 限制: %v", got)
	}
}

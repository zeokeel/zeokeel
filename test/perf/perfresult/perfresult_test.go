package main

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/test/pgtest"
)

const readSummary = `{
  "scenario": "read",
  "label": "m4-rc1",
  "finishedAt": "2026-12-11T01:02:03Z",
  "metrics": {
    "http_req_duration{cap:get}": {"type": "trend", "contains": "time",
      "values": {"avg": 12.5, "p(95)": 40.1, "p(99)": 70, "med": 10, "max": 300, "min": 1, "p(90)": 30},
      "thresholds": {"p(95)<50": {"ok": true}}},
    "http_req_duration{cap:query}": {"type": "trend", "contains": "time",
      "values": {"avg": 60, "p(95)": 160, "med": 50},
      "thresholds": {"p(95)<150": {"ok": false}}},
    "http_reqs": {"type": "counter", "values": {"count": 600000, "rate": 2000.5}},
    "http_req_failed": {"type": "rate", "values": {"rate": 0.0002, "passes": 120, "fails": 599880}},
    "checks": {"type": "rate", "values": {"rate": 0.9998}},
    "vus": {"type": "gauge", "values": {"value": 300, "min": 10, "max": 300}}
  }
}`

func TestParseSummary(t *testing.T) {
	s, err := ParseSummary(strings.NewReader(readSummary))
	if err != nil {
		t.Fatal(err)
	}
	if s.Scenario != "read" || s.Label != "m4-rc1" || s.FinishedAt.IsZero() {
		t.Fatalf("summary = %+v", s)
	}
	got := map[string]float64{}
	for _, m := range s.Metrics {
		if m.Scenario != "read" {
			t.Fatalf("scenario = %q", m.Scenario)
		}
		got[m.Name+" "+m.Stat] = m.Value
	}
	if got["http_req_duration{cap:get} p(95)"] != 40.1 || got["http_reqs rate"] != 2000.5 || got["vus max"] != 300 {
		t.Fatalf("metrics = %v", got)
	}
	if len(s.Thresholds) != 2 {
		t.Fatalf("thresholds = %+v", s.Thresholds)
	}
	failed := FailedThresholds(s.Thresholds)
	if len(failed) != 1 || failed[0].Metric != "http_req_duration{cap:query}" || failed[0].Expr != "p(95)<150" {
		t.Fatalf("failed = %+v", failed)
	}
	if _, err := ParseSummary(strings.NewReader(`{"metrics":{}}`)); err == nil {
		t.Fatal("缺少 scenario 应报错")
	}
	if _, err := ParseSummary(strings.NewReader(`not json`)); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
}

func TestPolarity(t *testing.T) {
	cases := []struct {
		name, stat string
		want       int
	}{
		{"http_req_duration{cap:get}", "p(95)", higherIsWorse},
		{"http_req_duration", "avg", higherIsWorse},
		{"snapshot_publish_visible_ms", "p(95)", higherIsWorse},
		{"http_req_failed{cap:get}", "rate", higherIsWorse},
		{"dropped_iterations", "count", higherIsWorse},
		{"http_reqs", "rate", lowerIsWorse},
		{"iterations", "rate", lowerIsWorse},
		{"checks", "rate", lowerIsWorse},
		{"http_reqs", "count", notCompared},
		{"vus", "max", notCompared},
		{"http_req_duration", "min", notCompared},
	}
	for _, c := range cases {
		if got := polarity(c.name, c.stat); got != c.want {
			t.Errorf("polarity(%s, %s) = %d，期望 %d", c.name, c.stat, got, c.want)
		}
	}
}

func TestCompare(t *testing.T) {
	base := []Metric{
		{"read", "http_req_duration{cap:get}", "p(95)", 40},
		{"read", "http_reqs", "rate", 2000},
		{"read", "http_req_failed", "rate", 0},
		{"read", "vus", "max", 300},
		{"write", "http_req_duration{cap:create}", "p(95)", 100},
	}
	cur := []Metric{
		{"read", "http_req_duration{cap:get}", "p(95)", 45},      // +12.5%：超过 10% 容差
		{"read", "http_reqs", "rate", 1950},                      // -2.5%：容差内
		{"read", "http_req_failed", "rate", 0.002},               // 基线为 0：按绝对增量判断
		{"read", "vus", "max", 600},                              // 不比较
		{"mcp", "http_req_duration{cap:tools_list}", "p(95)", 9}, // 基线没有：不比较
	}
	diffs := Compare(base, cur, 0.10)
	byKey := map[string]Diff{}
	for _, d := range diffs {
		byKey[d.Scenario+" "+d.Name+" "+d.Stat] = d
	}
	if len(diffs) != 3 {
		t.Fatalf("diffs = %+v", diffs)
	}
	if d := byKey["read http_req_duration{cap:get} p(95)"]; !d.Regressed || d.Change < 0.124 || d.Change > 0.126 {
		t.Fatalf("get p95 = %+v", d)
	}
	if d := byKey["read http_reqs rate"]; d.Regressed {
		t.Fatalf("吞吐 -2.5%% 不应判为回退：%+v", d)
	}
	if d := byKey["read http_req_failed rate"]; !d.Regressed {
		t.Fatalf("失败率从 0 上升应判为回退：%+v", d)
	}
	// 吞吐下降超过容差为回退。
	d := Compare(base[1:2], []Metric{{"read", "http_reqs", "rate", 1700}}, 0.10)
	if len(d) != 1 || !d[0].Regressed {
		t.Fatalf("吞吐 -15%% 应判为回退：%+v", d)
	}
	if report := FormatDiffs(diffs); !strings.Contains(report, "回退") || !strings.Contains(report, "http_req_duration{cap:get}") {
		t.Fatalf("报告 = %s", report)
	}
}

// TestStore：结果入库（schema perf）、按运行读取、查找上一次运行与指定标签的基线。
func TestStore(t *testing.T) {
	dsn := pgtest.NewDatabase(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := &Store{Pool: pool}
	for i := 0; i < 2; i++ { // 建表可重复执行
		if err := st.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	s1, _ := ParseSummary(strings.NewReader(readSummary))
	run1, err := st.Insert(ctx, "m4-rc1", "abc123", []*Summary{s1})
	if err != nil {
		t.Fatal(err)
	}
	s2, _ := ParseSummary(strings.NewReader(strings.Replace(readSummary, `"p(95)": 40.1`, `"p(95)": 48`, 1)))
	run2, err := st.Insert(ctx, "nightly", "def456", []*Summary{s2})
	if err != nil {
		t.Fatal(err)
	}
	if run2 <= run1 {
		t.Fatalf("run id %d %d", run1, run2)
	}
	ms, ths, err := st.Load(ctx, run2)
	if err != nil || len(ms) != len(s2.Metrics) || len(ths) != 2 {
		t.Fatalf("Load = %d %d %v", len(ms), len(ths), err)
	}
	prev, err := st.Previous(ctx, run2)
	if err != nil || prev != run1 {
		t.Fatalf("Previous = %d %v", prev, err)
	}
	if _, err := st.Previous(ctx, run1); err == nil {
		t.Fatal("第一次运行没有上一次")
	}
	if id, err := st.LatestWithLabel(ctx, "m4-rc1", run2+1); err != nil || id != run1 {
		t.Fatalf("LatestWithLabel = %d %v", id, err)
	}
	if _, err := st.LatestWithLabel(ctx, "nightly", run2); err == nil {
		t.Fatal("before 之前没有 nightly 运行")
	}
	base, _, _ := st.Load(ctx, run1)
	diffs := Compare(base, ms, 0.10)
	found := false
	for _, d := range diffs {
		if d.Name == "http_req_duration{cap:get}" && d.Stat == "p(95)" && d.Regressed {
			found = true
		}
	}
	if !found {
		t.Fatalf("入库后对比应发现 get p95 回退：%+v", diffs)
	}
}

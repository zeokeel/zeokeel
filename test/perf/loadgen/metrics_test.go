package main

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// k6 的趋势统计：avg、min、med、max、p(90)、p(95)，百分位按线性插值。
func TestTrendValues(t *testing.T) {
	var tr trend
	for i := 1; i <= 10; i++ {
		tr.add(float64(i))
	}
	v := tr.values()
	want := map[string]float64{"avg": 5.5, "min": 1, "max": 10, "med": 5.5, "p(90)": 9.1, "p(95)": 9.55}
	for k, w := range want {
		if !near(v[k], w) {
			t.Errorf("%s = %v，期望 %v", k, v[k], w)
		}
	}
	var empty trend
	if got := empty.values(); got["p(95)"] != 0 || got["max"] != 0 {
		t.Errorf("空趋势应全为 0：%v", got)
	}
}

func TestThresholdEval(t *testing.T) {
	cases := []struct {
		expr string
		vals map[string]float64
		ok   bool
	}{
		{"p(95)<50", map[string]float64{"p(95)": 49.9}, true},
		{"p(95)<50", map[string]float64{"p(95)": 50}, false},
		{"rate<0.001", map[string]float64{"rate": 0}, true},
		{"rate>0.999", map[string]float64{"rate": 0.99}, false},
		{"count<=2000", map[string]float64{"count": 2000}, true},
		{"max<10000", map[string]float64{"max": 12000}, false},
	}
	for _, c := range cases {
		ok, err := evalThreshold(c.expr, c.vals)
		if err != nil || ok != c.ok {
			t.Errorf("%s %v：ok=%v err=%v，期望 %v", c.expr, c.vals, ok, err, c.ok)
		}
	}
	if _, err := evalThreshold("p95 << 3", nil); err == nil {
		t.Error("非法表达式应报错")
	}
}

// 输出与 lib.js summary() 相同的结构：带 cap 标签的子指标、values 键与阈值判定，perfresult 可直接解析。
func TestSummaryJSONCompatible(t *testing.T) {
	r := newRegistry()
	r.request("get", 200, 12*time.Millisecond, true)
	r.request("get", 500, 80*time.Millisecond, false)
	r.request("query", 200, 30*time.Millisecond, true)
	r.check(true)
	r.check(false)
	r.dropped(3)
	r.iteration()
	r.trendAdd("snapshot_first_list_ms", 120)
	th := map[string][]string{
		"http_req_duration{cap:get}": {"p(95)<50"},
		"http_req_failed{cap:get}":   {"rate<0.001"},
		"dropped_iterations":         {"count<=10"},
	}
	var buf bytes.Buffer
	failed, err := r.writeSummary(&buf, "read", "base", 10*time.Second, th)
	if err != nil {
		t.Fatal(err)
	}
	if failed != 2 {
		t.Errorf("未通过阈值数 = %d，期望 2", failed)
	}
	var out struct {
		Scenario   string    `json:"scenario"`
		Label      string    `json:"label"`
		FinishedAt time.Time `json:"finishedAt"`
		Metrics    map[string]struct {
			Type       string             `json:"type"`
			Values     map[string]float64 `json:"values"`
			Thresholds map[string]struct {
				OK bool `json:"ok"`
			} `json:"thresholds"`
		} `json:"metrics"`
	}
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Scenario != "read" || out.Label != "base" || out.FinishedAt.IsZero() {
		t.Errorf("头部字段不对：%+v", out)
	}
	m := out.Metrics
	if got := m["http_req_duration{cap:get}"].Values["max"]; !near(got, 80) {
		t.Errorf("get max = %v", got)
	}
	if m["http_req_duration{cap:get}"].Thresholds["p(95)<50"].OK {
		t.Error("get p95 阈值应失败")
	}
	if got := m["http_req_failed{cap:get}"].Values["rate"]; !near(got, 0.5) {
		t.Errorf("get 失败率 = %v", got)
	}
	if got := m["http_req_failed"].Values["rate"]; !near(got, 1.0/3) {
		t.Errorf("总失败率 = %v", got)
	}
	if got := m["http_reqs"].Values["count"]; got != 3 {
		t.Errorf("http_reqs count = %v", got)
	}
	if got := m["http_reqs"].Values["rate"]; !near(got, 0.3) {
		t.Errorf("http_reqs rate = %v", got)
	}
	if got := m["checks"].Values["rate"]; !near(got, 0.5) {
		t.Errorf("checks rate = %v", got)
	}
	if got := m["dropped_iterations"].Values["count"]; got != 3 {
		t.Errorf("dropped = %v", got)
	}
	if !m["dropped_iterations"].Thresholds["count<=10"].OK {
		t.Error("dropped 阈值应通过")
	}
	if got := m["snapshot_first_list_ms"].Values["p(95)"]; got != 120 {
		t.Errorf("自定义趋势 = %v", got)
	}
	if m["http_req_duration"].Type != "trend" || m["http_req_failed"].Type != "rate" || m["http_reqs"].Type != "counter" {
		t.Error("指标类型不对")
	}
}

// 引用了未出现的子指标的阈值视为未通过（k6 中没有样本的子指标阈值不判定，这里更严格，避免标签写错被忽略）。
func TestSummaryMissingMetricFails(t *testing.T) {
	r := newRegistry()
	var buf bytes.Buffer
	failed, err := r.writeSummary(&buf, "x", "", time.Second, map[string][]string{"http_req_duration{cap:nope}": {"p(95)<1"}})
	if err != nil || failed != 1 {
		t.Fatalf("failed=%d err=%v", failed, err)
	}
}

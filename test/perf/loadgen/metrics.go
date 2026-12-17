package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"
)

// trend 是 k6 的趋势指标：保存全部样本（毫秒），汇总为 avg、min、med、max、p(90)、p(95)（k6 默认 summaryTrendStats）。
type trend struct{ samples []float64 }

func (t *trend) add(v float64) { t.samples = append(t.samples, v) }

// percentile 与 k6 相同：对排序后的样本线性插值。
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	pos := p / 100 * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	return sorted[lo] + (sorted[hi]-sorted[lo])*(pos-float64(lo))
}

func (t *trend) values() map[string]float64 {
	out := map[string]float64{"avg": 0, "min": 0, "med": 0, "max": 0, "p(90)": 0, "p(95)": 0, "p(99)": 0}
	if len(t.samples) == 0 {
		return out
	}
	s := append([]float64(nil), t.samples...)
	sort.Float64s(s)
	sum := 0.0
	for _, v := range s {
		sum += v
	}
	out["avg"] = sum / float64(len(s))
	out["min"] = s[0]
	out["max"] = s[len(s)-1]
	out["med"] = percentile(s, 50)
	out["p(90)"] = percentile(s, 90)
	out["p(95)"] = percentile(s, 95)
	out["p(99)"] = percentile(s, 99)
	return out
}

// rate 是 k6 的比率指标（passes / fails）。
type rate struct{ passes, fails int64 }

func (r *rate) add(ok bool) {
	if ok {
		r.passes++
	} else {
		r.fails++
	}
}

func (r *rate) values() map[string]float64 {
	v := 0.0
	if n := r.passes + r.fails; n > 0 {
		v = float64(r.passes) / float64(n)
	}
	return map[string]float64{"rate": v, "passes": float64(r.passes), "fails": float64(r.fails)}
}

// registry 汇总一次运行的全部指标，名称与 k6 一致：http_req_duration、http_req_failed、http_reqs、iterations、checks、
// dropped_iterations、vus_max，以及带 {cap:<动词>} 标签的子指标与场景自定义趋势。并发安全。
type registry struct {
	mu        sync.Mutex
	trends    map[string]*trend
	rates     map[string]*rate // http_req_failed 记录"失败"为 pass（与 k6 相同：rate = 失败比例）
	counters  map[string]int64
	checks    rate
	failedChk map[string]int
	vusMax    int
	started   time.Time // 计时起点（setup 之后）
}

// markStart 记录计时起点；只记录第一次。
func (r *registry) markStart() {
	r.mu.Lock()
	if r.started.IsZero() {
		r.started = time.Now()
	}
	r.mu.Unlock()
}

func (r *registry) startedAt() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.started
}

func newRegistry() *registry {
	return &registry{trends: map[string]*trend{}, rates: map[string]*rate{}, counters: map[string]int64{}, failedChk: map[string]int{}}
}

func (r *registry) trendLocked(name string) *trend {
	t := r.trends[name]
	if t == nil {
		t = &trend{}
		r.trends[name] = t
	}
	return t
}

func (r *registry) rateLocked(name string) *rate {
	x := r.rates[name]
	if x == nil {
		x = &rate{}
		r.rates[name] = x
	}
	return x
}

// request 记录一次 HTTP 请求：cap 为标签（动词），ok 表示状态码在预期之内。
func (r *registry) request(cap string, _ int, d time.Duration, ok bool) {
	ms := float64(d) / float64(time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trendLocked("http_req_duration").add(ms)
	r.rateLocked("http_req_failed").add(!ok)
	r.counters["http_reqs"]++
	if cap != "" {
		r.trendLocked("http_req_duration{cap:" + cap + "}").add(ms)
		r.rateLocked("http_req_failed{cap:" + cap + "}").add(!ok)
		r.counters["http_reqs{cap:"+cap+"}"]++
	}
}

// checkNamed 记录一个检查；失败时按名称计数，便于定位。
func (r *registry) checkNamed(name string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checks.add(ok)
	if !ok {
		r.failedChk[name]++
	}
}

func (r *registry) check(ok bool) { r.checkNamed("", ok) }

func (r *registry) dropped(n int64) {
	r.mu.Lock()
	r.counters["dropped_iterations"] += n
	r.mu.Unlock()
}

func (r *registry) iteration() {
	r.mu.Lock()
	r.counters["iterations"]++
	r.mu.Unlock()
}

func (r *registry) trendAdd(name string, ms float64) {
	r.mu.Lock()
	r.trendLocked(name).add(ms)
	r.mu.Unlock()
}

func (r *registry) noteVUs(n int) {
	r.mu.Lock()
	r.vusMax = max(r.vusMax, n)
	r.mu.Unlock()
}

func (r *registry) droppedCount() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counters["dropped_iterations"]
}

func (r *registry) iterationCount() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counters["iterations"]
}

func (r *registry) checkFails() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.checks.fails
}

func (r *registry) failedChecks() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]int{}
	for k, v := range r.failedChk {
		out[k] = v
	}
	return out
}

func (r *registry) httpFails() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if x := r.rates["http_req_failed"]; x != nil {
		return x.passes
	}
	return 0
}

// metricOut 是结果 JSON 中的一个指标（k6 handleSummary 的 data.metrics[name] 结构的子集）。
type metricOut struct {
	Type       string                 `json:"type"`
	Contains   string                 `json:"contains,omitempty"`
	Values     map[string]float64     `json:"values"`
	Thresholds map[string]thresholdOK `json:"thresholds,omitempty"`
}

type thresholdOK struct {
	OK bool `json:"ok"`
}

// snapshot 汇总全部指标；elapsed 用于计算计数器的 rate（次/秒）。
func (r *registry) snapshot(elapsed time.Duration) map[string]*metricOut {
	r.mu.Lock()
	defer r.mu.Unlock()
	secs := elapsed.Seconds()
	if secs <= 0 {
		secs = 1
	}
	out := map[string]*metricOut{}
	for name, t := range r.trends {
		out[name] = &metricOut{Type: "trend", Contains: "time", Values: t.values()}
	}
	for name, x := range r.rates {
		out[name] = &metricOut{Type: "rate", Values: x.values()}
	}
	for name, n := range r.counters {
		out[name] = &metricOut{Type: "counter", Values: map[string]float64{"count": float64(n), "rate": float64(n) / secs}}
	}
	if r.checks.passes+r.checks.fails > 0 {
		out["checks"] = &metricOut{Type: "rate", Values: r.checks.values()}
	}
	if _, ok := out["dropped_iterations"]; !ok {
		out["dropped_iterations"] = &metricOut{Type: "counter", Values: map[string]float64{"count": 0, "rate": 0}}
	}
	if _, ok := out["iterations"]; !ok {
		out["iterations"] = &metricOut{Type: "counter", Values: map[string]float64{"count": 0, "rate": 0}}
	}
	out["vus_max"] = &metricOut{Type: "gauge", Values: map[string]float64{"value": float64(r.vusMax)}}
	return out
}

var reThreshold = regexp.MustCompile(`^\s*([a-z]+|p\(\d+(?:\.\d+)?\))\s*(<=|>=|<|>|==)\s*(-?\d+(?:\.\d+)?)\s*$`)

// evalThreshold 判定 k6 阈值表达式（如 "p(95)<50"、"rate<0.001"、"count<=2000"）。
func evalThreshold(expr string, vals map[string]float64) (bool, error) {
	m := reThreshold.FindStringSubmatch(expr)
	if m == nil {
		return false, fmt.Errorf("无法解析阈值表达式 %q", expr)
	}
	want, _ := strconv.ParseFloat(m[3], 64)
	v, ok := vals[m[1]]
	if !ok {
		return false, fmt.Errorf("阈值 %q 引用的统计量不存在", expr)
	}
	switch m[2] {
	case "<":
		return v < want, nil
	case "<=":
		return v <= want, nil
	case ">":
		return v > want, nil
	case ">=":
		return v >= want, nil
	default:
		return v == want, nil
	}
}

// summaryOut 与 test/perf/k6/lib.js summary() 写出的结构相同，由 test/perf/perfresult 解析。
type summaryOut struct {
	Scenario   string                `json:"scenario"`
	Label      string                `json:"label"`
	FinishedAt time.Time             `json:"finishedAt"`
	Driver     string                `json:"driver"`
	Metrics    map[string]*metricOut `json:"metrics"`
}

// writeSummary 判定阈值并写出结果 JSON，返回未通过的阈值数。阈值引用的指标没有样本时判为未通过。
func (r *registry) writeSummary(w io.Writer, scenario, label string, elapsed time.Duration, thresholds map[string][]string) (int, error) {
	metrics := r.snapshot(elapsed)
	failed := 0
	for name, exprs := range thresholds {
		m := metrics[name]
		if m == nil {
			m = &metricOut{Type: "trend", Values: map[string]float64{}}
			metrics[name] = m
		}
		if m.Thresholds == nil {
			m.Thresholds = map[string]thresholdOK{}
		}
		for _, e := range exprs {
			ok, err := evalThreshold(e, m.Values)
			if err != nil {
				ok = false
			}
			if !ok {
				failed++
			}
			m.Thresholds[e] = thresholdOK{OK: ok}
		}
	}
	out := summaryOut{Scenario: scenario, Label: label, FinishedAt: time.Now().UTC(), Driver: "loadgen", Metrics: metrics}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return failed, fmt.Errorf("写出结果：%w", err)
	}
	return failed, nil
}

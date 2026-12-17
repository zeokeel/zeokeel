package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"
)

// Metric 是一个场景中一个指标的一个统计量，例如 read / http_req_duration{cap:get} / p(95)。
type Metric struct {
	Scenario string
	Name     string
	Stat     string
	Value    float64
}

// Threshold 是 k6 阈值的判定结果。
type Threshold struct {
	Scenario string
	Metric   string
	Expr     string
	OK       bool
}

// Summary 是一个 k6 场景的结果（test/perf/k6/lib.js summary() 写出的 JSON）。
type Summary struct {
	Scenario   string
	Label      string
	FinishedAt time.Time
	Metrics    []Metric
	Thresholds []Threshold
}

// ParseSummary 解析 k6 handleSummary 结果：{"scenario", "label", "finishedAt", "metrics": {名称: {"values": {统计量: 值},
// "thresholds": {表达式: {"ok": bool}}}}}。
func ParseSummary(r io.Reader) (*Summary, error) {
	var raw struct {
		Scenario   string    `json:"scenario"`
		Label      string    `json:"label"`
		FinishedAt time.Time `json:"finishedAt"`
		Metrics    map[string]struct {
			Values     map[string]float64 `json:"values"`
			Thresholds map[string]struct {
				OK bool `json:"ok"`
			} `json:"thresholds"`
		} `json:"metrics"`
	}
	if err := json.NewDecoder(r).Decode(&raw); err != nil {
		return nil, fmt.Errorf("解析 k6 结果：%w", err)
	}
	if raw.Scenario == "" {
		return nil, errors.New("k6 结果缺少 scenario（应由 test/perf/k6/lib.js 的 summary() 写出）")
	}
	s := &Summary{Scenario: raw.Scenario, Label: raw.Label, FinishedAt: raw.FinishedAt}
	for name, m := range raw.Metrics {
		for stat, v := range m.Values {
			s.Metrics = append(s.Metrics, Metric{Scenario: raw.Scenario, Name: name, Stat: stat, Value: v})
		}
		for expr, th := range m.Thresholds {
			s.Thresholds = append(s.Thresholds, Threshold{Scenario: raw.Scenario, Metric: name, Expr: expr, OK: th.OK})
		}
	}
	sortMetrics(s.Metrics)
	sort.Slice(s.Thresholds, func(i, j int) bool {
		a, b := s.Thresholds[i], s.Thresholds[j]
		return a.Metric+a.Expr < b.Metric+b.Expr
	})
	return s, nil
}

func sortMetrics(ms []Metric) {
	sort.Slice(ms, func(i, j int) bool {
		a, b := ms[i], ms[j]
		if a.Scenario != b.Scenario {
			return a.Scenario < b.Scenario
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Stat < b.Stat
	})
}

// FailedThresholds 返回未通过的阈值。
func FailedThresholds(ths []Threshold) []Threshold {
	var out []Threshold
	for _, t := range ths {
		if !t.OK {
			out = append(out, t)
		}
	}
	return out
}

const (
	notCompared = iota
	higherIsWorse
	lowerIsWorse
)

// failRateTolerance 是失败率的绝对容差（第 17.2 节写入失败率 < 0.1% 的同一量级）。
const failRateTolerance = 0.001

// polarity 判断统计量的方向：延迟（*_duration、*_ms 的 avg / med / p(x) / max）与失败率、丢弃的迭代越高越差；
// 吞吐（http_reqs、iterations 的 rate）与检查通过率越低越差；其他统计量不比较。
func polarity(name, stat string) int {
	base, _, _ := strings.Cut(name, "{")
	switch {
	case strings.HasSuffix(base, "_duration") || strings.HasSuffix(base, "_ms"):
		if stat == "avg" || stat == "med" || stat == "max" || strings.HasPrefix(stat, "p(") {
			return higherIsWorse
		}
	case base == "http_req_failed" && stat == "rate", base == "dropped_iterations" && stat == "count":
		return higherIsWorse
	case (base == "http_reqs" || base == "iterations" || base == "checks") && stat == "rate":
		return lowerIsWorse
	}
	return notCompared
}

// Diff 是一个统计量在基线与本次之间的变化。Change 为相对变化（基线为 0 时，有变化记为 ±1）。
type Diff struct {
	Scenario  string
	Name      string
	Stat      string
	Base      float64
	Cur       float64
	Change    float64
	Regressed bool
}

// Compare 比较两次运行中都出现、且有方向的统计量；变差超过相对容差 tolerance 判为回退
// （失败率按绝对容差 0.1 个百分点判断）。
func Compare(base, cur []Metric, tolerance float64) []Diff {
	idx := map[string]float64{}
	for _, m := range base {
		idx[m.Scenario+"\x00"+m.Name+"\x00"+m.Stat] = m.Value
	}
	var out []Diff
	for _, m := range cur {
		p := polarity(m.Name, m.Stat)
		b, ok := idx[m.Scenario+"\x00"+m.Name+"\x00"+m.Stat]
		if p == notCompared || !ok {
			continue
		}
		d := Diff{Scenario: m.Scenario, Name: m.Name, Stat: m.Stat, Base: b, Cur: m.Value}
		switch {
		case b != 0:
			d.Change = (m.Value - b) / math.Abs(b)
		case m.Value > 0:
			d.Change = 1
		case m.Value < 0:
			d.Change = -1
		}
		worse := d.Change
		if p == lowerIsWorse {
			worse = -d.Change
		}
		base, _, _ := strings.Cut(m.Name, "{")
		switch {
		case base == "http_req_failed":
			d.Regressed = m.Value-b > failRateTolerance
		case b == 0:
			d.Regressed = worse > 0
		default:
			d.Regressed = worse > tolerance
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return a.Scenario+a.Name+a.Stat < b.Scenario+b.Name+b.Stat
	})
	return out
}

// FormatDiffs 输出对比表。
func FormatDiffs(diffs []Diff) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-10s %-48s %-8s %12s %12s %9s\n", "场景", "指标", "统计量", "基线", "本次", "变化")
	for _, d := range diffs {
		mark := ""
		if d.Regressed {
			mark = "  回退"
		}
		fmt.Fprintf(&b, "%-10s %-48s %-8s %12.3f %12.3f %+8.1f%%%s\n", d.Scenario, d.Name, d.Stat, d.Base, d.Cur, d.Change*100, mark)
	}
	return b.String()
}

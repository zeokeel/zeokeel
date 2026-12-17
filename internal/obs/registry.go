package obs

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Counter 是只增的计数器。
type Counter interface {
	Inc()
	Add(v float64) // v < 0 时忽略
}

// Gauge 是可增减的仪表。
type Gauge interface {
	Set(v float64)
	Inc()
	Dec()
	Add(v float64)
}

// Observer 记录直方图样本。
type Observer interface {
	Observe(v float64)
}

// DefBuckets 是默认的直方图桶（秒）。
var DefBuckets = prometheus.DefBuckets

// Registry 包装 prometheus.Registry，并记录经 obs 注册的指标族（用于 Names / Value）。
type Registry struct {
	prom *prometheus.Registry

	mu     sync.Mutex
	names  []string
	labels map[string][]string // 指标名 → 标签名（按声明顺序）
}

// NewRegistry 创建注册表，默认注册 Go 运行时与进程收集器。
func NewRegistry() *Registry {
	p := prometheus.NewRegistry()
	p.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return &Registry{prom: p, labels: map[string][]string{}}
}

// Prometheus 返回底层注册表，供注册其他收集器（如 pgxpool 指标）。
func (r *Registry) Prometheus() *prometheus.Registry { return r.prom }

func (r *Registry) register(name string, labels []string, c prometheus.Collector) error {
	if err := r.prom.Register(c); err != nil {
		if errors.As(err, new(prometheus.AlreadyRegisteredError)) {
			return fmt.Errorf("指标 %s 重复注册: %w", name, err)
		}
		return fmt.Errorf("注册指标 %s: %w", name, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names = append(r.names, name)
	r.labels[name] = slices.Clone(labels)
	return nil
}

// Names 返回经 obs 注册的全部指标名（不含 Go 运行时、进程等外部收集器）。
func (r *Registry) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.names)
}

// Value 返回某个序列的当前值（直方图返回样本数）；不存在时 ok 为 false。主要用于测试与诊断。
func (r *Registry) Value(name string, labelValues ...string) (v float64, ok bool) {
	r.mu.Lock()
	labels, known := r.labels[name]
	r.mu.Unlock()
	if !known || len(labels) != len(labelValues) {
		return 0, false
	}
	want := make(map[string]string, len(labels))
	for i, l := range labels {
		want[l] = labelValues[i]
	}
	fams, err := r.prom.Gather()
	if err != nil {
		return 0, false
	}
	for _, f := range fams {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			if !labelsMatch(m.GetLabel(), want) {
				continue
			}
			switch {
			case m.Counter != nil:
				return m.GetCounter().GetValue(), true
			case m.Gauge != nil:
				return m.GetGauge().GetValue(), true
			case m.Histogram != nil:
				return float64(m.GetHistogram().GetSampleCount()), true
			}
		}
	}
	return 0, false
}

func labelsMatch[L interface {
	GetName() string
	GetValue() string
}](got []L, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for _, l := range got {
		if w, ok := want[l.GetName()]; !ok || w != l.GetValue() {
			return false
		}
	}
	return true
}

type noopMetric struct{}

func (noopMetric) Inc()            {}
func (noopMetric) Dec()            {}
func (noopMetric) Add(float64)     {}
func (noopMetric) Set(float64)     {}
func (noopMetric) Observe(float64) {}

// counter 忽略负增量（prometheus.Counter 遇到负值会 panic）。
type counter struct{ c prometheus.Counter }

func (c counter) Inc() { c.c.Inc() }
func (c counter) Add(v float64) {
	if v < 0 {
		return
	}
	c.c.Add(v)
}

// CounterVec 是带标签的计数器族。
type CounterVec struct{ v *prometheus.CounterVec }

// WithLabelValues 按标签顺序取得计数器；标签数量不符时返回空操作。
func (v *CounterVec) WithLabelValues(values ...string) Counter {
	c, err := v.v.GetMetricWithLabelValues(values...)
	if err != nil {
		return noopMetric{}
	}
	return counter{c}
}

// GaugeVec 是带标签的仪表族。
type GaugeVec struct{ v *prometheus.GaugeVec }

// WithLabelValues 按标签顺序取得仪表；标签数量不符时返回空操作。
func (v *GaugeVec) WithLabelValues(values ...string) Gauge {
	g, err := v.v.GetMetricWithLabelValues(values...)
	if err != nil {
		return noopMetric{}
	}
	return g
}

// HistogramVec 是带标签的直方图族。
type HistogramVec struct{ v *prometheus.HistogramVec }

// WithLabelValues 按标签顺序取得直方图；标签数量不符时返回空操作。
func (v *HistogramVec) WithLabelValues(values ...string) Observer {
	h, err := v.v.GetMetricWithLabelValues(values...)
	if err != nil {
		return noopMetric{}
	}
	return h
}

// MetricsHandler 返回输出 /metrics 的 HTTP 处理器（promhttp，按 Accept 协商格式）。
func MetricsHandler(r *Registry) http.Handler {
	return promhttp.HandlerFor(r.prom, promhttp.HandlerOpts{})
}

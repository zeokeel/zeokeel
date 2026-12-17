package obs

import "github.com/prometheus/client_golang/prometheus"

// Metrics 是规格第 15.7 节列出的全部指标。禁止把能力 ID 或对象名（backfill 的 object 除外，规格明确列出）
// 作为标签；verb_class、outcome 的取值见第 15.7 节。
type Metrics struct {
	CapabilityCalls       *CounterVec   // app, verb_class, channel, outcome
	CapabilityDuration    *HistogramVec // app, verb_class, channel
	HTTPRequests          *CounterVec   // route, status
	HTTPDuration          *HistogramVec // route, status
	DBPoolAcquired        *GaugeVec     // pool
	DBPoolIdle            *GaugeVec     // pool
	DBPoolWait            *HistogramVec // pool
	JobsQueued            *GaugeVec     // queue
	JobsRunning           *GaugeVec     // queue
	JobsFailed            *CounterVec   // queue
	JobLag                *GaugeVec     // queue
	OutboxPending         *GaugeVec     // app
	MigrationRunning      *GaugeVec     // app
	MigrationPaused       *GaugeVec     // app
	AuditDropped          Counter       // 无标签
	BackfillRemainingRows *GaugeVec     // app, object
	SnapshotNumber        *GaugeVec     // app
	ConfirmationsPending  Gauge
	AuthFailures          *CounterVec // method
	// Agent / 计费 / 沙箱（第 15.7 节，ADR-248）
	AgentTasks            *GaugeVec     // state
	AgentTurnDuration     *HistogramVec // outcome
	BudgetRejections      *CounterVec   // reason
	SandboxRuntimesActive *GaugeVec     // state
	SandboxExecDuration   *HistogramVec // outcome
	SandboxEgressBytes    *CounterVec   // direction
}

// LongBuckets 是 Agent 回合与沙箱命令耗时的直方图桶（秒）：模型回合常见 1–120 秒，命令最长 600 秒。
var LongBuckets = []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600}

// MetricNames 是第 15.7 节的全部指标名。
// 表中 "zeokeel_http_requests_total / _duration_seconds" 等缩写按 "替换最后一段" 展开。
var MetricNames = []string{
	"zeokeel_capability_calls_total",
	"zeokeel_capability_duration_seconds",
	"zeokeel_http_requests_total",
	"zeokeel_http_request_duration_seconds",
	"zeokeel_db_pool_acquired",
	"zeokeel_db_pool_idle",
	"zeokeel_db_pool_wait_seconds",
	"zeokeel_jobs_queued",
	"zeokeel_jobs_running",
	"zeokeel_jobs_failed_total",
	"zeokeel_job_lag_seconds",
	"zeokeel_outbox_pending",
	"zeokeel_migration_running",
	"zeokeel_backfill_remaining_rows",
	"zeokeel_snapshot_number",
	"zeokeel_confirmations_pending",
	"zeokeel_auth_failures_total",
	"zeokeel_migration_paused",
	"zeokeel_audit_dropped_total",
	"zeokeel_agent_tasks",
	"zeokeel_agent_turn_duration_seconds",
	"zeokeel_budget_rejections_total",
	"zeokeel_sandbox_runtimes_active",
	"zeokeel_sandbox_exec_duration_seconds",
	"zeokeel_sandbox_egress_bytes_total",
}

// NewMetrics 在 reg 中注册全部指标。
func NewMetrics(reg *Registry) (*Metrics, error) {
	b := &builder{reg: reg}
	m := &Metrics{
		CapabilityCalls:       b.counter(MetricNames[0], "能力调用次数", "app", "verb_class", "channel", "outcome"),
		CapabilityDuration:    b.histogram(MetricNames[1], "能力调用耗时（秒）", "app", "verb_class", "channel"),
		HTTPRequests:          b.counter(MetricNames[2], "HTTP 请求数", "route", "status"),
		HTTPDuration:          b.histogram(MetricNames[3], "HTTP 请求耗时（秒）", "route", "status"),
		DBPoolAcquired:        b.gauge(MetricNames[4], "连接池中已借出的连接数", "pool"),
		DBPoolIdle:            b.gauge(MetricNames[5], "连接池中的空闲连接数", "pool"),
		DBPoolWait:            b.histogram(MetricNames[6], "获取连接的等待时间（秒）", "pool"),
		JobsQueued:            b.gauge(MetricNames[7], "排队中的任务数", "queue"),
		JobsRunning:           b.gauge(MetricNames[8], "执行中的任务数", "queue"),
		JobsFailed:            b.counter(MetricNames[9], "失败的任务数", "queue"),
		JobLag:                b.gauge(MetricNames[10], "最老的就绪任务的等待时间（秒）", "queue"),
		OutboxPending:         b.gauge(MetricNames[11], "待投递的 outbox 事件数", "app"),
		MigrationRunning:      b.gauge(MetricNames[12], "执行中的迁移（0 或 1）", "app"),
		BackfillRemainingRows: b.gauge(MetricNames[13], "回填剩余行数", "app", "object"),
		SnapshotNumber:        b.gauge(MetricNames[14], "当前快照号", "app"),
		AuthFailures:          b.counter(MetricNames[16], "认证失败次数", "method"),
		MigrationPaused:       b.gauge(MetricNames[17], "暂停的迁移（锁等待退避、回填暂停或等待人工处理时为 1）", "app"),
		AgentTasks:            b.gauge(MetricNames[19], "未结束的 Agent 任务数（blocked 只计近 24 小时进入阻塞的）", "state"),
		AgentTurnDuration:     b.histogramBuckets(MetricNames[20], "Agent 回合耗时（秒）", LongBuckets, "outcome"),
		BudgetRejections:      b.counter(MetricNames[21], "预算拒绝次数", "reason"),
		SandboxRuntimesActive: b.gauge(MetricNames[22], "会话运行时数（failed 只计近 15 分钟失败的）", "state"),
		SandboxExecDuration:   b.histogramBuckets(MetricNames[23], "沙箱命令耗时（秒）", LongBuckets, "outcome"),
		SandboxEgressBytes:    b.counter(MetricNames[24], "沙箱出网字节数", "direction"),
	}
	cp := b.gauge(MetricNames[15], "待确认的操作数")
	ad := b.counter(MetricNames[18], "读审计丢弃的条数（队列满、写入器已关闭或写入失败）")
	if b.err != nil {
		return nil, b.err
	}
	m.ConfirmationsPending = cp.WithLabelValues()
	m.AuditDropped = ad.WithLabelValues()
	return m, nil
}

type builder struct {
	reg *Registry
	err error
}

func (b *builder) add(name string, labels []string, c prometheus.Collector) {
	if err := b.reg.register(name, labels, c); err != nil && b.err == nil {
		b.err = err
	}
}

func (b *builder) counter(name, help string, labels ...string) *CounterVec {
	v := prometheus.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, labels)
	b.add(name, labels, v)
	return &CounterVec{v}
}

func (b *builder) gauge(name, help string, labels ...string) *GaugeVec {
	v := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: name, Help: help}, labels)
	b.add(name, labels, v)
	return &GaugeVec{v}
}

func (b *builder) histogram(name, help string, labels ...string) *HistogramVec {
	return b.histogramBuckets(name, help, DefBuckets, labels...)
}

func (b *builder) histogramBuckets(name, help string, buckets []float64, labels ...string) *HistogramVec {
	v := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: name, Help: help, Buckets: buckets}, labels)
	b.add(name, labels, v)
	return &HistogramVec{v}
}

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// outboxBatch 是每次分发读取的事件数（第 11.2 节）。
const outboxBatch = 500

// Subscriber 是一个（事件，订阅者）对应的任务（第 11.3 节）。
type Subscriber struct {
	Name string // 订阅者名，用于 unique_key = <outbox id>:<订阅者名>
	Job  queue.NewJob
}

// EventSubscriber 是由其他模块登记的事件订阅者（如 search.index，第 13.2.2 节）。
// 它不受 zeokeelnoautomation 影响；Match 为真时以 Payload 的 JSON 入队一个任务。
type EventSubscriber struct {
	Name        string
	Queue       string
	Kind        string
	MaxAttempts int // 0 为队列默认
	Match       func(ev *CloudEvent) bool
	Payload     func(app string, ev *CloudEvent) any
}

// AddSubscriber 登记事件订阅者（在 dispatcher 启动前调用）。
func (e *Engine) AddSubscriber(s EventSubscriber) {
	e.sysMu.Lock()
	defer e.sysMu.Unlock()
	e.extraSubs = append(e.extraSubs, s)
}

// subscribers 计算事件的订阅者。defs 为当前快照（可为 nil：应用未发布），hasWaiting 表示应用中存在 waiting 的实例。
func (e *Engine) subscribers(app string, outboxID uuid.UUID, ev *CloudEvent, defs *AppDefs, hasWaiting bool, disabledHooks ...string) []Subscriber {
	var out []Subscriber
	add := func(name, q, kind string, payload any, maxAttempts int) {
		b, _ := json.Marshal(payload)
		out = append(out, Subscriber{Name: name, Job: queue.NewJob{Queue: q, Kind: kind, AppKey: app, Payload: b,
			UniqueKey: outboxID.String() + ":" + name, MaxAttempts: maxAttempts}})
	}
	// zeokeelnoautomation：不触发、不唤醒流程，其他订阅者照常（第 5.7.2 节）
	noAuto := ev.Extensions["zeokeelnoautomation"] == true
	if defs != nil && !noAuto {
		for _, wf := range defs.SortedWorkflows() {
			if len(wf.On) == 0 || !matchesAny(wf.On, ev) {
				continue
			}
			if ev.Depth >= contract.MaxChainDepth {
				e.d.Logger.Warn("流程链深度超过上限，不再触发", "app", app, "workflow", wf.ID, "event", ev.ID, "depth", ev.Depth)
				continue
			}
			add("workflow.trigger:"+wf.ID, queue.QueueWorkflow, KindWorkflowTrigger,
				triggerPayload{App: app, WorkflowID: wf.ID, OutboxID: outboxID.String(), Event: ev}, 0)
		}
	}
	if hasWaiting && !noAuto {
		add("workflow.listen", queue.QueueWorkflow, KindWorkflowListen, listenPayload{App: app, OutboxID: outboxID.String(), Event: ev}, 0)
	}
	if defs != nil {
		off := map[string]bool{}
		for _, n := range disabledHooks {
			off[n] = true
		}
		for _, w := range defs.Webhooks {
			if w.Subscribes(ev.Type) && !off[w.Name] {
				add("webhook:"+w.Name, queue.QueueWebhook, KindWebhookDeliver, webhookPayload{App: app, Name: w.Name, Event: ev}, webhookMaxAttempts)
			}
		}
	}
	if e.slaSubscriber(ev, defs) { // 服务时限计时（sla.go）
		add("sla.eval", queue.QueueDefault, KindSLAEval, slaEvalPayload{App: app, Event: ev}, 0)
	}
	e.sysMu.Lock()
	extra := e.extraSubs
	e.sysMu.Unlock()
	for _, s := range extra {
		if s.Match(ev) {
			add(s.Name, s.Queue, s.Kind, s.Payload(app, ev), s.MaxAttempts)
		}
	}
	if ev.Type == e.prefix+".approval.completed" {
		var d struct {
			InstanceID string `json:"instanceId"`
			Result     string `json:"result"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.Result == "approved" {
			if id, err := uuid.Parse(d.InstanceID); err == nil {
				add("approval.execute", queue.QueueDefault, KindApprovalExecute, approvalExecPayload{App: app, InstanceID: id}, 0)
			}
		}
	}
	return out
}

// DispatchApp 分发应用的一批 outbox 事件（第 11.2 节）：一个 zeokeel_app_<key>_rw 事务中取事务级 advisory lock，
// 读取最多 500 条未分发事件，为每个（事件，订阅者）入队任务（整批一条语句），标记 dispatched_at 后提交。
// 返回本批分发的事件数；其他实例正在分发时返回 0。
func (e *Engine) DispatchApp(ctx context.Context, app string) (int, error) {
	defs, err := e.d.Defs.Current(ctx, app)
	if err != nil && !errors.Is(err, ErrNotPublished) {
		return 0, err
	}
	count := 0
	err = appTx(ctx, e.d.DB, app, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		count = 0
		var locked bool
		if err := tx.QueryRow(ctx, pq("outbox_lock"), app).Scan(&locked); err != nil {
			return err
		}
		if !locked {
			return nil
		}
		rows, err := tx.Query(ctx, sqlq("outbox_pending", n), outboxBatch)
		if err != nil {
			return err
		}
		type item struct {
			id uuid.UUID
			ev *CloudEvent
		}
		var items []item
		for rows.Next() {
			var it item
			var raw []byte
			if err := rows.Scan(&it.id, &raw); err != nil {
				rows.Close()
				return err
			}
			it.ev = &CloudEvent{}
			if err := json.Unmarshal(raw, it.ev); err != nil {
				e.d.Logger.Error("outbox 事件无法解析，跳过", "app", app, "id", it.id, "err", err)
				it.ev = nil
			}
			items = append(items, it)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(items) == 0 {
			return nil
		}
		var hasWaiting bool
		if err := tx.QueryRow(ctx, sqlq("has_waiting", n)).Scan(&hasWaiting); err != nil {
			return err
		}
		var disabled []string
		if defs != nil && len(defs.Webhooks) > 0 {
			if disabled, err = disabledWebhooks(ctx, tx, n); err != nil {
				return err
			}
		}
		ids := make([]uuid.UUID, 0, len(items))
		var jobs []queue.NewJob
		for _, it := range items {
			ids = append(ids, it.id)
			if it.ev == nil {
				continue
			}
			for _, s := range e.subscribers(app, it.id, it.ev, defs, hasWaiting, disabled...) {
				jobs = append(jobs, s.Job)
			}
		}
		// 整批任务一条语句入队（ADR-537）
		if err := queue.EnqueueMany(ctx, tx, jobs); err != nil {
			return fmt.Errorf("为 %d 条事件的订阅者入队: %w", len(items), err)
		}
		if _, err := tx.Exec(ctx, sqlq("outbox_mark_dispatched", n), ids); err != nil {
			return err
		}
		count = len(items)
		return nil
	})
	return count, err
}

// ActiveApps 列出 active 应用（平台事务）。
func (e *Engine) ActiveApps(ctx context.Context) ([]string, error) {
	var out []string
	err := e.q.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, pq("active_apps"))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				return err
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	return out, err
}

// Dispatcher 是 outbox 分发循环：NOTIFY zeokeel_outbox '<key>' 唤醒，另每秒轮询全部 active 应用。
type Dispatcher struct {
	e     *Engine
	poll  time.Duration
	mu    sync.Mutex
	dirty map[string]bool
	wake  chan struct{}
}

// NewDispatcher 创建分发器；poll ≤ 0 时为 1 秒。
func (e *Engine) NewDispatcher(poll time.Duration) *Dispatcher {
	if poll <= 0 {
		poll = time.Second
	}
	return &Dispatcher{e: e, poll: poll, dirty: map[string]bool{}, wake: make(chan struct{}, 1)}
}

// Wake 标记应用有新事件（收到 NOTIFY zeokeel_outbox 时调用）。
func (d *Dispatcher) Wake(app string) {
	d.mu.Lock()
	d.dirty[app] = true
	d.mu.Unlock()
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Run 运行直到 ctx 取消。
func (d *Dispatcher) Run(ctx context.Context) error {
	t := time.NewTicker(d.poll)
	defer t.Stop()
	for {
		var apps []string
		select {
		case <-ctx.Done():
			return nil
		case <-d.wake:
			d.mu.Lock()
			for a := range d.dirty {
				apps = append(apps, a)
			}
			d.dirty = map[string]bool{}
			d.mu.Unlock()
		case <-t.C:
			var err error
			if apps, err = d.e.ActiveApps(ctx); err != nil && ctx.Err() == nil {
				d.e.d.Logger.Error("读取应用列表失败", "err", err)
			}
		}
		for _, app := range apps {
			for {
				n, err := d.e.DispatchApp(ctx, app)
				if err != nil {
					if ctx.Err() == nil {
						d.e.d.Logger.Error("outbox 分发失败", "app", app, "err", err)
					}
					break
				}
				if n < outboxBatch {
					break
				}
			}
		}
	}
}

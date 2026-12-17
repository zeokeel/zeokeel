package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 个人助理定时任务（第 21.13 节，ADR-252）：内置定时任务 agent_routine_tick 每分钟处理到期定时任务。
// 系统任务由调度器锁保证每分钟只入队一次；定时任务行 FOR UPDATE SKIP LOCKED + 运行记录唯一约束保证同一计划时间只触发一次。
// 事件触发（第 21.13.2 节，ADR-284）：outbox 订阅者 agent.routine.event + 平台 RoutineRecordEvent；
// 条件与可读性经 routineRecords 以员工身份调用 <app>.<object>.query 判定。

const (
	taskAgentRoutineTick = "agent_routine_tick"
	// routineEventJobKind 是记录事件触发定时任务的订阅者名与任务类型。
	routineEventJobKind = "agent.routine.event"
	// routineTargetsRefresh 是 "有记录触发定时任务的 应用/对象" 清单的刷新间隔。
	routineTargetsRefresh = 30 * time.Second
)

// routineTicker 是 platform.Service 的定时任务触发入口。
type routineTicker interface {
	RoutineTick(ctx context.Context) (int, error)
}

func routineTickHook(t routineTicker) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		if t == nil {
			return nil
		}
		_, err := t.RoutineTick(ctx)
		return err
	}
}

func (w *wiring) registerRoutineTick() {
	w.wf.AddSystemTask(workflow.SystemTask{Name: taskAgentRoutineTick, Cron: "* * * * *", Run: func(ctx context.Context) error {
		if w.platform == nil {
			return nil
		}
		return routineTickHook(w.platform)(ctx)
	}})
	if w.platform != nil {
		w.platform.SetRoutineRecordSource(routineRecords{
			invoker: func() contract.Invoker { return lateInvoker{w.registry} },
			model:   w.dataModel,
		})
	}
}

// ---- 记录事件订阅者 ----

// routineTargetIndex 是本实例缓存的 "应用/对象" 清单（每 30 秒从库刷新）：只有这些对象的记录事件才入队，避免为每个事件建任务。
type routineTargetIndex struct {
	m atomic.Pointer[map[string]bool]
}

func (x *routineTargetIndex) set(keys []string) {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	x.m.Store(&m)
}

// has 报告该 "应用/对象" 是否有关注它的定时任务。清单尚未加载（启动初期）时放行：
// 平台侧处理时会再按定时任务过滤，宁可多入队也不丢事件（审计 6.3-11）。
func (x *routineTargetIndex) has(key string) bool {
	m := x.m.Load()
	return m == nil || (*m)[key]
}

// routineEventPayload 是 agent.routine.event 任务的载荷。
type routineEventPayload struct {
	EventID  string    `json:"eventId"`
	App      string    `json:"app"`
	Object   string    `json:"object"`
	Type     string    `json:"type"`
	RecordID uuid.UUID `json:"recordId"`
	Changed  []string  `json:"changed,omitempty"`
	Time     time.Time `json:"time"`
}

func (p routineEventPayload) event() platform.RoutineEvent {
	return platform.RoutineEvent{EventID: p.EventID, App: p.App, Object: p.Object, Type: p.Type, RecordID: p.RecordID, Changed: p.Changed, Time: p.Time}
}

// routineEventSubscriber 匹配记录 created / updated / transitioned 事件，且该 应用/对象 上有启用的记录触发定时任务。
// 导入时选择 "不触发自动化"（zeokeelnoautomation）的事件不匹配（第 5.7.2 节）。
func routineEventSubscriber(prefix string, idx *routineTargetIndex) workflow.EventSubscriber {
	kinds := map[string]string{prefix + ".record.created": "created", prefix + ".record.updated": "updated", prefix + ".record.transitioned": "transitioned"}
	parse := func(app string, ev *workflow.CloudEvent) (routineEventPayload, bool) {
		typ, ok := kinds[ev.Type]
		if !ok || ev.Extensions["zeokeelnoautomation"] == true {
			return routineEventPayload{}, false
		}
		key, obj, _ := strings.Cut(ev.Subject, "/")
		var d struct {
			Record struct {
				ID uuid.UUID `json:"id"`
			} `json:"record"`
			Changes map[string]json.RawMessage `json:"changes"`
		}
		if obj == "" || json.Unmarshal(ev.Data, &d) != nil || d.Record.ID == uuid.Nil {
			return routineEventPayload{}, false
		}
		if app == "" {
			app = key
		}
		p := routineEventPayload{EventID: ev.ID, App: app, Object: obj, Type: typ, RecordID: d.Record.ID, Time: ev.Time}
		for k := range d.Changes {
			p.Changed = append(p.Changed, k)
		}
		return p, true
	}
	return workflow.EventSubscriber{Name: routineEventJobKind, Queue: queue.QueueDefault, Kind: routineEventJobKind,
		Match: func(ev *workflow.CloudEvent) bool {
			p, ok := parse("", ev)
			return ok && idx.has(p.App+"/"+p.Object)
		},
		Payload: func(app string, ev *workflow.CloudEvent) any {
			p, _ := parse(app, ev) // app 为分发的应用引用：测试环境为 "<key>@test"，平台据此不触发
			return p
		}}
}

// routineEventSink 是平台侧的事件入口。
type routineEventSink interface {
	RoutineRecordEvent(ctx context.Context, ev platform.RoutineEvent) (int, error)
	RoutineRecordTargets(ctx context.Context) ([]string, error)
}

// startRoutineEvents 登记 agent.routine.event 订阅者与处理器，并在后台每 30 秒刷新匹配清单（worker 角色，须在分发器之前登记）。
func (w *wiring) startRoutineEvents(env *serveEnv) {
	if w.platform == nil {
		return
	}
	var sink routineEventSink = w.platform
	idx := &routineTargetIndex{}
	w.wf.AddSubscriber(routineEventSubscriber(workflow.EventTypePrefix(w.apiGroup), idx))
	w.worker.Handle(routineEventJobKind, queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		var p routineEventPayload
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			return queue.Outcome{}, fmt.Errorf("解析定时任务事件: %w", err)
		}
		n, err := sink.RoutineRecordEvent(ctx, p.event())
		return queue.Outcome{Result: json.RawMessage(fmt.Sprintf(`{"created":%d}`, n))}, err
	}})
	if env == nil || env.spawn == nil {
		return
	}
	env.spawn("routine-event-targets", func(ctx context.Context) error {
		t := time.NewTicker(routineTargetsRefresh)
		defer t.Stop()
		for {
			if keys, err := sink.RoutineRecordTargets(ctx); err == nil {
				idx.set(keys)
			} else if ctx.Err() == nil {
				w.log().Warn("刷新定时任务事件清单失败", "err", err)
			}
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
			}
		}
	})
}

// ---- 以员工身份查询记录 ----

// routineRecords 实现 platform.RoutineRecordSource：以员工身份（调用方给的 ChannelAgent Principal）调用 <app>.<object>.query，
// 字段规则、行级谓词与界面一致；对象显示名与记录标题字段来自当前数据模型。
type routineRecords struct {
	invoker func() contract.Invoker
	model   func(ctx context.Context, app string) (*model.App, error)
}

var _ platform.RoutineRecordSource = routineRecords{}

func (r routineRecords) QueryRecords(ctx context.Context, p *contract.Principal, app, object string, filter json.RawMessage, limit int) (string, []platform.RoutineRecordRef, error) {
	m, err := r.model(ctx, app)
	if err != nil {
		// 只有应用确实不存在时才是 not_found（不重试、静默）；其他错误是暂时错误，事件任务会重试（审计 6.3-10）。
		if ce := contract.AsError(err); errors.Is(err, store.ErrNotFound) || ce.Code == contract.CodeNotFound {
			return "", nil, contract.Errorf(contract.CodeNotFound, "应用 %s 不存在或尚未发布", app)
		}
		return "", nil, contract.Wrap(contract.CodeUnavailable, err, "暂时读不到应用的数据模型，稍后重试")
	}
	o := m.Object(object)
	if o == nil {
		return "", nil, contract.Errorf(contract.CodeNotFound, "对象 %s 不存在", object)
	}
	args := map[string]any{"limit": limit}
	if len(filter) > 0 {
		args["filter"] = filter
	}
	if o.TitleField != "" {
		args["fields"] = []string{o.TitleField}
	}
	raw, _ := json.Marshal(args)
	res, err := r.invoker().Invoke(ctx, p, app+"."+object+".query", raw)
	if err != nil {
		return "", nil, err
	}
	b, err := json.Marshal(res.Value)
	if err != nil {
		return "", nil, fmt.Errorf("解析查询结果: %w", err)
	}
	var out struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return "", nil, fmt.Errorf("解析查询结果: %w", err)
	}
	title := o.Title
	if title == "" {
		title = o.Name
	}
	recs := make([]platform.RoutineRecordRef, 0, len(out.Items))
	for _, it := range out.Items {
		s, _ := it["id"].(string)
		id, err := uuid.Parse(s)
		if err != nil {
			continue
		}
		var t string
		if o.TitleField != "" {
			t = fmt.Sprint(valueOr(it[o.TitleField], ""))
		}
		recs = append(recs, platform.RoutineRecordRef{ID: id, Title: t})
	}
	return title, recs, nil
}

func valueOr(v, def any) any {
	if v == nil {
		return def
	}
	return v
}

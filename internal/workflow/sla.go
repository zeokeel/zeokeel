package workflow

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/worktime"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 服务时限计时（第 11.12 节，ADR-091）：记录事件驱动的 sla.eval 任务与每分钟的 sla_tick 系统任务。

//go:embed sla.sql
var slaSQLText string

var slq = sqlfile.Parse(slaSQLText)

func slaq(name string, n store.AppNames) string {
	return strings.ReplaceAll(slq.Q(name), "{{sys}}", n.SysSchema)
}

const (
	// KindSLAEval 按记录事件推进计时。
	KindSLAEval = "sla.eval"
	// SLATickTask 是每分钟扫描超时与预警的系统任务。
	SLATickTask  = "sla_tick"
	slaTickBatch = 500
)

// SLAFieldWriter 以系统身份写 SLA 写回字段（data 实现，第 3.3 节注入边 workflow → data）：跳过字段可写性检查，
// 走公式、约束、变更历史（action sla）与 record.updated 事件。记录已删除时不写、返回 nil。app 为应用 key。
type SLAFieldWriter interface {
	SetSLAFields(ctx context.Context, app string, env contract.Env, object string, id uuid.UUID, values map[string]any) error
}

type slaEvalPayload struct {
	App   string      `json:"app"`
	Event *CloudEvent `json:"event"`
}

type recordEventData struct {
	Record  map[string]any `json:"record"`
	Changes map[string]any `json:"changes"`
}

// slaEventObject 返回记录事件的对象名与事件名（record.<event>）；不是记录事件时 ok 为 false。
func (e *Engine) slaEventObject(ev *CloudEvent) (object, event string, ok bool) {
	rest, found := strings.CutPrefix(ev.Type, e.prefix+".record.")
	if !found {
		return "", "", false
	}
	switch rest {
	case "created", "updated", "transitioned", "deleted", "restored":
	default:
		return "", "", false
	}
	_, obj, found := strings.Cut(ev.Subject, "/")
	return obj, rest, found
}

// slaSubscriber 判断事件是否需要入队 sla.eval：对象声明了 SLA，且不是只改了 SLA 写回字段的更新（避免循环）。
func (e *Engine) slaSubscriber(ev *CloudEvent, defs *AppDefs) bool {
	if defs == nil || len(defs.SLAs) == 0 {
		return false
	}
	obj, event, ok := e.slaEventObject(ev)
	if !ok || len(defs.SLAs[obj]) == 0 {
		return false
	}
	if event != "updated" {
		return true
	}
	var d recordEventData
	if json.Unmarshal(ev.Data, &d) != nil || len(d.Changes) == 0 {
		return true
	}
	wb := writebackFields(defs.SLAs[obj])
	for k := range d.Changes {
		if !wb[k] {
			return true
		}
	}
	return false
}

// slaCalendar 返回 SLA 使用的日历：SLA 的 calendar，再取应用的 calendar，最后 default。
func (e *Engine) slaCalendar(ctx context.Context, defs *AppDefs, def *SLADef) (*worktime.Calendar, error) {
	name := def.Calendar
	if name == "" {
		name = defs.Calendar
	}
	if name == "" {
		name = expr.DefaultCalendar
	}
	cals := e.d.Expr.CalendarSource()
	if cals == nil {
		return nil, errors.New("未提供工作日历")
	}
	c, err := cals.Calendar(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("工作日历 %s: %w", name, err)
	}
	return c, nil
}

// slaWrite 是一次写回：对象、记录与字段值。
type slaWrite struct {
	Object string
	ID     uuid.UUID
	Values map[string]any
}

func intOf(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

func (e *Engine) handleSLAEval(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p slaEvalPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	if p.Event == nil {
		return queue.Outcome{}, queue.Permanent(errors.New("sla.eval 缺少事件"))
	}
	defs, err := e.d.Defs.Current(ctx, p.App)
	if errors.Is(err, ErrNotPublished) {
		return queue.Outcome{}, nil
	}
	if err != nil {
		return queue.Outcome{}, err
	}
	obj, event, ok := e.slaEventObject(p.Event)
	sdefs := defs.SLAs[obj]
	if !ok || len(sdefs) == 0 {
		return queue.Outcome{}, nil
	}
	var d recordEventData
	if err := json.Unmarshal(p.Event.Data, &d); err != nil || d.Record == nil {
		return queue.Outcome{}, queue.Permanent(fmt.Errorf("记录事件的 data 无效: %v", err))
	}
	id, err := uuid.Parse(fmt.Sprint(d.Record["id"]))
	if err != nil {
		return queue.Outcome{}, queue.Permanent(fmt.Errorf("记录事件缺少 id: %w", err))
	}
	rv := intOf(d.Record["row_version"])
	now := e.d.Now()
	var writes []slaWrite
	err = appTx(ctx, e.d.DB, p.App, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		writes = nil
		objectID := sdefs[0].ObjectID
		if _, err := tx.Exec(ctx, slaq("sla_lock", n), objectID, id); err != nil {
			return err
		}
		clocks, err := loadClocks(ctx, tx, n, objectID, id)
		if err != nil {
			return err
		}
		for _, c := range clocks {
			if rv < c.RowVersion {
				return nil // 更旧的事件：丢弃
			}
		}
		values := map[string]any{}
		for _, def := range sdefs {
			cal, err := e.slaCalendar(ctx, defs, def)
			if err != nil {
				return queue.Permanent(err)
			}
			in, err := e.slaConds(ctx, defs, def, d.Record, event == "deleted")
			if err != nil {
				e.d.Logger.Warn("服务时限条件求值失败，跳过", "app", p.App, "object", obj, "sla", def.Name, "error", err)
				continue
			}
			old := clocks[def.Name]
			c, evs, err := advanceClock(old, in, now, cal, def.WarnBefore)
			if err != nil {
				return queue.Permanent(err)
			}
			if c == nil {
				continue
			}
			c.RowVersion = rv
			if c.RowVersion < 0 {
				c.RowVersion = 0
			}
			if event != "deleted" {
				c.Title = recordTitle(def, d.Record)
				c.NotifyTo = notifySnapshot(def, d.Record)
			}
			if err := saveClock(ctx, tx, n, def, id, c, now); err != nil {
				return err
			}
			for _, ev := range evs {
				if err := e.slaEvent(ctx, tx, p.App, n, def, id, c, ev, now); err != nil {
					return err
				}
			}
			if event != "deleted" {
				slaWriteback(values, def, c)
			}
		}
		if len(values) > 0 {
			writes = append(writes, slaWrite{Object: obj, ID: id, Values: values})
		}
		return nil
	})
	if err != nil {
		return queue.Outcome{}, err
	}
	return queue.Outcome{}, e.applySLAWrites(ctx, p.App, writes)
}

// slaConds 在记录上求值 start / pause / stop / target。
func (e *Engine) slaConds(ctx context.Context, defs *AppDefs, def *SLADef, rec map[string]any, deleted bool) (slaConds, error) {
	if deleted {
		return slaConds{Deleted: true}, nil
	}
	act := expr.Activation{Self: typedSelf(def.Record, rec, defs.Loc), Now: e.d.Now(), Calendar: defs.Calendar,
		User: &expr.User{ID: store.SystemUserID}}
	b := func(p *expr.Program, dflt bool) (bool, error) {
		if p == nil {
			return dflt, nil
		}
		return p.EvalBool(ctx, act)
	}
	var in slaConds
	var err error
	if in.Start, err = b(def.Start, true); err != nil {
		return in, fmt.Errorf("start: %w", err)
	}
	if in.Pause, err = b(def.Pause, false); err != nil {
		return in, fmt.Errorf("pause: %w", err)
	}
	if in.Stop, err = b(def.Stop, false); err != nil {
		return in, fmt.Errorf("stop: %w", err)
	}
	v, err := def.Target.Eval(ctx, act)
	if err != nil {
		return in, fmt.Errorf("target: %w", err)
	}
	d, ok := v.(time.Duration)
	if !ok || d < 0 {
		return in, fmt.Errorf("target 的结果 %v 不是非负时长", v)
	}
	in.Target = d
	return in, nil
}

func recordTitle(def *SLADef, rec map[string]any) string {
	if def.TitleField != "" {
		if s, ok := rec[def.TitleField].(string); ok {
			return s
		}
	}
	return ""
}

// notifySnapshot 记下通知字段的当前取值（扫描时没有记录内容）。
func notifySnapshot(def *SLADef, rec map[string]any) map[string]string {
	out := map[string]string{}
	for _, f := range []string{def.OnWarn.ToField, def.OnBreach.ToField} {
		if f == "" {
			continue
		}
		switch v := rec[f].(type) {
		case string:
			out[f] = v
		case []any: // multiuser
			ids := make([]string, 0, len(v))
			for _, x := range v {
				ids = append(ids, fmt.Sprint(x))
			}
			out[f] = strings.Join(ids, ",")
		}
	}
	return out
}

// slaWriteback 把计时状态放入写回值：截止时间（暂停或停止时为空）与状态。
func slaWriteback(values map[string]any, def *SLADef, c *slaClock) {
	if def.DueField != "" {
		if c.DueAt != nil && c.StoppedAt == nil {
			values[def.DueField] = c.DueAt.UTC().Format(time.RFC3339) // 记录 JSON 表示（第 5.5.4 节）
		} else if c.StoppedAt == nil {
			values[def.DueField] = nil
		}
	}
	if def.StateField != "" {
		if st := c.stateValue(); st != "" {
			values[def.StateField] = st
		}
	}
}

func (e *Engine) applySLAWrites(ctx context.Context, app string, writes []slaWrite) error {
	if e.d.SLAFields == nil {
		return nil
	}
	key, env := store.SplitAppRef(app)
	for _, w := range writes {
		if err := e.d.SLAFields.SetSLAFields(ctx, key, env, w.Object, w.ID, w.Values); err != nil {
			return fmt.Errorf("写回服务时限字段: %w", err)
		}
	}
	return nil
}

func loadClocks(ctx context.Context, tx pgx.Tx, n store.AppNames, objectID string, id uuid.UUID) (map[string]*slaClock, error) {
	rows, err := tx.Query(ctx, slaq("sla_load", n), objectID, id)
	if err != nil {
		return nil, fmt.Errorf("读取服务时限计时: %w", err)
	}
	defer rows.Close()
	out := map[string]*slaClock{}
	for rows.Next() {
		var name string
		c := &slaClock{}
		if err := rows.Scan(append([]any{&name}, c.scanTargets()...)...); err != nil {
			return nil, err
		}
		out[name] = c
	}
	return out, rows.Err()
}

func (c *slaClock) scanTargets() []any {
	return []any{&c.Calendar, &c.Status, &c.Title, &c.StartedAt, &c.SegmentFrom, &c.ElapsedS, &c.PausedS, &c.PausedAt, &c.TargetS, &c.DueAt,
		&c.WarnAt, &c.Warned, &c.BreachedAt, &c.StoppedAt, &c.RowVersion, &c.NotifyTo}
}

func saveClock(ctx context.Context, tx pgx.Tx, n store.AppNames, def *SLADef, id uuid.UUID, c *slaClock, now time.Time) error {
	nt := c.NotifyTo
	if nt == nil {
		nt = map[string]string{}
	}
	_, err := tx.Exec(ctx, slaq("sla_upsert", n), def.ObjectID, id, def.Name, c.Calendar, c.Status, c.Title, c.StartedAt, c.SegmentFrom,
		c.ElapsedS, c.PausedS, c.PausedAt, c.TargetS, c.DueAt, c.WarnAt, c.Warned, c.BreachedAt, c.StoppedAt, c.RowVersion, nt, now)
	if err != nil {
		return fmt.Errorf("保存服务时限计时: %w", err)
	}
	return nil
}

// slaEvent 写 <反转组名>.sla.<kind> 事件，并按 onWarn / onBreach 发通知。
func (e *Engine) slaEvent(ctx context.Context, tx pgx.Tx, app string, n store.AppNames, def *SLADef, id uuid.UUID, c *slaClock, kind string, now time.Time) error {
	data := map[string]any{"sla": def.Name, "title": def.Title, "object": def.ObjectName,
		"record": map[string]any{"id": id.String(), "title": c.Title}, "dueAt": c.DueAt, "elapsedSeconds": c.ElapsedS, "targetSeconds": c.TargetS}
	if c.DueAt == nil {
		data["dueAt"] = nil
	}
	ev, err := NewEvent(e.d.DeploymentID, app, e.prefix+".sla."+kind, appKey(app)+"/"+def.ObjectName, data, now)
	if err != nil {
		return err
	}
	if err := WriteOutbox(ctx, tx, app, ev); err != nil {
		return err
	}
	var to SLANotify
	var title string
	name := c.Title
	if name == "" {
		name = "记录"
	}
	switch kind {
	case slaEventWarning:
		to, title = def.OnWarn, fmt.Sprintf("即将超时：%s（%s）", name, def.Title)
	case slaEventBreached:
		to, title = def.OnBreach, fmt.Sprintf("已超时：%s（%s）", name, def.Title)
	default:
		return nil
	}
	if to.empty() {
		return nil
	}
	users, err := e.slaRecipients(ctx, app, to, c)
	if err != nil || len(users) == 0 {
		return err
	}
	body := ""
	if c.DueAt != nil {
		body = "截止时间：" + c.DueAt.In(e.d.ServerTZ).Format("2006-01-02 15:04")
	}
	link := map[string]string{"app": appKey(app), "object": def.ObjectName, "id": id.String()}
	if appEnv(app).IsTest() {
		link["env"] = string(contract.EnvTest)
	}
	lb, _ := json.Marshal(link)
	return EnqueueNotification(ctx, tx, Notification{App: n.Ref, Users: users, Kind: NotifySLA, Title: title, Body: body, Link: lb},
		"sla:"+ev.ID)
}

func (e *Engine) slaRecipients(ctx context.Context, app string, to SLANotify, c *slaClock) ([]uuid.UUID, error) {
	var out []uuid.UUID
	add := func(ids ...uuid.UUID) {
		for _, u := range ids {
			if u != uuid.Nil && !slices.Contains(out, u) {
				out = append(out, u)
			}
		}
	}
	if to.ToField != "" {
		for _, s := range strings.Split(c.NotifyTo[to.ToField], ",") {
			if u, err := uuid.Parse(strings.TrimSpace(s)); err == nil {
				add(u)
			}
		}
	}
	if to.ToRole != "" && e.d.Directory != nil {
		ids, err := e.d.Directory.RoleMembers(ctx, app, to.ToRole)
		if err != nil {
			return nil, fmt.Errorf("读取角色 %s 的成员: %w", to.ToRole, err)
		}
		add(ids...)
	}
	return out, nil
}

// SLATick 扫描全部应用：到期的计时置为超时，到预警时刻的发预警（每分钟，第 11.12 节）。
func (e *Engine) SLATick(ctx context.Context) error {
	apps, err := e.ActiveApps(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, app := range apps {
		defs, err := e.d.Defs.Current(ctx, app)
		if err != nil || len(defs.SLAs) == 0 {
			continue
		}
		if err := e.slaTickApp(ctx, app, defs); err != nil {
			errs = append(errs, fmt.Errorf("应用 %s: %w", app, err))
		}
	}
	return errors.Join(errs...)
}

func (e *Engine) slaTickApp(ctx context.Context, app string, defs *AppDefs) error {
	byID := map[string]*SLADef{}
	for _, ds := range defs.SLAs {
		for _, d := range ds {
			byID[d.ObjectID+"/"+d.Name] = d
		}
	}
	now := e.d.Now()
	var writes []slaWrite
	err := appTx(ctx, e.d.DB, app, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		writes = nil
		rows, err := tx.Query(ctx, slaq("sla_due", n), now, slaTickBatch)
		if err != nil {
			return fmt.Errorf("扫描服务时限: %w", err)
		}
		type item struct {
			objectID string
			id       uuid.UUID
			name     string
			c        *slaClock
		}
		var items []item
		for rows.Next() {
			it := item{c: &slaClock{}}
			if err := rows.Scan(append([]any{&it.objectID, &it.id, &it.name}, it.c.scanTargets()...)...); err != nil {
				rows.Close()
				return err
			}
			items = append(items, it)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, it := range items {
			def := byID[it.objectID+"/"+it.name]
			if def == nil {
				continue // SLA 已从定义中删除
			}
			evs := tickClock(it.c, now)
			if len(evs) == 0 {
				continue
			}
			if err := saveClock(ctx, tx, n, def, it.id, it.c, now); err != nil {
				return err
			}
			for _, ev := range evs {
				if err := e.slaEvent(ctx, tx, app, n, def, it.id, it.c, ev, now); err != nil {
					return err
				}
			}
			if slices.Contains(evs, slaEventBreached) && def.StateField != "" {
				writes = append(writes, slaWrite{Object: def.ObjectName, ID: it.id, Values: map[string]any{def.StateField: slaBreached}})
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return e.applySLAWrites(ctx, app, writes)
}

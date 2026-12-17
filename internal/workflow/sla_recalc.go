package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 修改工作日历后批量重算进行中的服务时限（第 11.12 节第 5 条）：平台在修改日历的事务中入队平台任务 sla.recalc
// （按日历名去重），worker 刷新本实例的日历缓存后，对全部应用中使用该日历的运行中计时按新日历重算截止与预警时刻并写回；
// 新截止时刻已过的立即超时。暂停中的计时恢复时按当时的日历计算，不需要重算。

// KindSLARecalc 是日历变更后的批量重算任务。
const KindSLARecalc = "sla.recalc"

type slaRecalcPayload struct {
	Calendar string `json:"calendar"`
}

// CalendarRefresher 是可选接口：日历源实现它时，重算前先重新加载（日历缓存的失效通知可能晚于任务执行）。
type CalendarRefresher interface {
	Refresh(ctx context.Context) error
}

// EnqueueSLARecalc 在 tx（平台事务）中入队日历 name 的批量重算；同名日历已有排队中的任务时不重复入队。
func EnqueueSLARecalc(ctx context.Context, tx store.DBTX, name string) error {
	b, _ := json.Marshal(slaRecalcPayload{Calendar: name})
	_, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueDefault, Kind: KindSLARecalc, Payload: b,
		UniqueKey: "sla.recalc:" + name})
	return err
}

func (e *Engine) handleSLARecalc(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p slaRecalcPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	if p.Calendar == "" {
		return queue.Outcome{}, queue.Permanent(errors.New("sla.recalc 缺少日历名"))
	}
	n, err := e.RecalcSLA(ctx, p.Calendar)
	if err != nil {
		return queue.Outcome{}, err
	}
	e.d.Logger.Info("工作日历变更：已重算服务时限", "calendar", p.Calendar, "count", n)
	return queue.Outcome{}, nil
}

// RecalcSLA 按日历 name 的当前定义重算全部应用中使用它的运行中计时，返回重算的条数。
func (e *Engine) RecalcSLA(ctx context.Context, name string) (int, error) {
	if r, ok := e.d.Expr.CalendarSource().(CalendarRefresher); ok {
		if err := r.Refresh(ctx); err != nil {
			return 0, fmt.Errorf("刷新工作日历: %w", err)
		}
	}
	apps, err := e.ActiveApps(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	var errs []error
	for _, app := range apps {
		defs, err := e.d.Defs.Current(ctx, app)
		if err != nil || len(defs.SLAs) == 0 {
			continue
		}
		n, err := e.recalcSLAApp(ctx, app, defs, name)
		total += n
		if err != nil {
			errs = append(errs, fmt.Errorf("应用 %s: %w", app, err))
		}
	}
	return total, errors.Join(errs...)
}

func (e *Engine) recalcSLAApp(ctx context.Context, app string, defs *AppDefs, name string) (int, error) {
	byID := map[string]*SLADef{}
	for _, ds := range defs.SLAs {
		for _, d := range ds {
			byID[d.ObjectID+"/"+d.Name] = d
		}
	}
	now := e.d.Now()
	var writes []slaWrite
	count := 0
	err := appTx(ctx, e.d.DB, app, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		writes, count = nil, 0
		rows, err := tx.Query(ctx, slaq("sla_running_on", n), name)
		if err != nil {
			return fmt.Errorf("读取服务时限计时: %w", err)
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
			cal, err := e.slaCalendar(ctx, defs, def)
			if err != nil {
				return err
			}
			c := it.c
			c.Calendar = cal.Name
			if err := c.schedule(cal, def.WarnBefore, now); err != nil {
				return err
			}
			var evs []string
			if !c.DueAt.After(now) {
				c.Status, c.BreachedAt, c.Warned = slaBreached, tp(now), true
				evs = append(evs, slaEventBreached)
			}
			if err := saveClock(ctx, tx, n, def, it.id, c, now); err != nil {
				return err
			}
			for _, ev := range evs {
				if err := e.slaEvent(ctx, tx, app, n, def, it.id, c, ev, now); err != nil {
					return err
				}
			}
			values := map[string]any{}
			slaWriteback(values, def, c)
			if len(values) > 0 {
				writes = append(writes, slaWrite{Object: def.ObjectName, ID: it.id, Values: values})
			}
			count++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, e.applySLAWrites(ctx, app, writes)
}

package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 事件触发的定时任务的执行部分（第 21.13.2 节，ADR-284、285）：
//   - RoutineRecordEvent：outbox 订阅者 agent.routine.event 的任务处理器调用（cmd 登记），按记录事件触发；
//   - fireRoutineDateTx：日期触发到检查时间后（agent_routine_tick）按员工身份查到期记录，逐条触发；
//   - routineTodoTick：agent_routine_tick 每分钟增量读取员工新待办，逐条触发。
// 防抖：同一事件只触发一次（event_key 唯一）；同一对象每天最多 per_record_daily 次；每员工每小时上限（skipped 可见）。

// routineEventFire 是一次事件触发的上下文。
type routineEventFire struct {
	EventKey     string
	SubjectKey   string
	SubjectTitle string
	// Reason 是业务化的触发原因，如 "合同「华东项目合同」已新建"（写入对话消息与任务目标）。
	Reason string
	// Ref 写入对话消息的 result.trigger（前端可据此链接到记录）。
	Ref map[string]any
}

// RoutineEvent 是一条应用记录事件（cmd 从 CloudEvent 解析，第 5.7.2 节）。
type RoutineEvent struct {
	EventID  string
	App      string
	Object   string
	Type     string // created / updated / transitioned
	RecordID uuid.UUID
	Changed  []string // updated 的 changes 字段名
	Time     time.Time
}

// routineTriggerColumns 返回 agent_routine 的触发列：trigger_kind、trigger（schedule 为 NULL）、trigger_app、trigger_object。
func routineTriggerColumns(t RoutineTrigger) (string, *string, *string, *string) {
	if t.Kind == RoutineTriggerSchedule || t.Kind == "" {
		return RoutineTriggerSchedule, nil, nil, nil
	}
	b, _ := json.Marshal(t)
	js := string(b)
	var app, obj *string
	if t.App != "" {
		a := t.App
		app = &a
	}
	if t.Object != "" {
		o := t.Object
		obj = &o
	}
	return t.Kind, &js, app, obj
}

// routineSourceDenied 报告数据源错误是否表示 "不可读 / 条件无效"（不重试）。
func routineSourceDenied(err error) bool {
	var ce *contract.Error
	if errors.As(err, &ce) {
		switch ce.Code {
		case contract.CodeForbidden, contract.CodeNotFound, contract.CodeValidationFailed, contract.CodeInvalidInput:
			return true
		}
	}
	return false
}

// routineCheckSourceTx 保存记录 / 日期触发前以员工身份试查一次：对象不可读、字段或条件无效时保存失败并给出可读的原因。
// 未注入数据源（单元测试、未装配）时跳过。
func (s *Service) routineCheckSourceTx(ctx context.Context, me uuid.UUID, t RoutineTrigger) error {
	src := s.routineRecordSource()
	if src == nil || (t.Kind != RoutineTriggerRecord && t.Kind != RoutineTriggerDate) {
		return nil
	}
	filter := t.Filter
	if t.Kind == RoutineTriggerDate {
		filter = routineDueFilter(t, s.d.Now(), time.UTC)
	}
	if _, _, err := src.QueryRecords(ctx, routinePrincipal(me, uuid.Nil, t.App, t.Object), t.App, t.Object, filter, 1); err != nil {
		if routineSourceDenied(err) {
			var ce *contract.Error
			msg := "你没有这个对象的查看权限，或条件不正确"
			if errors.As(err, &ce) && ce.Message != "" {
				msg += "：" + ce.Message
			}
			return validation("trigger", reasonInvalid, msg)
		}
		return fmt.Errorf("检查触发条件: %w", err)
	}
	return nil
}

// routineDayStart 返回定时任务时区里 now 所在自然日的零点。
func routineDayStart(now time.Time, loc *time.Location) time.Time {
	l := now.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
}

// fireRoutineEventTx 在调用方事务中做一次事件触发（调用方已锁定定时任务行）：去重与每日次数防抖后调用 fireRoutineTx。
// 返回 nil 表示被去重 / 防抖丢弃（不写记录）。
func (s *Service) fireRoutineEventTx(ctx context.Context, tx pgx.Tx, r *routineView, ev *routineEventFire, slot, now time.Time) (*routineFireResult, error) {
	var seen bool
	if err := tx.QueryRow(ctx, routineQ("routine_event_seen"), r.ID, ev.EventKey).Scan(&seen); err != nil {
		return nil, fmt.Errorf("检查事件是否已处理: %w", err)
	}
	if seen {
		return nil, nil
	}
	limit := r.PerRecordDaily
	if limit <= 0 {
		limit = 1
	}
	var n int
	if err := tx.QueryRow(ctx, routineQ("routine_subject_count"), r.ID, ev.SubjectKey,
		routineDayStart(now, s.routineLocation(r.Timezone))).Scan(&n); err != nil {
		return nil, fmt.Errorf("统计今日触发次数: %w", err)
	}
	if n >= limit {
		return nil, nil
	}
	return s.fireRoutineTx(ctx, tx, r, "event", slot, now, ev)
}

func routineRecordRef(t *RoutineTrigger, id uuid.UUID) map[string]any {
	return map[string]any{"kind": t.Kind, "app": t.App, "object": t.Object, "recordId": id}
}

func routineSubjectName(objectTitle, title string) string {
	if title == "" {
		return objectTitle
	}
	return objectTitle + "「" + title + "」"
}

// RoutineRecordTargets 返回有启用的记录触发定时任务的 "应用/对象"（outbox 订阅者匹配用）。
func (s *Service) RoutineRecordTargets(ctx context.Context) ([]string, error) {
	out := []string{}
	err := routineRead(ctx, s, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, routineQ("routine_record_targets"))
		if err != nil {
			return fmt.Errorf("读取记录触发的定时任务: %w", err)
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

// RoutineRecordEvent 处理一条应用记录事件：找出关注该 应用/对象 的定时任务，按事件类型与限定字段过滤，
// 以员工身份判定（可读 + 满足条件），再逐个触发。返回建的任务数。数据源的非权限错误返回 err（任务重试；已触发的按 event_key 去重）。
func (s *Service) RoutineRecordEvent(ctx context.Context, ev RoutineEvent) (int, error) {
	src := s.routineRecordSource()
	if src == nil || ev.RecordID == uuid.Nil || ev.App == "" || ev.Object == "" || strings.Contains(ev.App, "@") {
		return 0, nil
	}
	var ids []uuid.UUID
	err := routineRead(ctx, s, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, routineQ("routine_record_candidates"), ev.App, ev.Object)
		if err != nil {
			return fmt.Errorf("读取记录触发的定时任务: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	created := 0
	var errs []error
	for _, id := range ids {
		n, err := s.routineRecordEventOne(ctx, src, id, ev)
		created += n
		if err != nil {
			errs = append(errs, err)
		}
	}
	return created, errors.Join(errs...)
}

func (s *Service) routineRecordEventOne(ctx context.Context, src RoutineRecordSource, id uuid.UUID, ev RoutineEvent) (int, error) {
	var r *routineView
	err := routineRead(ctx, s, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = s.routineLoadTx(ctx, tx, id)
		return err
	})
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
			return 0, nil // 刚被删除
		}
		return 0, err
	}
	if r.Trigger == nil || r.Trigger.Kind != RoutineTriggerRecord || !r.Enabled || r.AdminPaused || !routineEventWanted(*r.Trigger, ev.Type, ev.Changed) {
		return 0, nil
	}
	// 以员工身份判定：查不到 = 不可读或不满足条件 → 不触发、不记录（ADR-284）
	objTitle, recs, err := src.QueryRecords(ctx, routinePrincipal(r.userID, r.ID, ev.App, ev.Object), ev.App, ev.Object, routineMatchFilter(ev.RecordID.String(), r.Trigger.Filter), 1)
	if err != nil {
		if routineSourceDenied(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("判定定时任务条件: %w", err)
	}
	if len(recs) == 0 {
		return 0, nil
	}
	title := recs[0].Title
	fire := &routineEventFire{
		EventKey:     "ev:" + ev.EventID,
		SubjectKey:   "rec:" + ev.RecordID.String(),
		SubjectTitle: truncRunes(routineSubjectName(objTitle, title), 200),
		Reason:       routineSubjectName(objTitle, title) + routineEventVerb(ev.Type) + "（记录 ID " + ev.RecordID.String() + "）",
		Ref:          routineRecordRef(r.Trigger, ev.RecordID),
	}
	fired := 0
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, routineQ("routine_lock"), id); err != nil {
			return fmt.Errorf("锁定定时任务: %w", err)
		}
		cur, err := s.routineLoadTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if !cur.Enabled || cur.AdminPaused {
			return nil
		}
		now := s.d.Now()
		slot := ev.Time
		if slot.IsZero() {
			slot = now
		}
		res, err := s.fireRoutineEventTx(ctx, tx, cur, fire, slot.UTC(), now)
		if err != nil {
			return err
		}
		if res != nil && res.TaskID != uuid.Nil {
			fired = 1
		}
		return nil
	})
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
			return 0, nil
		}
	}
	return fired, err
}

const routineDateDeniedMsg = "检查到期记录失败：你没有这个对象的查看权限，或条件已失效"

// routineQueryDue 以员工身份查询日期触发的到期记录（应用查询，必须在平台事务之外调用）。
// denied = true 表示不可读 / 条件失效（不重试）；其他错误是暂时错误。
func (s *Service) routineQueryDue(ctx context.Context, r *routineView, now time.Time) (objTitle string, recs []RoutineRecordRef, denied bool, err error) {
	src := s.routineRecordSource()
	if src == nil || r.Trigger == nil {
		return "", nil, false, nil
	}
	loc := s.routineLocation(r.Timezone)
	objTitle, recs, err = src.QueryRecords(ctx, routinePrincipal(r.userID, r.ID, r.Trigger.App, r.Trigger.Object), r.Trigger.App, r.Trigger.Object,
		routineDueFilter(*r.Trigger, now, loc), routineDateMaxRecords)
	if err != nil {
		if routineSourceDenied(err) {
			return "", nil, true, nil
		}
		return "", nil, false, fmt.Errorf("查询到期记录: %w", err)
	}
	return objTitle, recs, false, nil
}

// routineFireDate 是 RoutineTick 的日期触发：先在事务外查询到期记录，再逐条用短事务（锁定定时任务行、复核仍启用）触发，
// 不在持有平台写事务与定时任务行锁时调用应用查询（审计 6.3-8，ADR-319）。暂时错误返回 err，由调用方安排当天重试。
func (s *Service) routineFireDate(ctx context.Context, r *routineView, slot, now time.Time) (int, error) {
	objTitle, recs, denied, err := s.routineQueryDue(ctx, r, now)
	if err != nil {
		return 0, err
	}
	created := 0
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, routineQ("routine_lock"), r.ID); err != nil {
			return fmt.Errorf("锁定定时任务: %w", err)
		}
		cur, err := s.routineLoadTx(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		if !cur.Enabled || cur.AdminPaused || cur.Trigger == nil || cur.Trigger.Kind != RoutineTriggerDate {
			return nil
		}
		if denied {
			_, err := tx.Exec(ctx, routineQ("routine_run_insert"), s.d.NewID(), r.ID, r.userID, "schedule", slot, routineStatusFailed,
				nil, nil, routineDateDeniedMsg, now, now, nil, nil, nil)
			return err
		}
		created, err = s.fireRoutineDateRecordsTx(ctx, tx, cur, objTitle, recs, slot, now)
		return err
	})
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
			return 0, nil // 刚被删除
		}
	}
	return created, err
}

// fireRoutineDateTx 在调用方事务中做日期触发（手动"立即检查"使用）。返回建的任务数。
func (s *Service) fireRoutineDateTx(ctx context.Context, tx pgx.Tx, r *routineView, slot, now time.Time) (int, error) {
	objTitle, recs, denied, err := s.routineQueryDue(ctx, r, now)
	if err != nil {
		return 0, err
	}
	if denied {
		_, ierr := tx.Exec(ctx, routineQ("routine_run_insert"), s.d.NewID(), r.ID, r.userID, "schedule", slot, routineStatusFailed,
			nil, nil, routineDateDeniedMsg, now, now, nil, nil, nil)
		return 0, ierr
	}
	return s.fireRoutineDateRecordsTx(ctx, tx, r, objTitle, recs, slot, now)
}

// fireRoutineDateRecordsTx 对已查到的到期记录逐条触发（同一天同一记录按 event_key 去重）。
func (s *Service) fireRoutineDateRecordsTx(ctx context.Context, tx pgx.Tx, r *routineView, objTitle string, recs []RoutineRecordRef, slot, now time.Time) (int, error) {
	loc := s.routineLocation(r.Timezone)
	day := routineDayStart(now, loc).Format("2006-01-02")
	when := "当天到期"
	if d := r.Trigger.DaysBefore; d != nil && *d > 0 {
		when = fmt.Sprintf("还有 %d 天到期", *d)
	}
	field := labelOr(r.Trigger.Labels, func(l *RoutineTriggerLabels) string { return l.Field }, r.Trigger.Field)
	created := 0
	for _, rec := range recs {
		name := routineSubjectName(objTitle, rec.Title)
		res, err := s.fireRoutineEventTx(ctx, tx, r, &routineEventFire{
			EventKey:     "date:" + rec.ID.String() + ":" + day,
			SubjectKey:   "rec:" + rec.ID.String(),
			SubjectTitle: truncRunes(name, 200),
			Reason:       name + " 的 " + field + " " + when + "（记录 ID " + rec.ID.String() + "）",
			Ref:          routineRecordRef(r.Trigger, rec.ID),
		}, slot, now)
		if err != nil {
			return created, err
		}
		if res != nil && res.TaskID != uuid.Nil {
			created++
		}
	}
	return created, nil
}

// bounded: 只读常量表，初始化后不再写入。
var routineTodoSourceNames = map[string]string{"approval": "审批待办", "cc": "抄送待阅", "external": "待办"}

// routineTodoTick 处理 "收到新待办" 触发（agent_routine_tick 每分钟）：每条定时任务一个事务，
// 读取 (游标 − 10 分钟回看, 现在] 内的新待办（回看吸收待办同步的延迟，重复的按 event_key 去重），逐条触发后把游标推到现在。
func (s *Service) routineTodoTick(ctx context.Context) (int, error) {
	created := 0
	var errs []error
	seen := map[uuid.UUID]bool{}
	for i := 0; i < routineTickBatch; i++ {
		var id uuid.UUID
		done := false
		seenIDs := make([]uuid.UUID, 0, len(seen))
		for k := range seen {
			seenIDs = append(seenIDs, k)
		}
		err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, routineQ("routine_todo_due"), seenIDs)
			if err != nil {
				return fmt.Errorf("读取待办触发的定时任务: %w", err)
			}
			var cursor, createdAt time.Time
			found := false
			for rows.Next() {
				var rid uuid.UUID
				var c, ca time.Time
				if err := rows.Scan(&rid, &c, &ca); err != nil {
					rows.Close()
					return err
				}
				if !seen[rid] && !found {
					id, cursor, createdAt, found = rid, c, ca, true
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			if !found {
				done = true
				return nil
			}
			seen[id] = true
			r, err := s.routineLoadTx(ctx, tx, id)
			if err != nil {
				return err
			}
			now := s.d.Now()
			from := cursor.Add(-routineTodoLookback)
			if from.Before(createdAt) {
				from = createdAt
			}
			src, app := "", ""
			if r.Trigger != nil {
				src, app = r.Trigger.Source, r.Trigger.App
			}
			trows, err := tx.Query(ctx, routineQ("routine_todo_new"), r.userID, from, now, src, app, routineTodoBatch, r.ID)
			if err != nil {
				return fmt.Errorf("读取新待办: %w", err)
			}
			type todoRow struct {
				id      uuid.UUID
				source  string
				title   string
				created time.Time
			}
			var todos []todoRow
			for trows.Next() {
				var t todoRow
				if err := trows.Scan(&t.id, &t.source, &t.title, &t.created); err != nil {
					trows.Close()
					return err
				}
				todos = append(todos, t)
			}
			trows.Close()
			if err := trows.Err(); err != nil {
				return err
			}
			for _, t := range todos {
				name := routineTodoSourceNames[t.source] + "「" + t.title + "」"
				res, err := s.fireRoutineEventTx(ctx, tx, r, &routineEventFire{
					EventKey:     "todo:" + t.id.String(),
					SubjectKey:   "todo:" + t.id.String(),
					SubjectTitle: truncRunes(name, 200),
					Reason:       "收到新的" + name,
					Ref:          map[string]any{"kind": RoutineTriggerTodo, "todoId": t.id},
				}, t.created.UTC(), now)
				if err != nil {
					return err
				}
				if res != nil && res.TaskID != uuid.Nil {
					created++
				}
			}
			newCursor := now
			if len(todos) == routineTodoBatch {
				newCursor = todos[len(todos)-1].created // 还有没读完的：下一分钟接着读
			}
			if _, err := tx.Exec(ctx, routineQ("routine_set_cursor"), r.ID, newCursor); err != nil {
				return fmt.Errorf("推进待办游标: %w", err)
			}
			return nil
		})
		if err != nil {
			errs = append(errs, err)
			if id == uuid.Nil {
				break
			}
			seen[id] = true
			continue
		}
		if done {
			break
		}
	}
	return created, errors.Join(errs...)
}

// routineRead 以平台只读事务执行 fn（不经能力调用，内部使用）。
func routineRead(ctx context.Context, s *Service, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, fn)
}

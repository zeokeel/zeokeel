package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 个人助理定时任务（第 21.13 节，ADR-252～255）："定时任务直接建任务"：
//   - 员工在定时任务页或对话里（经助理，确认卡）建定时任务；时间规则业务化，服务端换算 cron（agent_routine_schedule.go）；
//   - 内置定时任务 agent_routine_tick 每分钟调用 RoutineTick：逐条 FOR UPDATE SKIP LOCKED 取到期定时任务，先推进 next_fire_at，
//     再以员工身份创建来源为 routine（autonomous）的助理任务，写运行记录与对话消息；停机错过的只补最近一次；
//   - 同一计划时间只触发一次：运行记录 (routine_id, scheduled_at) 唯一（多实例 / 重入都安全）；
//   - 任务状态迁移时同事务更新运行记录，终态 / 阻塞发 "定时任务「…」…" 通知（替代通用任务通知）。

//go:embed agent_routine.sql
var agentRoutineSQLText string

var agentRoutineSQL = parseNamedSQL(agentRoutineSQLText)

func routineQ(name string) string { return namedQ(agentRoutineSQL, "agent_routine.sql", name) }

// routineTickBatch 是一轮最多处理的定时任务数（测试可调小）。
var routineTickBatch = 200

// routineDateRetry 是日期触发检查遇到暂时错误后的重试间隔（当天内，ADR-319）。
const routineDateRetry = 5 * time.Minute

const (
	// SettingAgentRoutinesPerUser 是每员工定时任务数上限（默认 20）。
	SettingAgentRoutinesPerUser = "agent.routines_per_user"
	// SettingAgentRoutineMinInterval 是定时任务最短间隔（分钟，默认 15）。
	SettingAgentRoutineMinInterval = "agent.routine_min_interval_minutes"

	defaultRoutinesPerUser    = 20
	defaultRoutineMinInterval = 15

	routineNameMax        = 60
	routineInstructionMax = 2000
	routineRunsLimit      = 20
	routineTaskPriority   = 50 // 低于员工对话（100）

	routineStatusRunning   = "running"
	routineStatusWaiting   = "waiting"
	routineStatusBlocked   = "blocked"
	routineStatusDone      = "done"
	routineStatusFailed    = "failed"
	routineStatusCancelled = "cancelled"
	routineStatusSkipped   = "skipped"
)

// routineRunView 是一次运行的输出视图。
type routineRunView struct {
	ID             uuid.UUID  `json:"id"`
	Trigger        string     `json:"trigger,omitempty"`
	Status         string     `json:"status"`
	At             time.Time  `json:"at"`
	ScheduledAt    *time.Time `json:"scheduledAt,omitempty"`
	TaskID         *uuid.UUID `json:"taskId,omitempty"`
	ConversationID *uuid.UUID `json:"conversationId,omitempty"`
	Summary        *string    `json:"summary,omitempty"`
	Error          *string    `json:"error,omitempty"`
	FinishedAt     *time.Time `json:"finishedAt,omitempty"`
	// SubjectTitle 是事件触发的对象（记录标题 / 待办标题，第 21.13.2 节）。
	SubjectTitle *string `json:"subjectTitle,omitempty"`
}

type routineUserRef struct {
	ID          uuid.UUID `json:"id"`
	DisplayName string    `json:"displayName"`
}

// routineView 是定时任务的输出视图（第 10 章能力表 Routine）。
type routineView struct {
	ID               uuid.UUID        `json:"id"`
	User             *routineUserRef  `json:"user,omitempty"`
	Name             string           `json:"name"`
	Instruction      string           `json:"instruction"`
	Schedule         RoutineSchedule  `json:"schedule"`
	Trigger          *RoutineTrigger  `json:"trigger,omitempty"`
	PerRecordDaily   int              `json:"perRecordDaily"`
	Description      string           `json:"description"`
	Timezone         string           `json:"timezone"`
	Enabled          bool             `json:"enabled"`
	AdminPaused      bool             `json:"adminPaused"`
	AdminPauseReason *string          `json:"adminPauseReason,omitempty"`
	ConversationID   *uuid.UUID       `json:"conversationId,omitempty"`
	NextRunAt        *time.Time       `json:"nextRunAt"`
	LastRun          *routineRunView  `json:"lastRun,omitempty"`
	CreatedAt        time.Time        `json:"createdAt"`
	UpdatedAt        time.Time        `json:"updatedAt"`
	Runs             []routineRunView `json:"runs,omitempty"`

	userID uuid.UUID
	cron   routineCron
}

// scanRoutine 读取 routine_get / routine_list_user / routine_admin_list 的一行。
func scanRoutine(row pgx.Row) (*routineView, error) {
	var r routineView
	var name string
	var schedule []byte
	var adminPausedAt *time.Time
	var lrID *uuid.UUID
	var lrStatus *string
	var lrAt *time.Time
	var lrSummary, lrError *string
	var triggerKind string
	var trigger []byte
	if err := row.Scan(&r.ID, &r.userID, &name, &r.Name, &r.Instruction, &schedule, &r.cron.Cron, &r.cron.WorkdaysOnly, &r.Timezone,
		&r.Enabled, &adminPausedAt, &r.AdminPauseReason, &r.ConversationID, &r.NextRunAt, &r.CreatedAt, &r.UpdatedAt,
		&lrID, &lrStatus, &lrAt, &lrSummary, &lrError, &triggerKind, &trigger, &r.PerRecordDaily); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(schedule, &r.Schedule); err != nil {
		return nil, fmt.Errorf("解析定时任务时间规则: %w", err)
	}
	tr := RoutineTrigger{Kind: triggerKind}
	if len(trigger) > 0 {
		if err := json.Unmarshal(trigger, &tr); err != nil {
			return nil, fmt.Errorf("解析定时任务触发方式: %w", err)
		}
		tr.Kind = triggerKind
	}
	r.Trigger = &tr
	r.User = &routineUserRef{ID: r.userID, DisplayName: name}
	r.AdminPaused = adminPausedAt != nil
	r.Description = describeRoutine(r.Schedule, tr)
	if lrID != nil && lrStatus != nil && lrAt != nil {
		r.LastRun = &routineRunView{ID: *lrID, Status: *lrStatus, At: lrAt.UTC(), Summary: lrSummary, Error: lrError}
	}
	r.CreatedAt, r.UpdatedAt = r.CreatedAt.UTC(), r.UpdatedAt.UTC()
	if r.NextRunAt != nil {
		v := r.NextRunAt.UTC()
		r.NextRunAt = &v
	}
	return &r, nil
}

func (s *Service) routineLoadTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*routineView, error) {
	r, err := scanRoutine(tx.QueryRow(ctx, routineQ("routine_get"), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("定时任务")
	}
	if err != nil {
		return nil, fmt.Errorf("读取定时任务: %w", err)
	}
	return r, nil
}

// routineOwnedTx 读取本人的定时任务；他人的或不存在返回 not_found（不泄露存在性）。
func (s *Service) routineOwnedTx(ctx context.Context, tx pgx.Tx, id, me uuid.UUID) (*routineView, error) {
	r, err := s.routineLoadTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if r.userID != me {
		return nil, notFound("定时任务")
	}
	return r, nil
}

func (s *Service) routineRunsTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]routineRunView, error) {
	rows, err := tx.Query(ctx, routineQ("routine_runs"), id, routineRunsLimit)
	if err != nil {
		return nil, fmt.Errorf("读取定时任务运行记录: %w", err)
	}
	defer rows.Close()
	out := []routineRunView{}
	for rows.Next() {
		var v routineRunView
		var sched time.Time
		if err := rows.Scan(&v.ID, &v.Trigger, &sched, &v.Status, &v.TaskID, &v.ConversationID, &v.Summary, &v.Error, &v.At, &v.FinishedAt, &v.SubjectTitle); err != nil {
			return nil, fmt.Errorf("读取定时任务运行记录: %w", err)
		}
		sched = sched.UTC()
		v.ScheduledAt, v.At = &sched, v.At.UTC()
		if v.FinishedAt != nil {
			f := v.FinishedAt.UTC()
			v.FinishedAt = &f
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ---- 设置 ----

func routineIntSetting(ctx context.Context, tx pgx.Tx, key string, def, lo, hi int) (int, error) {
	raw, err := store.GetSetting(ctx, tx, key)
	if errors.Is(err, store.ErrNotFound) {
		return def, nil
	}
	if err != nil {
		return 0, fmt.Errorf("读取设置 %s: %w", key, err)
	}
	var f float64
	if json.Unmarshal(raw, &f) != nil || f < float64(lo) || f > float64(hi) {
		return def, nil
	}
	return int(f), nil
}

type routineLimits struct {
	MaxPerUser         int `json:"maxPerUser"`
	MinIntervalMinutes int `json:"minIntervalMinutes"`
	Used               int `json:"used"`
}

func routineLimitsTx(ctx context.Context, tx pgx.Tx) (routineLimits, error) {
	maxN, err := routineIntSetting(ctx, tx, SettingAgentRoutinesPerUser, defaultRoutinesPerUser, 1, 200)
	if err != nil {
		return routineLimits{}, err
	}
	minI, err := routineIntSetting(ctx, tx, SettingAgentRoutineMinInterval, defaultRoutineMinInterval, 1, 1440)
	if err != nil {
		return routineLimits{}, err
	}
	return routineLimits{MaxPerUser: maxN, MinIntervalMinutes: minI}, nil
}

// validateRoutineSetting 校验定时任务相关设置（settings.go 调用）。
func validateRoutineSetting(key string, v any) (bool, string) {
	switch key {
	case SettingAgentRoutinesPerUser:
		if !positiveNumber(v, true) || v.(float64) > 200 {
			return true, "必须是 1–200 的整数"
		}
		return true, ""
	case SettingAgentRoutineMinInterval:
		if !positiveNumber(v, true) || v.(float64) > 1440 {
			return true, "必须是 1–1440 的整数（分钟）"
		}
		return true, ""
	case SettingAgentEventTriggersPerHour:
		if !positiveNumber(v, true) || v.(float64) > 1000 {
			return true, "必须是 1–1000 的整数"
		}
		return true, ""
	}
	return false, ""
}

// ---- 时区与工作日历 ----

// routineLocation 解析定时任务时区；无效时用平台时区（server.timezone），再无则 UTC。
func (s *Service) routineLocation(tz string) *time.Location {
	if tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	if s.d.Location != nil {
		return s.d.Location
	}
	return time.UTC
}

// routineDefaultTimezone 返回员工时区（users.timezone）；无效时用平台时区名。
func (s *Service) routineDefaultTimezone(ctx context.Context, tx pgx.Tx, user uuid.UUID) (string, error) {
	var status, tz string
	err := tx.QueryRow(ctx, routineQ("routine_user_state"), user).Scan(&status, &tz)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("读取员工时区: %w", err)
	}
	if tz != "" {
		if _, err := time.LoadLocation(tz); err == nil {
			return tz, nil
		}
	}
	return s.routineLocation("").String(), nil
}

// routineWorkdays 读取平台工作日历 default（[from, to] 内的特殊日期），返回判定函数；没有日历时按周一到周五。
func routineWorkdays(ctx context.Context, tx pgx.Tx, from, to time.Time) (func(time.Time) bool, error) {
	weekdays := []int16{1, 2, 3, 4, 5}
	days := map[string]string{}
	var tz string
	var raw []byte
	err := tx.QueryRow(ctx, routineQ("routine_calendar"), from.Format("2006-01-02"), to.Format("2006-01-02")).Scan(&weekdays, &tz, &raw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("读取工作日历: %w", err)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &days); err != nil {
			return nil, fmt.Errorf("解析工作日历: %w", err)
		}
	}
	return func(t time.Time) bool {
		switch days[t.Format("2006-01-02")] {
		case "holiday":
			return false
		case "workday":
			return true
		}
		wd := int16(t.Weekday())
		if wd == 0 {
			wd = 7
		}
		return slices.Contains(weekdays, wd)
	}, nil
}

// routineNextFireTx 计算 after 之后的下一次计划时间（工作日按日历）。
func (s *Service) routineNextFireTx(ctx context.Context, tx pgx.Tx, rc routineCron, loc *time.Location, after time.Time) (*time.Time, error) {
	if rc.Cron == "" {
		return nil, nil // 记录 / 待办触发：没有计划时间（21.13.2）
	}
	var isWorkday func(time.Time) bool
	if rc.WorkdaysOnly {
		var err error
		if isWorkday, err = routineWorkdays(ctx, tx, after.AddDate(0, 0, -2), after.AddDate(0, 0, 400)); err != nil {
			return nil, err
		}
	}
	next := routineNextRuns(rc, loc, after, 1, isWorkday)
	if len(next) == 0 {
		return nil, nil
	}
	v := next[0].UTC()
	return &v, nil
}

// ---- 输入 ----

type routineInput struct {
	RoutineID      *uuid.UUID       `json:"routineId"`
	Name           *string          `json:"name"`
	Instruction    *string          `json:"instruction"`
	Schedule       *RoutineSchedule `json:"schedule"`
	Trigger        *RoutineTrigger  `json:"trigger"`
	PerRecordDaily *int             `json:"perRecordDaily"`
	Timezone       *string          `json:"timezone"`
}

func normalizeRoutineText(field string, v *string, maxLen int) (string, error) {
	if v == nil {
		return "", validationf(field, reasonRequired, "%s不能为空", map[string]string{"name": "名称", "instruction": "要做的事"}[field])
	}
	t := strings.TrimSpace(*v)
	if t == "" {
		return "", validationf(field, reasonRequired, "%s不能为空", map[string]string{"name": "名称", "instruction": "要做的事"}[field])
	}
	if n := len([]rune(t)); n > maxLen {
		return "", validationf(field, reasonInvalid, "%s不能超过 %d 个字", map[string]string{"name": "名称", "instruction": "要做的事"}[field], maxLen)
	}
	return t, nil
}

func validRoutineTimezone(tz string) error {
	if _, err := time.LoadLocation(tz); err != nil || tz == "" || tz == "Local" {
		return validation("timezone", reasonInvalid, "时区无效（例如 Asia/Shanghai）")
	}
	return nil
}

// routineDraft 是校验后的创建 / 修改内容。
type routineDraft struct {
	Name, Instruction, Timezone string
	Schedule                    RoutineSchedule
	Cron                        routineCron
	Trigger                     RoutineTrigger
	PerRecordDaily              int
}

// routinePreviewText 生成确认卡预览（第一段业务摘要）。
func routinePreviewText(verb string, d routineDraft, next *time.Time, loc *time.Location) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s定时任务「%s」：%s", verb, d.Name, describeRoutine(d.Schedule, d.Trigger))
	if next != nil {
		fmt.Fprintf(&b, "，下次运行 %s", next.In(loc).Format("2006-01-02 15:04"))
	}
	fmt.Fprintf(&b, "（%s）。要做的事：%s", d.Timezone, d.Instruction)
	if d.Trigger.Kind != RoutineTriggerSchedule {
		fmt.Fprintf(&b, "\n\n同一条记录每天最多触发 %d 次。触发后助理会以你的身份执行；其中的写操作每次都会先请你确认。", d.PerRecordDaily)
	} else {
		b.WriteString("\n\n到点后助理会以你的身份执行；其中的写操作每次都会先请你确认。")
	}
	return b.String()
}

// ---- 触发 ----

// RoutineTick 处理到期定时任务（内置定时任务 agent_routine_tick，每分钟），返回创建的任务数。
// 每条定时任务一个事务：FOR UPDATE SKIP LOCKED 取一条 → 推进 next_fire_at → 触发（或记跳过）。
func (s *Service) RoutineTick(ctx context.Context) (int, error) {
	created := 0
	var lastErr error
	failed := []uuid.UUID{}
	for i := 0; i < routineTickBatch; i++ {
		var id uuid.UUID
		fired := false
		var dateRoutine *routineView // 日期触发：提交推进后在事务外查询到期记录（ADR-319）
		var dateSlot, dateNow, dateNext time.Time
		err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			now := s.d.Now()
			err := tx.QueryRow(ctx, routineQ("routine_due"), now, 1, failed).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				id = uuid.Nil
				return nil
			}
			if err != nil {
				return fmt.Errorf("读取到期定时任务: %w", err)
			}
			r, err := s.routineLoadTx(ctx, tx, id)
			if err != nil {
				return err
			}
			loc := s.routineLocation(r.Timezone)
			var isWorkday func(time.Time) bool
			if r.cron.WorkdaysOnly {
				if isWorkday, err = routineWorkdays(ctx, tx, now.AddDate(0, 0, -400), now.AddDate(0, 0, 400)); err != nil {
					return err
				}
			}
			// 停机错过的只补最近一次：计划时间取 ≤ now 的最晚一个（不早于原 next_fire_at）。
			slot := *r.NextRunAt
			if latest, ok := routineLatestSlot(r.cron, loc, now, isWorkday); ok && latest.After(slot) {
				slot = latest
			}
			slot = slot.UTC()
			next, err := s.routineNextFireTx(ctx, tx, r.cron, loc, now)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, routineQ("routine_advance"), r.ID, next); err != nil {
				return fmt.Errorf("推进定时任务下次运行时间: %w", err)
			}
			if r.cron.WorkdaysOnly && isWorkday != nil && !isWorkday(slot.In(loc)) {
				return nil // 非工作日（日历在计划后改过）：不运行，也不算异常
			}
			if r.Trigger != nil && r.Trigger.Kind == RoutineTriggerDate {
				dateRoutine, dateSlot, dateNow = r, slot, now
				if next != nil {
					dateNext = *next
				}
				return nil
			}
			res, err := s.fireRoutineTx(ctx, tx, r, "schedule", slot, now, nil)
			if err != nil {
				return err
			}
			fired = res.TaskID != uuid.Nil
			return nil
		})
		if err == nil && dateRoutine != nil {
			var n int
			n, err = s.routineFireDate(ctx, dateRoutine, dateSlot, dateNow)
			fired = n > 0
			if err != nil {
				s.routineDateRetryLater(ctx, dateRoutine, dateNow, dateNext)
				lastErr = err
				failed = append(failed, id)
				if s.d.Logger != nil {
					s.d.Logger.Warn("日期触发检查失败，稍后重试", "routineId", id.String(), "err", err)
				}
				continue
			}
		}
		if err != nil {
			lastErr = err
			if id == uuid.Nil {
				return created, err
			}
			// 单条失败只影响它自己：记下后本轮跳过它，继续处理后面的到期定时任务（ADR-319）。
			failed = append(failed, id)
			if s.d.Logger != nil {
				s.d.Logger.Warn("定时任务触发失败", "routineId", id.String(), "err", err)
			}
			s.routineRecordFailure(ctx, id, err)
			continue
		}
		if id == uuid.Nil {
			break
		}
		if fired {
			created++
		}
	}
	n, err := s.routineTodoTick(ctx)
	created += n
	if err != nil {
		lastErr = err
	}
	return created, lastErr
}

// routineRecordFailure 在触发事务失败后（另一事务）推进 next_fire_at 并记一条失败运行，避免同一定时任务每分钟反复失败且无人知晓。
func (s *Service) routineRecordFailure(ctx context.Context, id uuid.UUID, cause error) {
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := s.routineLoadTx(ctx, tx, id)
		if err != nil {
			return err
		}
		now := s.d.Now()
		next, err := s.routineNextFireTx(ctx, tx, r.cron, s.routineLocation(r.Timezone), now)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, routineQ("routine_advance"), r.ID, next); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, routineQ("routine_run_insert"), s.d.NewID(), r.ID, r.userID, "schedule", now.UTC(), routineStatusFailed,
			nil, nil, truncRunes("触发失败："+cause.Error(), 500), now, now, nil, nil, nil)
		return err
	})
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("记录定时任务触发失败", "routineId", id.String(), "err", err)
		}
		// 兜底：连定时任务本身都读不出来（数据损坏等）时，至少把下次运行时间推后，避免每分钟反复失败（ADR-319）。
		if perr := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, routineQ("routine_postpone"), id, s.d.Now().Add(routineFailurePostpone))
			return err
		}); perr != nil && s.d.Logger != nil {
			s.d.Logger.Warn("推后定时任务下次运行时间失败", "routineId", id.String(), "err", perr)
		}
	}
}

// routineFailurePostpone 是定时任务触发失败且无法计算下次运行时间时的兜底推后时长。
const routineFailurePostpone = time.Hour

// routineDateRetryLater 日期触发检查遇到暂时错误：若当天（定时任务时区）还来得及，routineDateRetry 后重试，
// 否则保持已推进的下次检查时间（ADR-319）。
func (s *Service) routineDateRetryLater(ctx context.Context, r *routineView, now, next time.Time) {
	loc := s.routineLocation(r.Timezone)
	retry := now.Add(routineDateRetry)
	if !routineDayStart(retry, loc).Equal(routineDayStart(now, loc)) || (!next.IsZero() && !retry.Before(next)) {
		return
	}
	if err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, routineQ("routine_advance"), r.ID, retry.UTC())
		return err
	}); err != nil && s.d.Logger != nil {
		s.d.Logger.Warn("设置日期触发重试时间失败", "routineId", r.ID.String(), "err", err)
	}
}

// routineFireResult 是一次触发的结果；TaskID 为空表示已记跳过。
type routineFireResult struct {
	RunID          uuid.UUID
	TaskID         uuid.UUID
	ConversationID uuid.UUID
	Skipped        string
}

// routineSkipReasonTx 返回不能运行的原因（空 = 可以运行）。事件触发（ev != nil）不受 "上一次还没结束" 限制，但受每小时上限约束。
func (s *Service) routineSkipReasonTx(ctx context.Context, tx pgx.Tx, r *routineView, ev *routineEventFire, now time.Time) (string, error) {
	var status, tz string
	if err := tx.QueryRow(ctx, routineQ("routine_user_state"), r.userID).Scan(&status, &tz); err != nil {
		return "", fmt.Errorf("读取员工状态: %w", err)
	}
	if status != "active" {
		return "账号已停用，定时任务未运行", nil
	}
	if s.AssistantDisabled() {
		return "AI 助理未启用，定时任务未运行；请联系管理员开启", nil
	}
	list, err := loadAssistantSuspensions(ctx, tx)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(list, func(e assistantSuspension) bool { return e.UserID == r.userID }) {
		return "管理员已暂停你的 AI 助理，定时任务未运行", nil
	}
	if ev != nil {
		limit, err := routineIntSetting(ctx, tx, SettingAgentEventTriggersPerHour, defaultEventTriggersPerHour, 1, 1000)
		if err != nil {
			return "", err
		}
		var n int
		if err := tx.QueryRow(ctx, routineQ("routine_user_event_count"), r.userID, now.Add(-time.Hour)).Scan(&n); err != nil {
			return "", fmt.Errorf("统计事件触发次数: %w", err)
		}
		if n >= limit {
			return fmt.Sprintf("触发过于频繁（每小时最多 %d 次），本次跳过", limit), nil
		}
		return "", nil
	}
	var active bool
	if err := tx.QueryRow(ctx, routineQ("routine_active_run"), r.ID).Scan(&active); err != nil {
		return "", fmt.Errorf("检查定时任务上一次运行: %w", err)
	}
	if active {
		return "上一次运行还没结束，本次跳过", nil
	}
	return "", nil
}

// fireRoutineTx 在调用方事务中触发一次定时任务：可以运行时建对话消息、任务与运行记录；否则记一条跳过。
// 计划触发若该计划时间已有运行记录（其他实例已处理）则什么也不做。
func (s *Service) fireRoutineTx(ctx context.Context, tx pgx.Tx, r *routineView, trigger string, slot, now time.Time, ev *routineEventFire) (*routineFireResult, error) {
	reason, err := s.routineSkipReasonTx(ctx, tx, r, ev, now)
	if err != nil {
		return nil, err
	}
	var eventKey, subjectKey, subjectTitle *string
	if ev != nil {
		eventKey, subjectKey, subjectTitle = &ev.EventKey, &ev.SubjectKey, &ev.SubjectTitle
	}
	runID := s.d.NewID()
	if reason != "" {
		if _, err := tx.Exec(ctx, routineQ("routine_run_insert"), runID, r.ID, r.userID, trigger, slot, routineStatusSkipped,
			nil, nil, reason, now, now, eventKey, subjectKey, subjectTitle); err != nil {
			return nil, fmt.Errorf("记录定时任务跳过: %w", err)
		}
		return &routineFireResult{RunID: runID, Skipped: reason}, nil
	}
	tag, err := tx.Exec(ctx, routineQ("routine_run_insert"), runID, r.ID, r.userID, trigger, slot, routineStatusRunning,
		nil, nil, nil, now, nil, eventKey, subjectKey, subjectTitle)
	if err != nil {
		return nil, fmt.Errorf("写定时任务运行记录: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return &routineFireResult{Skipped: "duplicate"}, nil // 同一计划时间已触发过
	}
	// 固定对话（ADR-253）：首次运行或员工删除后重建
	convID := uuid.Nil
	if r.ConversationID != nil {
		var ok bool
		if err := tx.QueryRow(ctx, routineQ("routine_conversation_ok"), *r.ConversationID, r.userID).Scan(&ok); err != nil {
			return nil, fmt.Errorf("检查定时任务对话: %w", err)
		}
		if ok {
			convID = *r.ConversationID
		}
	}
	if convID == uuid.Nil {
		convID = s.d.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, NULL, $2, $3, 0, $4, $4, 'personal')`, convID, r.userID, truncateAgentRunes("定时任务："+r.Name, conversationTitleMax), now); err != nil {
			return nil, fmt.Errorf("创建定时任务对话: %w", err)
		}
	} else if _, err := tx.Exec(ctx, `SELECT 1 FROM platform.assistant_conversation WHERE id = $1 FOR UPDATE`, convID); err != nil {
		return nil, fmt.Errorf("锁定定时任务对话: %w", err)
	}
	sessionID, runtimeID, err := s.resolvePersonalSessionTx(ctx, tx, r.userID, convID, now)
	if err != nil {
		return nil, err
	}
	goalText := "定时任务「" + r.Name + "」：" + r.Instruction
	if ev != nil && ev.Reason != "" {
		goalText += "\n触发原因：" + ev.Reason
	}
	goal := truncateAgentRunes(goalText, maxTaskGoalLen)
	task, err := s.CreateTaskTx(ctx, tx, CreateTaskInput{
		ConversationID: convID,
		UserID:         r.userID,
		Goal:           goal,
		Source:         []string{SourceRoutine},
		AllowedCaps:    []string{contract.AgentAllCaps},
		Budget:         json.RawMessage(`{}`), // ADR-307：只按余额限制；防失控靠循环保护与墙钟
		SessionID:      sessionID,
		UserRuntimeID:  runtimeID,
		Priority:       routineTaskPriority,
	})
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.agent_routine_run SET task_id = $2, conversation_id = $3 WHERE id = $1`, runID, task.ID, convID); err != nil {
		return nil, fmt.Errorf("关联定时任务触发的任务: %w", err)
	}
	var seq int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM platform.assistant_message WHERE conversation_id = $1`, convID).Scan(&seq); err != nil {
		return nil, fmt.Errorf("分配消息序号: %w", err)
	}
	text := "定时任务「" + r.Name + "」开始运行：" + r.Instruction
	if trigger == "manual" {
		text = "定时任务「" + r.Name + "」（手动运行）：" + r.Instruction
	}
	meta := map[string]any{"taskId": task.ID, "stream": true, "routineId": r.ID, "runId": runID, "source": SourceRoutine}
	if ev != nil {
		text = "定时任务「" + r.Name + "」被触发：" + ev.Reason + "。要做的事：" + r.Instruction
		if ev.Ref != nil {
			meta["trigger"] = ev.Ref
		}
	}
	content, _ := json.Marshal([]map[string]any{{"type": "text", "text": text}})
	resultJSON, _ := json.Marshal(meta)
	if _, err := tx.Exec(ctx, `INSERT INTO platform.assistant_message (conversation_id, seq, role, content, result, created_at)
VALUES ($1, $2, 'user', $3::jsonb, $4::jsonb, $5)`, convID, seq, string(content), string(resultJSON), now); err != nil {
		return nil, fmt.Errorf("写定时任务消息: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.assistant_conversation SET updated_at = GREATEST(updated_at, $2) WHERE id = $1`, convID, now); err != nil {
		return nil, fmt.Errorf("更新对话时间: %w", err)
	}
	if _, err := tx.Exec(ctx, routineQ("routine_mark_run"), r.ID, now, convID); err != nil {
		return nil, fmt.Errorf("更新定时任务: %w", err)
	}
	return &routineFireResult{RunID: runID, TaskID: task.ID, ConversationID: convID}, nil
}

// ---- 任务状态钩子 ----

func routineRunStatusFor(to TaskState) string {
	switch to {
	case TaskQueued, TaskRunning:
		return routineStatusRunning
	case TaskWaitingUser, TaskWaitingApproval, TaskWaitingExternal:
		return routineStatusWaiting
	case TaskBlocked:
		return routineStatusBlocked
	case TaskDone:
		return routineStatusDone
	case TaskFailed:
		return routineStatusFailed
	case TaskCancelled:
		return routineStatusCancelled
	}
	return ""
}

// routineTaskStateTx 在任务迁移的同一事务中更新定时任务运行记录；任务进入 done / failed / 非超时 blocked 时写定时任务通知，
// 返回 handled = true（调用方不再写通用任务通知）。不是定时任务触发的任务时什么也不做。
func (s *Service) routineTaskStateTx(ctx context.Context, tx pgx.Tx, task *Task, to TaskState, trigger TaskTrigger,
	taskErr *TaskError, result json.RawMessage, at time.Time) (bool, error) {
	if task == nil || !slices.Contains(task.Source, SourceRoutine) {
		return false, nil
	}
	var runID, routineID uuid.UUID
	var status, name string
	var convID *uuid.UUID
	err := tx.QueryRow(ctx, routineQ("routine_run_by_task"), task.ID).Scan(&runID, &status, &routineID, &name, &convID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("读取定时任务运行记录: %w", err)
	}
	next := routineRunStatusFor(to)
	if next == "" {
		return false, nil
	}
	var summary, errText *string
	var finished *time.Time
	switch to {
	case TaskDone:
		var r struct {
			Summary string `json:"summary"`
		}
		if json.Unmarshal(result, &r) == nil && strings.TrimSpace(r.Summary) != "" {
			v := truncRunes(r.Summary, 2000)
			summary = &v
		}
		finished = &at
	case TaskFailed, TaskBlocked, TaskCancelled:
		msg := ""
		if taskErr != nil {
			msg = taskErr.Message
			if msg == "" {
				msg = defaultTaskErrorMessage(taskErr.Reason)
			}
		}
		if to == TaskBlocked && trigger == TriggerTimeout {
			msg = "等待你处理超时，已暂停；回到对话里点 \"继续\" 即可接着做"
		}
		if to == TaskCancelled && msg == "" {
			msg = "已取消"
		}
		if msg != "" {
			errText = &msg
		}
		finished = &at
	}
	if _, err := tx.Exec(ctx, routineQ("routine_run_set_status"), runID, next, summary, errText, finished); err != nil {
		return false, fmt.Errorf("更新定时任务运行记录: %w", err)
	}
	if to != TaskDone && to != TaskFailed && !(to == TaskBlocked && trigger != TriggerTimeout) {
		return false, nil
	}
	title := "定时任务「" + name + "」已完成"
	body := ""
	switch to {
	case TaskDone:
		if summary != nil {
			body = *summary
		}
	case TaskFailed:
		title = "定时任务「" + name + "」运行失败"
	case TaskBlocked:
		title = "定时任务「" + name + "」需要你处理"
	}
	if errText != nil {
		body = *errText
	}
	if err := s.insertTaskNotificationTx(ctx, tx, s.d.NewID(), task, NotifyKindAgentTask, title, body, at); err != nil {
		return false, err
	}
	return true, nil
}

// ---- 能力实现 ----

func (s *Service) routineMe(c *contract.Call) (uuid.UUID, error) {
	if c.Principal == nil {
		return uuid.Nil, contract.Errorf(contract.CodeUnauthenticated, "需要登录")
	}
	return c.Principal.UserID, nil
}

// routineDraftTx 校验输入（创建时全部必填；修改时缺省取原值）。
func (s *Service) routineDraftTx(ctx context.Context, tx pgx.Tx, me uuid.UUID, in routineInput, base *routineView) (routineDraft, error) {
	var d routineDraft
	limits, err := routineLimitsTx(ctx, tx)
	if err != nil {
		return d, err
	}
	pick := func(v *string, old string) *string {
		if v == nil && base != nil {
			return &old
		}
		return v
	}
	var b routineView
	if base != nil {
		b = *base
	}
	if d.Name, err = normalizeRoutineText("name", pick(in.Name, b.Name), routineNameMax); err != nil {
		return d, err
	}
	if d.Instruction, err = normalizeRoutineText("instruction", pick(in.Instruction, b.Instruction), routineInstructionMax); err != nil {
		return d, err
	}
	tr := RoutineTrigger{Kind: RoutineTriggerSchedule}
	switch {
	case in.Trigger != nil:
		tr = *in.Trigger
	case base != nil && b.Trigger != nil:
		tr = *b.Trigger
	}
	if d.Trigger, err = normalizeRoutineTrigger(tr); err != nil {
		return d, err
	}
	d.PerRecordDaily = 1
	switch {
	case in.PerRecordDaily != nil:
		if *in.PerRecordDaily < 1 || *in.PerRecordDaily > 10 {
			return d, validation("perRecordDaily", reasonInvalid, "同一条记录每天最多触发 1–10 次")
		}
		d.PerRecordDaily = *in.PerRecordDaily
	case base != nil && b.PerRecordDaily > 0:
		d.PerRecordDaily = b.PerRecordDaily
	}
	sched := in.Schedule
	if sched == nil && base != nil && (base.Trigger == nil || base.Trigger.Kind == d.Trigger.Kind) {
		sched = &b.Schedule
	}
	switch d.Trigger.Kind {
	case RoutineTriggerRecord, RoutineTriggerTodo:
		d.Schedule, d.Cron = RoutineSchedule{}, routineCron{} // 事件发生时触发，没有计划时间
	case RoutineTriggerDate:
		// 日期触发：每天在检查时间查一次（缺省 09:00）
		t := "09:00"
		if sched != nil && sched.Time != "" {
			t = sched.Time
		}
		if d.Schedule, d.Cron, err = compileRoutineSchedule(RoutineSchedule{Kind: RoutineKindDaily, Time: t}, limits.MinIntervalMinutes); err != nil {
			return d, err
		}
	default:
		if sched == nil || sched.Kind == "" {
			return d, validation("schedule", reasonRequired, "请选择运行时间")
		}
		if d.Schedule, d.Cron, err = compileRoutineSchedule(*sched, limits.MinIntervalMinutes); err != nil {
			return d, err
		}
	}
	if err := s.routineCheckSourceTx(ctx, me, d.Trigger); err != nil {
		return d, err
	}
	switch {
	case in.Timezone != nil && strings.TrimSpace(*in.Timezone) != "":
		d.Timezone = strings.TrimSpace(*in.Timezone)
		if err := validRoutineTimezone(d.Timezone); err != nil {
			return d, err
		}
	case base != nil:
		d.Timezone = b.Timezone
	default:
		if d.Timezone, err = s.routineDefaultTimezone(ctx, tx, me); err != nil {
			return d, err
		}
	}
	return d, nil
}

func (s *Service) routineList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	me, err := s.routineMe(c)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, routineQ("routine_list_user"), me)
		if err != nil {
			return fmt.Errorf("读取定时任务: %w", err)
		}
		items := []*routineView{}
		for rows.Next() {
			r, err := scanRoutine(rows)
			if err != nil {
				rows.Close()
				return fmt.Errorf("读取定时任务: %w", err)
			}
			r.User = nil
			items = append(items, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		limits, err := routineLimitsTx(ctx, tx)
		if err != nil {
			return err
		}
		limits.Used = len(items)
		tz, err := s.routineDefaultTimezone(ctx, tx, me)
		if err != nil {
			return err
		}
		out["items"], out["limits"], out["timezone"] = items, limits, tz
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) routineGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	me, err := s.routineMe(c)
	if err != nil {
		return nil, err
	}
	var in routineInput
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var out *routineView
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		r, err := s.routineOwnedTx(ctx, tx, *in.RoutineID, me)
		if err != nil {
			return err
		}
		if r.Runs, err = s.routineRunsTx(ctx, tx, r.ID); err != nil {
			return err
		}
		r.User = nil
		out = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) routinePreview(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	me, err := s.routineMe(c)
	if err != nil {
		return nil, err
	}
	var in routineInput
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	out := map[string]any{}
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		limits, err := routineLimitsTx(ctx, tx)
		if err != nil {
			return err
		}
		norm, rc, err := compileRoutineSchedule(*in.Schedule, limits.MinIntervalMinutes)
		if err != nil {
			return err
		}
		tz := ""
		if in.Timezone != nil && strings.TrimSpace(*in.Timezone) != "" {
			tz = strings.TrimSpace(*in.Timezone)
			if err := validRoutineTimezone(tz); err != nil {
				return err
			}
		} else if tz, err = s.routineDefaultTimezone(ctx, tx, me); err != nil {
			return err
		}
		loc := s.routineLocation(tz)
		now := s.d.Now()
		var isWorkday func(time.Time) bool
		if rc.WorkdaysOnly {
			if isWorkday, err = routineWorkdays(ctx, tx, now.AddDate(0, 0, -2), now.AddDate(0, 0, 400)); err != nil {
				return err
			}
		}
		runs := []string{}
		for _, t := range routineNextRuns(rc, loc, now, 3, isWorkday) {
			runs = append(runs, t.UTC().Format(time.RFC3339))
		}
		out["description"], out["cron"], out["nextRuns"], out["timezone"] = describeRoutineSchedule(norm), rc.Cron, runs, tz
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

// routineDryRun 生成确认卡预览（助理调用 create / update / delete 时，第 12.4 节）。
func (s *Service) routineDryRun(verb string) func(ctx context.Context, c *contract.Call) (string, error) {
	return func(ctx context.Context, c *contract.Call) (string, error) {
		if c.Principal == nil {
			return "", nil
		}
		me := c.Principal.UserID
		var in routineInput
		if err := json.Unmarshal(c.Args, &in); err != nil {
			return "", fmt.Errorf("解析参数: %w", err)
		}
		var text string
		err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
			var base *routineView
			if in.RoutineID != nil {
				r, err := s.routineOwnedTx(ctx, tx, *in.RoutineID, me)
				if err != nil {
					return err
				}
				base = r
			}
			if verb == "删除" && base != nil {
				text = "删除定时任务「" + base.Name + "」（" + base.Description + "）。删除后不再运行，已有的对话保留。"
				return nil
			}
			d, err := s.routineDraftTx(ctx, tx, me, in, base)
			if err != nil {
				return err
			}
			loc := s.routineLocation(d.Timezone)
			next, err := s.routineNextFireTx(ctx, tx, d.Cron, loc, s.d.Now())
			if err != nil {
				return err
			}
			text = routinePreviewText(verb, d, next, loc)
			return nil
		})
		return text, err
	}
}

func (s *Service) routineCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	me, err := s.routineMe(c)
	if err != nil {
		return nil, err
	}
	var in routineInput
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var out *routineView
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "agent:routine:"+me.String()); err != nil {
			return nil, fmt.Errorf("锁定员工定时任务: %w", err)
		}
		d, err := s.routineDraftTx(ctx, tx, me, in, nil)
		if err != nil {
			return nil, err
		}
		limits, err := routineLimitsTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		var n int
		if err := tx.QueryRow(ctx, routineQ("routine_count_user"), me).Scan(&n); err != nil {
			return nil, fmt.Errorf("统计定时任务: %w", err)
		}
		if n >= limits.MaxPerUser {
			return nil, validationf("name", reasonInvalid, "定时任务已达上限 %d 个，请先删除不用的定时任务", limits.MaxPerUser)
		}
		now := s.d.Now()
		next, err := s.routineNextFireTx(ctx, tx, d.Cron, s.routineLocation(d.Timezone), now)
		if err != nil {
			return nil, err
		}
		schedJSON, _ := json.Marshal(d.Schedule)
		id := s.d.NewID()
		tk, trJSON, app, obj := routineTriggerColumns(d.Trigger)
		if _, err := tx.Exec(ctx, routineQ("routine_insert"), id, me, d.Name, d.Instruction, string(schedJSON), d.Cron.Cron,
			d.Cron.WorkdaysOnly, d.Timezone, next, now, tk, trJSON, app, obj, d.PerRecordDaily); err != nil {
			return nil, fmt.Errorf("写入定时任务: %w", err)
		}
		if out, err = s.routineLoadTx(ctx, tx, id); err != nil {
			return nil, err
		}
		out.User = nil
		return &outcome{Value: out, Ident: map[string]any{"id": id}, Summary: map[string]any{"id": id, "schedule": out.Description}}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

// routineMutateOwned 是修改类能力的公共骨架：锁定并读取本人的定时任务，执行 fn，返回最新视图。
func (s *Service) routineMutateOwned(ctx context.Context, c *contract.Call, fn func(ctx context.Context, tx pgx.Tx, r *routineView, in routineInput, now time.Time) (any, error)) (*contract.Result, error) {
	me, err := s.routineMe(c)
	if err != nil {
		return nil, err
	}
	var in routineInput
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var out any
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM platform.agent_routine WHERE id = $1 FOR UPDATE`, *in.RoutineID); err != nil {
			return nil, fmt.Errorf("锁定定时任务: %w", err)
		}
		r, err := s.routineOwnedTx(ctx, tx, *in.RoutineID, me)
		if err != nil {
			return nil, err
		}
		v, err := fn(ctx, tx, r, in, s.d.Now())
		if err != nil {
			return nil, err
		}
		if v == nil {
			nr, err := s.routineLoadTx(ctx, tx, r.ID)
			if err != nil {
				return nil, err
			}
			nr.User = nil
			v = nr
		}
		out = v
		return &outcome{Value: v, Ident: map[string]any{"id": r.ID}, Summary: map[string]any{"id": r.ID}}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

func (s *Service) routineUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.routineMutateOwned(ctx, c, func(ctx context.Context, tx pgx.Tx, r *routineView, in routineInput, now time.Time) (any, error) {
		d, err := s.routineDraftTx(ctx, tx, r.userID, in, r)
		if err != nil {
			return nil, err
		}
		var next *time.Time
		if r.Enabled && !r.AdminPaused {
			if next, err = s.routineNextFireTx(ctx, tx, d.Cron, s.routineLocation(d.Timezone), now); err != nil {
				return nil, err
			}
		}
		schedJSON, _ := json.Marshal(d.Schedule)
		tk, trJSON, app, obj := routineTriggerColumns(d.Trigger)
		if _, err := tx.Exec(ctx, routineQ("routine_update"), r.ID, d.Name, d.Instruction, string(schedJSON), d.Cron.Cron,
			d.Cron.WorkdaysOnly, d.Timezone, next, now, tk, trJSON, app, obj, d.PerRecordDaily); err != nil {
			return nil, fmt.Errorf("修改定时任务: %w", err)
		}
		return nil, nil
	})
}

func (s *Service) routineDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.routineMutateOwned(ctx, c, func(ctx context.Context, tx pgx.Tx, r *routineView, _ routineInput, _ time.Time) (any, error) {
		if _, err := tx.Exec(ctx, routineQ("routine_delete"), r.ID); err != nil {
			return nil, fmt.Errorf("删除定时任务: %w", err)
		}
		return map[string]any{"id": r.ID, "deleted": true}, nil
	})
}

func (s *Service) routineSetEnabled(enabled bool) handlerFunc {
	return func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
		return s.routineMutateOwned(ctx, c, func(ctx context.Context, tx pgx.Tx, r *routineView, _ routineInput, now time.Time) (any, error) {
			if enabled && r.AdminPaused {
				return nil, contract.Errorf(contract.CodeConflict, "该定时任务已被管理员暂停，如需恢复请联系管理员")
			}
			var next *time.Time
			if enabled && !r.AdminPaused {
				var err error
				if next, err = s.routineNextFireTx(ctx, tx, r.cron, s.routineLocation(r.Timezone), now); err != nil {
					return nil, err
				}
			}
			if _, err := tx.Exec(ctx, routineQ("routine_set_enabled"), r.ID, enabled, next, now); err != nil {
				return nil, fmt.Errorf("修改定时任务状态: %w", err)
			}
			return nil, nil
		})
	}
}

func (s *Service) routineRunNow(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if s.AssistantDisabled() {
		return nil, contract.Errorf(contract.CodeUnavailable, "个人助理未启用，请联系管理员在配置中开启 assistant.enabled")
	}
	return s.routineMutateOwned(ctx, c, func(ctx context.Context, tx pgx.Tx, r *routineView, _ routineInput, now time.Time) (any, error) {
		if r.AdminPaused {
			return nil, contract.Errorf(contract.CodeConflict, "该定时任务已被管理员暂停，不能运行")
		}
		if r.Trigger != nil && r.Trigger.isEvent() {
			return nil, contract.Errorf(contract.CodeConflict, "这个定时任务在事件发生时自动运行，不能手动运行")
		}
		if r.Trigger != nil && r.Trigger.Kind == RoutineTriggerDate {
			n, err := s.fireRoutineDateTx(ctx, tx, r, now.UTC(), now)
			if err != nil {
				return nil, err
			}
			return map[string]any{"checked": true, "fired": n}, nil
		}
		res, err := s.fireRoutineTx(ctx, tx, r, "manual", now.UTC(), now, nil)
		if err != nil {
			return nil, err
		}
		if res.TaskID == uuid.Nil {
			return nil, contract.Errorf(contract.CodeConflict, "%s", strings.TrimSuffix(strings.TrimSuffix(res.Skipped, "，本次跳过"), "，定时任务未运行"))
		}
		return map[string]any{"runId": res.RunID, "taskId": res.TaskID, "conversationId": res.ConversationID}, nil
	})
}

func (s *Service) routineAdminList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID *uuid.UUID `json:"userId"`
		Status string     `json:"status"`
		Limit  int        `json:"limit"`
		Cursor string     `json:"cursor"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 || in.Limit > 100 {
		in.Limit = 50
	}
	offset := 0
	if in.Cursor != "" {
		n, err := strconv.Atoi(in.Cursor)
		if err != nil || n < 0 {
			return nil, validation("cursor", reasonInvalid, "cursor 无效")
		}
		offset = n
	}
	out := map[string]any{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, routineQ("routine_admin_list"), in.UserID, in.Status, offset, in.Limit+1)
		if err != nil {
			return fmt.Errorf("读取定时任务: %w", err)
		}
		items := []*routineView{}
		for rows.Next() {
			r, err := scanRoutine(rows)
			if err != nil {
				rows.Close()
				return fmt.Errorf("读取定时任务: %w", err)
			}
			items = append(items, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(items) > in.Limit {
			items = items[:in.Limit]
			out["nextCursor"] = strconv.Itoa(offset + in.Limit)
		}
		var total, active, paused, adminPaused, runs7d, failed7d int
		if err := tx.QueryRow(ctx, routineQ("routine_admin_summary"), s.d.Now().AddDate(0, 0, -7)).
			Scan(&total, &active, &paused, &adminPaused, &runs7d, &failed7d); err != nil {
			return fmt.Errorf("统计定时任务: %w", err)
		}
		out["items"] = items
		out["summary"] = map[string]int{"total": total, "active": active, "paused": paused, "adminPaused": adminPaused, "runs7d": runs7d, "failed7d": failed7d}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) routineAdminPause(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		RoutineID uuid.UUID `json:"routineId"`
		Paused    bool      `json:"paused"`
		Reason    string    `json:"reason"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	reason := strings.TrimSpace(in.Reason)
	if n := len([]rune(reason)); n > 200 {
		return nil, validation("reason", reasonInvalid, "原因不能超过 200 个字")
	}
	var out *routineView
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM platform.agent_routine WHERE id = $1 FOR UPDATE`, in.RoutineID); err != nil {
			return nil, fmt.Errorf("锁定定时任务: %w", err)
		}
		r, err := s.routineLoadTx(ctx, tx, in.RoutineID)
		if err != nil {
			return nil, err
		}
		now := s.d.Now()
		var pausedAt *time.Time
		var by *uuid.UUID
		var reasonArg *string
		var next *time.Time
		if in.Paused {
			pausedAt, reasonArg = &now, &reason
			if reason == "" {
				reasonArg = nil
			}
			uid := c.Principal.UserID
			by = &uid
		} else if r.Enabled {
			if next, err = s.routineNextFireTx(ctx, tx, r.cron, s.routineLocation(r.Timezone), now); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, routineQ("routine_set_admin_pause"), r.ID, pausedAt, by, reasonArg, next, now); err != nil {
			return nil, fmt.Errorf("修改定时任务: %w", err)
		}
		if in.Paused != r.AdminPaused {
			title := "管理员暂停了你的定时任务「" + r.Name + "」"
			body := reason
			if !in.Paused {
				title, body = "管理员恢复了你的定时任务「"+r.Name+"」", ""
			}
			link, _ := json.Marshal(map[string]string{"page": "assistant_routines", "routine": r.ID.String()})
			if _, err := tx.Exec(ctx, agentNotifyQ("notification_insert"), s.d.NewID(), r.userID, NotifyKindAgentTask, title,
				agentNullText(body), link, now); err != nil {
				return nil, fmt.Errorf("通知员工: %w", err)
			}
		}
		if out, err = s.routineLoadTx(ctx, tx, r.ID); err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: map[string]any{"id": r.ID}, Summary: map[string]any{"id": r.ID, "userId": r.userID, "paused": in.Paused}}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

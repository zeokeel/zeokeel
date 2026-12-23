package workflow

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/adhocore/gronx"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

//go:embed cleanup.sql
var cleanupSQL string

var cq = sqlfile.Parse(cleanupSQL)

// SystemTask 是平台内置定时任务（第 11.6 节）；Cron 按 server.timezone 解释。
type SystemTask struct {
	Name string
	Cron string
	Run  func(ctx context.Context) error
}

// SystemHooks 是由其他模块实现的内置定时任务（cmd/zeokeel 注入）；为空的不登记。
type SystemHooks struct {
	Trash       func(ctx context.Context) error // 回收站清理与软删除记录物理删除（data / schema），每天 03:00
	Attachments func(ctx context.Context) error // 附件孤儿标记与删除（files），每天 04:30
	OrgSync     func(ctx context.Context) error // 组织同步（platform），默认每天 02:00
	OrgSyncCron string
	SigningKeys func(ctx context.Context) error // 签名密钥轮换检查（auth），每天 06:00
}

// AddSystemTask 登记额外的系统定时任务（同名覆盖）。
func (e *Engine) AddSystemTask(t SystemTask) {
	e.sysMu.Lock()
	defer e.sysMu.Unlock()
	if e.extraTasks == nil {
		e.extraTasks = map[string]SystemTask{}
	}
	e.extraTasks[t.Name] = t
}

// SystemTasks 返回全部系统定时任务（内置清理 + 注入的钩子 + AddSystemTask 登记的）。
func (e *Engine) SystemTasks() []SystemTask {
	ts := []SystemTask{
		{"idempotency_cleanup", "0 * * * *", e.cleanIdempotency},
		{"auth_cleanup", "*/10 * * * *", e.cleanAuth},
		{"quota_usage_cleanup", "0 5 * * *", e.cleanQuota},
		{"record_share_cleanup", "0 4 * * *", e.cleanRecordShare},
		{"outbox_job_cleanup", "0 * * * *", e.cleanOutboxJobs},
		{"partition_maintenance", "30 3 * * *", e.maintainPartitions},
	}
	h := e.d.Hooks
	if h.Trash != nil {
		ts = append(ts, SystemTask{"trash_cleanup", "0 3 * * *", h.Trash})
	}
	if h.Attachments != nil {
		ts = append(ts, SystemTask{"attachment_cleanup", "30 4 * * *", h.Attachments})
	}
	if h.OrgSync != nil {
		c := h.OrgSyncCron
		if c == "" {
			c = "0 2 * * *"
		}
		ts = append(ts, SystemTask{"org_sync", c, h.OrgSync})
	}
	if h.SigningKeys != nil {
		ts = append(ts, SystemTask{"signing_key_rotation", "0 6 * * *", h.SigningKeys})
	}
	e.sysMu.Lock()
	defer e.sysMu.Unlock()
	for _, t := range e.extraTasks {
		ts = append(ts, t)
	}
	return ts
}

// RunSystemTask 立即执行一个系统任务（system.task 处理器与测试使用）。
func (e *Engine) RunSystemTask(ctx context.Context, name string) error {
	for _, t := range e.SystemTasks() {
		if t.Name == name {
			return t.Run(ctx)
		}
	}
	return queue.Permanent(fmt.Errorf("未知的系统任务 %s", name))
}

type systemTaskPayload struct {
	Name        string    `json:"name"`
	ScheduledAt time.Time `json:"scheduled_at"`
}

func (e *Engine) handleSystemTask(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p systemTaskPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	return queue.Outcome{}, e.RunSystemTask(ctx, p.Name)
}

// latestSlot 返回 (last, now] 内最晚的计划时间（停机期间错过的触发只补最近一次）。cron 按 loc 解释。
func latestSlot(cron string, last, now time.Time, loc *time.Location) (time.Time, bool, error) {
	prev, err := gronx.PrevTickBefore(cron, now.In(loc), true)
	if err != nil {
		return time.Time{}, false, err
	}
	if !prev.After(last) {
		return time.Time{}, false, nil
	}
	return prev.UTC(), true, nil
}

type scheduleItem struct {
	key  string
	cron string
	loc  *time.Location
	job  func(slot time.Time) queue.NewJob
}

// ScheduleOnce 执行一次调度（第 11.6 节）：一个平台事务中取 advisory lock（取不到返回 0），
// 对每个定时流程与内置任务计算到期的最近一次触发并入队，更新 schedule_state。每项在各自的保存点中执行，
// 单项失败只跳过该项并记日志（带调度键），不影响其他项。返回入队数。
func (e *Engine) ScheduleOnce(ctx context.Context, now time.Time) (int, error) {
	items, keep, ok := e.scheduleItems(ctx)
	fired := 0
	err := e.q.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		fired = 0
		var locked bool
		if err := tx.QueryRow(ctx, pq("scheduler_lock")).Scan(&locked); err != nil {
			return err
		}
		if !locked {
			return nil
		}
		for _, it := range items {
			// 每项一个保存点：单项失败（数据库报错、入队失败）只回滚并跳过该项，记日志后继续调度其他项。
			n, err := e.scheduleItemTx(ctx, tx, it, now)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				e.d.Logger.Error("调度：单项失败，已跳过", "key", it.key, "err", err)
				continue
			}
			fired += n
		}
		if !ok {
			return nil // 应用列表读取失败：不清理
		}
		keys := []string{}
		for _, it := range items {
			if strings.HasPrefix(it.key, "wf:") {
				keys = append(keys, it.key)
			}
		}
		_, err := tx.Exec(ctx, pq("schedule_delete_stale"), keys, keep)
		return err
	})
	return fired, err
}

// scheduleItemTx 在保存点中调度一项：返回入队数（0 或 1）；出错时回滚到保存点，外层事务仍可继续使用。
func (e *Engine) scheduleItemTx(ctx context.Context, tx pgx.Tx, it scheduleItem, now time.Time) (int, error) {
	sp, err := tx.Begin(ctx) // 嵌套事务即 SAVEPOINT
	if err != nil {
		return 0, fmt.Errorf("创建保存点: %w", err)
	}
	defer func() { _ = sp.Rollback(ctx) }() // 已提交时为空操作
	n, err := e.scheduleItem(ctx, sp, it, now)
	if err != nil {
		return 0, err
	}
	if err := sp.Commit(ctx); err != nil {
		return 0, fmt.Errorf("释放保存点: %w", err)
	}
	return n, nil
}

// scheduleItem 计算一项到期的最近一次触发并入队，更新 schedule_state。
func (e *Engine) scheduleItem(ctx context.Context, tx pgx.Tx, it scheduleItem, now time.Time) (int, error) {
	var last time.Time
	err := tx.QueryRow(ctx, pq("schedule_get"), it.key).Scan(&last)
	if errors.Is(err, pgx.ErrNoRows) {
		// 新建的定时从当前时间开始计算
		if _, err := tx.Exec(ctx, pq("schedule_insert"), it.key, now); err != nil {
			return 0, fmt.Errorf("写入调度状态: %w", err)
		}
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("读取调度状态: %w", err)
	}
	slot, ok, err := latestSlot(it.cron, last, now, it.loc)
	if err != nil {
		e.d.Logger.Error("cron 无效，跳过", "key", it.key, "cron", it.cron, "err", err)
		return 0, nil
	}
	if !ok {
		return 0, nil
	}
	j := it.job(slot)
	j.UniqueKey = it.key + ":" + slot.Format(time.RFC3339)
	if _, _, err := queue.Enqueue(ctx, tx, j); err != nil {
		return 0, fmt.Errorf("入队: %w", err)
	}
	if _, err := tx.Exec(ctx, pq("schedule_set"), it.key, slot); err != nil {
		return 0, fmt.Errorf("更新调度状态: %w", err)
	}
	return 1, nil
}

// WorkflowScheduleKey 是定时流程的调度键 wf:<应用 key>:<流程稳定 ID>:<hex(sha256(<cron> " " <时区>)) 前 8 位>（第 11.6 节）：
// 修改 cron 或时区后键随之改变，从当前时间重新计算。
func WorkflowScheduleKey(app, workflowID, cron string, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	sum := sha256.Sum256([]byte(cron + " " + loc.String()))
	return "wf:" + app + ":" + workflowID + ":" + hex.EncodeToString(sum[:])[:8]
}

// scheduleItems 返回全部定时项；keep 为读取定义失败的应用的键前缀（LIKE 模式），ok = false 表示应用列表读取失败。
func (e *Engine) scheduleItems(ctx context.Context) (items []scheduleItem, keep []string, ok bool) {
	keep = []string{}
	for _, t := range e.SystemTasks() {
		name := t.Name
		items = append(items, scheduleItem{key: "sys:" + name, cron: t.Cron, loc: e.d.ServerTZ, job: func(slot time.Time) queue.NewJob {
			b, _ := json.Marshal(systemTaskPayload{Name: name, ScheduledAt: slot})
			return queue.NewJob{Queue: queue.QueueMaintenance, Kind: KindSystemTask, Payload: b, MaxAttempts: 3}
		}})
	}
	apps, err := e.ActiveApps(ctx)
	if err != nil {
		e.d.Logger.Error("调度：读取应用列表失败", "err", err)
		return items, keep, false
	}
	for _, app := range apps {
		defs, err := e.d.Defs.Current(ctx, app)
		if err != nil {
			if !errors.Is(err, ErrNotPublished) {
				e.d.Logger.Error("调度：读取应用定义失败", "app", app, "err", err)
				keep = append(keep, "wf:"+app+":%")
			}
			continue
		}
		for _, wf := range defs.SortedWorkflows() {
			if wf.Cron == "" {
				continue
			}
			app, wfID := app, wf.ID
			items = append(items, scheduleItem{key: WorkflowScheduleKey(app, wfID, wf.Cron, wf.Loc), cron: wf.Cron, loc: wf.Loc, job: func(slot time.Time) queue.NewJob {
				s := slot
				b, _ := json.Marshal(triggerPayload{App: app, WorkflowID: wfID, ScheduledAt: &s})
				return queue.NewJob{Queue: queue.QueueWorkflow, Kind: KindWorkflowTrigger, AppKey: app, Payload: b}
			}})
		}
	}
	return items, keep, true
}

// RunScheduler 启动时先补建分区（ADR-525；migrator 池为空时跳过），之后每分钟（整分）执行一次调度，直到 ctx 取消。
func (e *Engine) RunScheduler(ctx context.Context) error {
	if e.d.Migrator != nil {
		if err := e.EnsurePartitions(ctx); err != nil && ctx.Err() == nil {
			e.d.Logger.Error("启动时补建分区失败", "err", err)
		}
	}
	for {
		now := e.d.Now()
		next := now.Truncate(time.Minute).Add(time.Minute)
		t := time.NewTimer(next.Sub(now))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
		if _, err := e.ScheduleOnce(ctx, e.d.Now()); err != nil && ctx.Err() == nil {
			e.d.Logger.Error("调度失败", "err", err)
		}
	}
}

// ---- 清理任务 ----

func (e *Engine) platformExec(ctx context.Context, names ...string) error {
	return e.q.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		for _, n := range names {
			if _, err := tx.Exec(ctx, cq.Q(n)); err != nil {
				return fmt.Errorf("%s: %w", n, err)
			}
		}
		return nil
	})
}

// eachApp 以 zeokeel_app_<key>_rw 对每个 active 应用执行语句；单个应用失败只记录日志。
func (e *Engine) eachApp(ctx context.Context, name string) error {
	apps, err := e.ActiveApps(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, app := range apps {
		err := appTx(ctx, e.d.DB, app, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			_, err := tx.Exec(ctx, strings.ReplaceAll(cq.Q(name), "{{sys}}", n.SysSchema))
			return err
		})
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == pgerrcode.UndefinedTable {
			continue // 应用尚未完成迁移（系统表未建）
		}
		if err != nil {
			e.d.Logger.Error("清理任务失败", "task", name, "app", app, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", app, err))
		}
	}
	return errors.Join(errs...)
}

func (e *Engine) cleanIdempotency(ctx context.Context) error {
	return errors.Join(e.platformExec(ctx, "platform_idempotency"), e.eachApp(ctx, "app_idempotency"))
}

func (e *Engine) cleanAuth(ctx context.Context) error {
	// 确认清理优先走注入的 Go 实现（含 approved 超时的幂等恢复：executed/failed + agent_result；审计第十轮高 1）。
	// 未注入（纯 workflow 单测/嵌入）时回退 SQL：仅 expire/purge，不再直接把 approved 置 failed（避免绕过幂等恢复）。
	var confirmErr error
	if e.d.ConfirmCleanup != nil {
		confirmErr = e.d.ConfirmCleanup(ctx)
	} else {
		confirmErr = e.platformExec(ctx, "confirmation_expire", "confirmation_purge")
	}
	return errors.Join(confirmErr, e.platformExec(ctx, "session_purge", "auth_request_purge",
		"auth_code_purge", "login_failure_purge", "instance_purge"))
}

func (e *Engine) cleanQuota(ctx context.Context) error {
	return e.platformExec(ctx, "quota_usage_purge")
}

func (e *Engine) cleanRecordShare(ctx context.Context) error {
	return e.eachApp(ctx, "record_share_purge")
}

func (e *Engine) cleanOutboxJobs(ctx context.Context) error {
	_, err := e.q.PurgeFinished(ctx)
	return errors.Join(err, e.eachApp(ctx, "outbox_purge"))
}

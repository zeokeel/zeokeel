package platform

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
)

// Agent worker 循环（第 20.3.6、20.3.9 节）：周期性维护扫描（stalled / waiting 到期 / 孤儿恢复）→
// ClaimTasks 领取任务 → 并发执行 RunTask（≤ Concurrency）并在途维持心跳（HeartbeatTask）→ 优雅退出。
// 由 cmd/zeokeel 的 setupAgentRuntime 经 env.spawn 启动；测试可直接用 NewAgentWorker + 真实 DB + fake model。

const (
	defaultAgentWorkerMaintenanceLimit = 50
	agentWorkerShutdownWait            = 5 * time.Second
	// agentWorkerHeartbeatTimeout 是心跳与执行收尾写库的超时（DB 抖动时不让心跳无限卡住）。
	agentWorkerHeartbeatTimeout = 10 * time.Second
	// agentWorkerWakeCheck 是收到任务事件唤醒后复核状态的最短间隔（合并流式输出产生的大量唤醒）。
	agentWorkerWakeCheck = 500 * time.Millisecond
)

// AgentWorkerTickResult 是一次 worker Tick 的统计（测试与可观测用）。
type AgentWorkerTickResult struct {
	MarkedStalled   []uuid.UUID // 本次因心跳超时转 blocked(stalled) 的任务
	ExpiredWaiting  []uuid.UUID // 本次因等待 TTL 到期转 blocked(timeout) 的任务
	Recovered       int         // 本次孤儿恢复处理的任务数
	ResumedConfirms int         // 本次补偿回灌的确认数（已 executed/failed/rejected 但任务仍 waiting_approval）
	Claimed         int         // 本次领取的任务数
	Processed       int         // 本次执行完成（RunTask 返回）的任务数
	Failed          int         // 本次执行返回错误的任务数
}

// AgentWorker 是 Agent 任务 worker。
type AgentWorker struct {
	svc *Service
	o   AgentWorkerOptions

	mu          sync.Mutex
	inflight    int  // 已领取仍在执行的任务数（Run 的非阻塞调度使用；RunTask 真正返回后才归还）
	conc        int  // 当前同时执行数（ConcurrencyFn 每轮刷新；调小时不打断在执行的任务，只是不再领取）
	maintaining bool // 后台维护扫描进行中（单飞）
}

// NewAgentWorker 创建 worker（cmd 的 setupAgentRuntime 调用；测试可直接用于真实 DB + fake model）。
func NewAgentWorker(s *Service, o AgentWorkerOptions) *AgentWorker {
	if o.Concurrency <= 0 {
		o.Concurrency = DefaultAgentWorkerConcurrency
	}
	if o.Tick <= 0 {
		o.Tick = DefaultAgentWorkerTick
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = DefaultAgentWorkerHeartbeat
	}
	if o.Lease <= 0 {
		o.Lease = DefaultAgentLease
	}
	return &AgentWorker{svc: s, o: o, conc: o.Concurrency}
}

// refreshConcurrency 按 ConcurrencyFn 刷新当前同时执行数（每轮调度前调用）。
func (w *AgentWorker) refreshConcurrency(ctx context.Context) {
	if w.o.ConcurrencyFn == nil {
		return
	}
	n := w.o.ConcurrencyFn(ctx)
	if n <= 0 {
		return
	}
	w.mu.Lock()
	if n != w.conc {
		w.log().Info("Agent worker 同时执行数已更新", "from", w.conc, "to", n)
	}
	w.conc = n
	w.mu.Unlock()
}

// concurrency 返回当前同时执行数。
func (w *AgentWorker) concurrency() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.conc
}

// Run 启动 worker 循环（由 cmd 经 env.spawn 启动）：每个 tick 做维护扫描，并按空余并发槽位领取任务后
// **非阻塞**启动执行（不再等整批任务结束才进入下一轮），因此慢任务不会阻塞其它任务领取、也不会暂停维护扫描；
// ctx 取消时停止领取、取消在途执行并等待其收尾，然后返回 nil（优雅退出）。
func (w *AgentWorker) Run(ctx context.Context) error {
	ticker := time.NewTicker(w.o.Tick)
	defer ticker.Stop()
	for {
		if err := w.dispatch(ctx); err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			w.log().Warn("Agent worker tick 失败", "err", err)
		}
		select {
		case <-ctx.Done():
			w.waitInflight(agentWorkerShutdownWait + 5*time.Second)
			return nil
		case <-ticker.C:
		}
	}
}

// dispatch 触发一轮维护扫描（后台单飞执行，不阻塞领取；ADR-319），并按空余并发槽位领取任务、非阻塞启动执行（审计 M2）。
func (w *AgentWorker) dispatch(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w.startMaintenance(ctx)
	w.refreshConcurrency(ctx)
	free := w.freeSlots()
	if free <= 0 {
		return nil
	}
	claimed, err := w.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: free, Lease: w.o.Lease, MaxPerUser: MaxActiveTasksPerUser})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("领取 Agent 任务: %w", err)
	}
	for _, task := range claimed {
		taskID := task.ID
		taskRef := task
		w.taskStarted()
		run.Go(ctx, "agent-task", func(c context.Context) error {
			defer w.taskDone()
			processed, failed := w.runClaimed(c, taskRef)
			if failed {
				w.log().Warn("Agent 任务执行失败", "taskId", taskID.String(), "processed", processed)
			}
			return nil
		}, func(name string, err error) {
			w.log().Error("Agent 任务执行异常", "taskId", taskID.String(), "err", err)
		})
	}
	return nil
}

// startMaintenance 在后台执行一轮维护扫描；上一轮尚未结束时跳过（单飞）。审批过期回灌等慢操作因此不会推迟领取（ADR-319）。
func (w *AgentWorker) startMaintenance(ctx context.Context) {
	w.mu.Lock()
	if w.maintaining {
		w.mu.Unlock()
		return
	}
	w.maintaining = true
	w.mu.Unlock()
	run.Go(ctx, "agent-maintenance", func(c context.Context) error {
		defer func() {
			w.mu.Lock()
			w.maintaining = false
			w.mu.Unlock()
		}()
		w.maintain(c, nil)
		return nil
	}, func(_ string, err error) {
		w.log().Error("Agent 维护扫描异常", "err", err)
	})
}

// maintain 执行一轮维护扫描。每一步独立：某一步（或其中某个任务）出错只记日志，不影响其余步骤与随后的领取（ADR-319）。
func (w *AgentWorker) maintain(ctx context.Context, res *AgentWorkerTickResult) {
	const limit = defaultAgentWorkerMaintenanceLimit
	warn := func(what string, err error) {
		if err != nil && ctx.Err() == nil {
			w.log().Warn("Agent 维护扫描出错（不影响领取）", "step", what, "err", err)
		}
	}
	ids, err := w.svc.MarkStalledTasks(ctx, limit)
	warn("标记心跳超时任务", err)
	if res != nil && ids != nil {
		res.MarkedStalled = ids
	}
	if ctx.Err() != nil {
		return
	}
	ids, err = w.svc.ExpireWaitingTasks(ctx, limit)
	warn("处理等待到期任务", err)
	if res != nil && ids != nil {
		res.ExpiredWaiting = ids
	}
	if ctx.Err() != nil {
		return
	}
	n := w.svc.ResumeStaleAgentConfirmations(ctx, limit)
	if res != nil {
		res.ResumedConfirms = n
	}
	w.svc.ResumeStaleAgentApprovals(ctx, limit)
	w.svc.WithdrawPendingAgentApprovals(ctx, limit) // ADR-296：撤回终态任务遗留的审批实例
	if ctx.Err() != nil {
		return
	}
	recs, err := w.svc.RecoverOrphanTasks(ctx, limit)
	warn("恢复孤儿任务", err)
	if ctx.Err() != nil {
		return
	}
	_, err = w.svc.SweepLostShellJobs(ctx, limit) // 实例重启后丢失的后台命令（ADR-507）
	warn("判定丢失的后台命令", err)
	if res != nil {
		res.Recovered = len(recs)
	}
}

func (w *AgentWorker) taskStarted() {
	w.mu.Lock()
	w.inflight++
	w.mu.Unlock()
}

func (w *AgentWorker) taskDone() {
	w.mu.Lock()
	if w.inflight > 0 {
		w.inflight--
	}
	w.mu.Unlock()
}

func (w *AgentWorker) freeSlots() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	free := w.conc - w.inflight
	if free < 0 {
		free = 0
	}
	return free
}

func (w *AgentWorker) waitInflight(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for {
		w.mu.Lock()
		n := w.inflight
		w.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			w.log().Warn("Agent worker 优雅退出等待在途任务超时", "inflight", n)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (w *AgentWorker) log() *slog.Logger {
	if w.svc != nil && w.svc.d.Logger != nil {
		return w.svc.d.Logger
	}
	return slog.Default()
}

// Tick 执行一轮：维护扫描（MarkStalledTasks / ExpireWaitingTasks / RecoverOrphanTasks；出错只记日志）→
// ClaimTasks（最多 Concurrency 个；同会话串行 / 每用户上限由 ClaimTasks 保证）→ 并发执行并在途心跳。
func (w *AgentWorker) Tick(ctx context.Context) (*AgentWorkerTickResult, error) {
	res := &AgentWorkerTickResult{MarkedStalled: []uuid.UUID{}, ExpiredWaiting: []uuid.UUID{}}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	w.maintain(ctx, res)
	if err := ctx.Err(); err != nil {
		return res, err
	}

	w.refreshConcurrency(ctx)
	claimed, err := w.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: w.concurrency(), Lease: w.o.Lease, MaxPerUser: MaxActiveTasksPerUser})
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, fmt.Errorf("领取 Agent 任务: %w", err)
	}
	res.Claimed = len(claimed)
	if len(claimed) == 0 {
		return res, nil
	}

	g, gctx := run.WithContext(ctx)
	var mu sync.Mutex
	for _, task := range claimed {
		taskRef := task
		g.Go("agent-task", func(c context.Context) error {
			processed, failed := w.runClaimed(c, taskRef)
			mu.Lock()
			if processed {
				res.Processed++
			}
			if failed {
				res.Failed++
			}
			mu.Unlock()
			return nil
		})
	}
	_ = g.Wait()
	_ = gctx
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	return res, nil
}

// runClaimed 执行单个已领取任务：RunTask 在独立 goroutine（经 internal/run）中运行，本 goroutine 负责在途心跳；
// 心跳失败（租约丢失/任务被取消）或 ctx 取消时**先取消**任务执行再等待其收尾（RunTask 会把在途回合标记 failed，不写 failed/blocked）。
// 任务事件唤醒（取消 / 终态迁移提交后的 agent_task_event 通知）时立即复核状态，已离开 running 就取消在途执行，
// 不必等到下一次心跳（ADR-319）。本函数只在 RunTask 真正返回后才返回，调用方据此归还并发槽位。
// RunTask 返回错误时按 ADR-319 计数退避（recordTaskRunError），正常返回时清零；优雅退出/取消时释放仍持有的租约
// （仅当 lease_until 仍等于本 worker 最后已知值），让任务可被重新领取（审计 M5）。
func (w *AgentWorker) runClaimed(ctx context.Context, task *Task) (processed, failed bool) {
	taskID := task.ID
	var leaseUntil time.Time
	if task.LeaseUntil != nil {
		leaseUntil = *task.LeaseUntil
	}
	taskCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	wake, _, unsubscribe := w.svc.agentEventHub().subscribe(taskID)
	defer unsubscribe()
	done := make(chan error, 1)
	run.Go(taskCtx, "agent-run-task", func(c context.Context) error {
		_, err := w.svc.RunTask(c, taskID)
		// 取消/关停导致的 ctx 错误不是失败；run.Go 的错误回调只用于真正的错误回传与 panic 记录。
		if err == nil || c.Err() == nil {
			done <- err
		} else {
			done <- nil
		}
		return nil
	}, func(name string, err error) {
		w.log().Error("Agent 任务执行异常", "taskId", taskID.String(), "err", err)
		select {
		case done <- err:
		default:
		}
	})
	// stop 取消在途执行并等待 RunTask 返回（超过 agentWorkerShutdownWait 只记日志、继续等待：
	// 并发槽位与租约都要等执行真正结束后才归还，避免与新 worker 并发执行同一任务）。
	stop := func() {
		cancel()
		select {
		case <-done:
			return
		case <-time.After(agentWorkerShutdownWait):
			w.log().Warn("Agent 任务收尾超时，继续等待其结束", "taskId", taskID.String())
		}
		<-done
	}
	// leftRunning 复核任务是否已离开 running（被取消 / 进入终态 / 等待）。
	leftRunning := func() bool {
		cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), agentWorkerHeartbeatTimeout)
		defer ccancel()
		cur, err := w.svc.GetTask(cctx, taskID)
		return err == nil && cur.State != TaskRunning
	}
	hb := time.NewTicker(w.o.Heartbeat)
	defer hb.Stop()
	check := time.NewTicker(agentWorkerWakeCheck)
	defer check.Stop()
	woken := false
	for {
		select {
		case err := <-done:
			if ctx.Err() != nil {
				// 取消与完成同时到达：RunTask 已收尾，释放本 worker 仍持有的租约（审计 M5 残余分支）。
				// 任务正常结束后，"离开 running" 的唤醒检查也会取消 ctx；此时仍要清零出错计数（ADR-319）。
				if err == nil {
					bg, bcancel := context.WithTimeout(context.WithoutCancel(ctx), agentWorkerHeartbeatTimeout)
					if cerr := w.svc.clearTaskRunErrors(bg, taskID); cerr != nil {
						w.log().Warn("清零 Agent 任务出错计数失败", "taskId", taskID.String(), "err", cerr)
					}
					bcancel()
				}
				w.releaseLease(ctx, taskID, leaseUntil)
				return false, false
			}
			if err != nil && !errors.Is(err, context.Canceled) {
				w.log().Warn("Agent 任务执行失败", "taskId", taskID.String(), "err", err)
				bg, bcancel := context.WithTimeout(context.WithoutCancel(ctx), agentWorkerHeartbeatTimeout)
				defer bcancel()
				if _, rerr := w.svc.recordTaskRunError(bg, taskID, leaseUntil, err); rerr != nil {
					w.log().Warn("记录 Agent 任务执行出错失败", "taskId", taskID.String(), "err", rerr)
					w.releaseLease(ctx, taskID, leaseUntil)
				}
				return true, true
			}
			bg, bcancel := context.WithTimeout(context.WithoutCancel(ctx), agentWorkerHeartbeatTimeout)
			defer bcancel()
			if cerr := w.svc.clearTaskRunErrors(bg, taskID); cerr != nil {
				w.log().Warn("清零 Agent 任务出错计数失败", "taskId", taskID.String(), "err", cerr)
			}
			return true, false
		case <-ctx.Done():
			stop()
			// 优雅退出：释放本 worker 仍持有的租约，任务保持 running 等待恢复/重新领取（B2 复核会阻止副作用重放）。
			w.releaseLease(ctx, taskID, leaseUntil)
			return false, false
		case <-wake:
			woken = true
		case <-check.C:
			if !woken {
				continue
			}
			woken = false
			if leftRunning() {
				w.log().Info("Agent 任务已不在执行中，停止在途执行", "taskId", taskID.String())
				stop()
				w.clearRunErrorsAfterLeave(ctx, taskID)
				return true, false
			}
		case <-hb.C:
			hctx, hcancel := context.WithTimeout(ctx, agentWorkerHeartbeatTimeout)
			cur, err := w.svc.HeartbeatTask(hctx, taskID, w.o.Lease)
			hcancel()
			if err == nil && cur != nil && cur.LeaseUntil != nil {
				leaseUntil = *cur.LeaseUntil
			}
			if err != nil {
				if ctx.Err() != nil {
					stop()
					w.releaseLease(ctx, taskID, leaseUntil)
					return false, false
				}
				// 心跳失败：若任务已离开 running（完成/取消/阻塞）属正常收尾；否则租约丢失/被抢占 → 取消在途执行
				// （不写 failed/blocked，留待恢复/重新领取）。两种情况都先取消再等待，避免取消后模型调用继续产生费用。
				var ce *contract.Error
				if errors.As(err, &ce) && ce.Code == contract.CodeConflict {
					if leftRunning() {
						stop()
						return true, false
					}
					w.log().Info("Agent 任务租约已失效，停止在途执行", "taskId", taskID.String())
				} else {
					w.log().Warn("Agent 任务心跳失败，停止在途执行", "taskId", taskID.String(), "err", err)
				}
				stop()
				w.releaseLease(ctx, taskID, leaseUntil)
				return true, false
			}
		}
	}
}

// releaseLease 释放本 worker 仍持有的租约（CAS：仅当 state=running 且 lease_until 仍等于最后已知值）；
// 若任务已完成/被取消/已被他人重新领取（lease_until 已变化），更新 0 行，不会误清他人的租约。
func (w *AgentWorker) releaseLease(ctx context.Context, taskID uuid.UUID, leaseUntil time.Time) {
	if leaseUntil.IsZero() {
		return
	}
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	err := w.svc.platformWrite(bg, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET lease_until = NULL, heartbeat_at = NULL
WHERE id = $1 AND state = 'running' AND lease_until = $2`, taskID, leaseUntil)
		return err
	})
	if err != nil {
		w.log().Warn("释放 Agent 任务租约失败", "taskId", taskID.String(), "err", err)
	}
}

// clearRunErrorsAfterLeave：任务已正常离开 running（完成 / 阻塞 / 取消）时清零连续出错计数（ADR-319）。
// 任务结束的事件会先唤醒 worker 走这条路径，不经 RunTask 的正常返回分支，因此这里也要清零。
func (w *AgentWorker) clearRunErrorsAfterLeave(ctx context.Context, taskID uuid.UUID) {
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentWorkerHeartbeatTimeout)
	defer cancel()
	if err := w.svc.clearTaskRunErrors(bg, taskID); err != nil {
		w.log().Warn("清零 Agent 任务出错计数失败", "taskId", taskID.String(), "err", err)
	}
}

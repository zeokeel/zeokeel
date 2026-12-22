package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/run"
)

// Outcome 是处理器成功时的结果。
type Outcome struct {
	Result json.RawMessage // 写入 platform.job.result（≤ 1 MB）
	// Continue 非空时不完成任务，而是把当前任务行改回 queued 续推进（第 11.4.2 节）。
	Continue *Continuation
	// Done 表示处理器已在自己的事务中完成了任务（CompleteTx），worker 不再执行完成 UPDATE。
	Done bool
}

// Continuation 是续推进参数。
type Continuation struct {
	RunAt     time.Time
	NextSeq   int
	UniqueKey string
}

// HandlerFunc 处理一个任务。必须幂等（任务可能重复执行）。ctx 在租约丢失、任务被取消或 worker 退出时取消。
type HandlerFunc func(ctx context.Context, j *Job) (Outcome, error)

// Handler 是一种任务（kind）的处理器。
type Handler struct {
	Run HandlerFunc
	// Backoff 可选：覆盖通用退避。
	Backoff func(j *Job) time.Duration
	// OnFinalFailure 可选：任务最终失败（达到 max_attempts 或永久性错误）后调用。
	OnFinalFailure func(ctx context.Context, j *Job, err error)
}

type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// Permanent 标记永久性错误：任务直接置为 failed，不再重试。
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err: err}
}

// IsPermanent 报告 err 是否为永久性错误。
func IsPermanent(err error) bool {
	var p *permanentError
	return errors.As(err, &p)
}

// Config 是 worker 配置。
type Config struct {
	Instance    uuid.UUID      // 实例 ID（locked_by）
	Concurrency map[string]int // 队列 → 每实例并发数（第 11.1.2 节）；未列出的队列不处理
	Poll        time.Duration  // 轮询间隔，默认 1 秒
	RenewEvery  time.Duration  // 续约间隔，默认 20 秒
	ReapEvery   time.Duration  // 租约过期清理间隔，默认 30 秒；< 0 表示不运行
	// Backoff 可选：覆盖通用退避（测试用）。
	Backoff func(j *Job) time.Duration
	// OnFinalFailure 可选：任何任务最终失败后调用（用户任务通知 created_by，系统任务通知平台管理员）。
	OnFinalFailure func(ctx context.Context, j *Job, err error)
	Logger         *slog.Logger
}

// DefaultConcurrency 是第 11.1.2 节的默认并发数。
func DefaultConcurrency() map[string]int {
	return map[string]int{QueueDefault: 8, QueueOutbox: 8, QueueWebhook: 4, QueueWorkflow: 8, QueueBackfill: 1, QueueImport: 2, QueueMaintenance: 1}
}

// Worker 领取并处理任务。
type Worker struct {
	db       *DB
	cfg      Config
	mu       sync.RWMutex
	handlers map[string]Handler
	wake     map[string]chan struct{}
}

// NewWorker 创建 worker。
func NewWorker(db *DB, cfg Config) *Worker {
	if cfg.Poll <= 0 {
		cfg.Poll = time.Second
	}
	if cfg.RenewEvery <= 0 {
		cfg.RenewEvery = RenewEvery
	}
	if cfg.ReapEvery == 0 {
		cfg.ReapEvery = 30 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Instance == uuid.Nil {
		cfg.Instance = uuid.New()
	}
	w := &Worker{db: db, cfg: cfg, handlers: map[string]Handler{}, wake: map[string]chan struct{}{}}
	for q := range cfg.Concurrency {
		w.wake[q] = make(chan struct{}, 1)
	}
	return w
}

// Handle 登记 kind 的处理器（在 Run 之前调用）。
func (w *Worker) Handle(kind string, h Handler) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.handlers[kind] = h
}

// Wake 唤醒队列（收到 NOTIFY zeokeel_jobs '<queue>' 时调用）。非阻塞。
func (w *Worker) Wake(queue string) {
	if ch, ok := w.wake[queue]; ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Run 运行全部队列循环直到 ctx 取消；退出前等待进行中的任务结束并归还未完成的任务。
func (w *Worker) Run(ctx context.Context) error {
	g, gctx := run.WithContext(ctx)
	queues := make([]string, 0, len(w.cfg.Concurrency))
	for q := range w.cfg.Concurrency {
		queues = append(queues, q)
	}
	sort.Strings(queues)
	for _, q := range queues {
		n := w.cfg.Concurrency[q]
		if n <= 0 {
			continue
		}
		g.Go("queue:"+q, func(ctx context.Context) error { return w.loop(ctx, q, n) })
	}
	if w.cfg.ReapEvery > 0 {
		g.Go("queue:reaper", func(ctx context.Context) error { return w.reapLoop(ctx) })
	}
	<-gctx.Done()
	return g.Wait()
}

func (w *Worker) loop(ctx context.Context, q string, n int) error {
	sem := make(chan struct{}, n)
	var wg sync.WaitGroup
	defer wg.Wait()
	ticker := time.NewTicker(w.cfg.Poll)
	defer ticker.Stop()
	for {
		free := n - len(sem)
		if free > 0 {
			jobs, err := w.db.Claim(ctx, q, w.cfg.Instance, free)
			if err != nil && ctx.Err() == nil {
				w.cfg.Logger.Error("领取任务失败", "queue", q, "err", err)
			}
			for _, j := range jobs {
				sem <- struct{}{}
				wg.Add(1)
				run.Go(ctx, "job:"+j.Kind, func(ctx context.Context) error {
					defer func() { <-sem; wg.Done(); w.Wake(q) }()
					w.process(ctx, j)
					return nil
				}, w.logErr)
			}
			if len(jobs) == free {
				continue // 可能还有更多到期任务
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-w.wake[q]:
		}
	}
}

func (w *Worker) logErr(name string, err error) {
	w.cfg.Logger.Error("worker goroutine 出错", "name", name, "err", err)
}

func (w *Worker) handler(kind string) (Handler, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	h, ok := w.handlers[kind]
	return h, ok
}

// RunOne 处理一个已由本实例领取（locked_by = Config.Instance）的任务，与 worker 循环中的处理相同。
func (w *Worker) RunOne(ctx context.Context, j *Job) { w.process(ctx, j) }

// process 执行一个已领取的任务：续约、调用处理器、按结果完成 / 失败 / 续推进。
func (w *Worker) process(ctx context.Context, j *Job) {
	bg := context.WithoutCancel(ctx)
	inst := w.cfg.Instance
	h, ok := w.handler(j.Kind)
	if !ok {
		err := fmt.Errorf("未知的任务类型 %s", j.Kind)
		if _, e := w.db.FailNow(bg, j.ID, inst, err.Error()); e != nil {
			w.cfg.Logger.Error("标记任务失败", "job", j.ID, "err", e)
		}
		w.finalFailure(bg, h, j, err)
		return
	}
	jctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var lost bool
	var lostMu sync.Mutex
	renewDone := make(chan struct{})
	stopRenew := make(chan struct{})
	run.Go(jctx, "job-renew", func(_ context.Context) error {
		defer close(renewDone)
		t := time.NewTicker(w.cfg.RenewEvery)
		defer t.Stop()
		lastOK := time.Now()
		for {
			select {
			case <-stopRenew:
				return nil
			case <-jctx.Done():
				return nil
			case <-t.C:
				ok, err := w.db.Renew(bg, j.ID, inst)
				if err != nil {
					w.cfg.Logger.Warn("续约失败", "job", j.ID, "err", err)
					if !leaseLikelyExpired(lastOK, time.Now(), w.cfg.RenewEvery) {
						continue
					}
					ok = false // 续约一直失败：下一次续约前租约就会过期，按失去租约停止（ADR-507）
				}
				if ok {
					lastOK = time.Now()
				}
				if !ok {
					lostMu.Lock()
					lost = true
					lostMu.Unlock()
					cancel()
					return nil
				}
			}
		}
	}, w.logErr)

	out, err := safeRun(jctx, h.Run, j)
	close(stopRenew)
	<-renewDone
	lostMu.Lock()
	isLost := lost
	lostMu.Unlock()
	switch {
	case isLost:
		return // 租约已丢失或任务已取消：丢弃结果
	case ctx.Err() != nil && err != nil:
		// worker 退出：归还任务
		if ok, final, e := w.db.Release(bg, j.ID, inst); e != nil {
			w.cfg.Logger.Error("归还任务失败", "job", j.ID, "err", e)
		} else if ok && final {
			w.finalFailure(bg, h, j, fmt.Errorf("多次在实例退出时仍未完成: %w", err))
		}
		return
	}
	if err == nil {
		var e error
		switch {
		case out.Continue != nil:
			uk := out.Continue.UniqueKey
			if j.Env.IsTest() && uk != "" && !strings.HasPrefix(uk, TestUniquePrefix) {
				uk = TestUniquePrefix + uk // 测试环境任务的去重键带 "test:" 前缀（第 4.5.7 节）
			}
			_, e = w.db.Continue(bg, j.ID, inst, out.Continue.RunAt, out.Continue.NextSeq, uk)
		case !out.Done:
			_, e = w.db.Complete(bg, j.ID, inst, out.Result)
		}
		if e != nil {
			w.cfg.Logger.Error("完成任务失败", "job", j.ID, "err", e)
		}
		return
	}
	if IsPermanent(err) {
		if ok, e := w.db.FailNow(bg, j.ID, inst, err.Error()); e != nil {
			w.cfg.Logger.Error("标记任务失败", "job", j.ID, "err", e)
		} else if ok {
			w.finalFailure(bg, h, j, err)
		}
		return
	}
	backoff := w.backoff(h, j)
	ok, final, e := w.db.Fail(bg, j.ID, inst, err.Error(), backoff)
	if e != nil {
		w.cfg.Logger.Error("标记任务失败", "job", j.ID, "err", e)
		return
	}
	if ok && final {
		w.finalFailure(bg, h, j, err)
	}
}

func (w *Worker) backoff(h Handler, j *Job) time.Duration {
	switch {
	case h.Backoff != nil:
		return h.Backoff(j)
	case w.cfg.Backoff != nil:
		return w.cfg.Backoff(j)
	}
	return RandomBackoff(j.Attempts, j.Queue)
}

func (w *Worker) finalFailure(ctx context.Context, h Handler, j *Job, err error) {
	if h.OnFinalFailure != nil {
		h.OnFinalFailure(ctx, j, err)
	}
	if w.cfg.OnFinalFailure != nil {
		w.cfg.OnFinalFailure(ctx, j, err)
	}
}

func safeRun(ctx context.Context, fn HandlerFunc, j *Job) (out Outcome, err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("任务处理器 panic: %v\n%s", v, debug.Stack())
		}
	}()
	return fn(ctx, j)
}

func (w *Worker) reapLoop(ctx context.Context) error {
	t := time.NewTicker(w.cfg.ReapEvery)
	defer t.Stop()
	for {
		w.reapOnce(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (w *Worker) reapOnce(ctx context.Context) {
	reaped, err := w.db.ReapExpiredJobs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			w.cfg.Logger.Error("清理租约过期任务失败", "err", err)
		}
		return
	}
	for _, r := range reaped {
		if !r.Failed {
			continue
		}
		j, err := w.db.Get(ctx, r.ID)
		if err != nil {
			continue
		}
		h, _ := w.handler(j.Kind)
		w.finalFailure(ctx, h, j, errors.New(j.LastError))
	}
}

// leaseLikelyExpired 报告续约一直失败时，到下一次续约前租约是否会过期（ADR-507）：过期后任务会被回收、由别的实例
// 重跑，本实例的处理器必须先停下，避免同一任务同时执行两遍。
func leaseLikelyExpired(lastOK, now time.Time, renewEvery time.Duration) bool {
	return now.Sub(lastOK)+renewEvery >= Lease
}

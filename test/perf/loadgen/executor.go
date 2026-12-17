package main

import (
	"context"
	"math"
	"sync"
	"time"

	irun "github.com/zeokeel/zeokeel/internal/run"
)

// vuState 是一个虚拟用户（VU）在迭代之间保留的状态，对应 k6 脚本中的模块级变量（sid、mine、iters…）。
// 同一时刻只有一个迭代使用它。
type vuState struct {
	ID        int // 从 1 开始（k6 的 __VU）
	Iter      int // 已完成的迭代数
	SID       string
	UserIndex int
	Mine      []ownRecord
}

// ownRecord 是本 VU 新建的记录（write 场景修改它们）。
type ownRecord struct {
	Prefix     string
	ID         string
	RowVersion float64
}

type iterFunc func(ctx context.Context, vu *vuState)

// gracefulStop 是场景结束后等待进行中迭代完成的上限（k6 默认 30 秒）。
const gracefulStop = 30 * time.Second

func goNamed(ctx context.Context, name string, f func()) {
	irun.Go(ctx, name, func(context.Context) error { f(); return nil }, nil)
}

// arrivalOpts 对应 k6 constant-arrival-rate 执行器。
type arrivalOpts struct {
	Rate     float64 // 次/秒
	Duration time.Duration
	PreVUs   int
	MaxVUs   int
	// Setup 非空时在计时开始前对每个预分配的 VU 执行一次（8 个并发），例如预先登录。
	Setup iterFunc
}

// setupVUs 以 8 个并发对 vus 执行 setup。
func setupVUs(ctx context.Context, vus []*vuState, setup iterFunc) {
	jobs := make(chan *vuState)
	var wg sync.WaitGroup
	for range min(8, len(vus)) {
		wg.Add(1)
		goNamed(ctx, "loadgen-setup", func() {
			defer wg.Done()
			for vu := range jobs {
				setup(ctx, vu)
			}
		})
	}
	for _, vu := range vus {
		jobs <- vu
	}
	close(jobs)
	wg.Wait()
}

// constantArrivalRate 是开放模型：按固定间隔发起迭代，不等待上一迭代结束；空闲 VU 不足时新建（不超过 MaxVUs），
// 仍不足则丢弃该次迭代并计入 dropped_iterations（与 k6 相同，丢弃说明被测系统跟不上目标吞吐）。
func constantArrivalRate(ctx context.Context, reg *registry, o arrivalOpts, fn iterFunc) error {
	if o.Rate <= 0 || o.Duration <= 0 {
		return nil
	}
	o.MaxVUs = max(o.MaxVUs, o.PreVUs, 1)
	idle := make(chan *vuState, o.MaxVUs)
	created := 0
	var pre []*vuState
	for created < min(o.PreVUs, o.MaxVUs) {
		created++
		pre = append(pre, &vuState{ID: created})
	}
	if o.Setup != nil {
		setupVUs(ctx, pre, o.Setup)
	}
	for _, vu := range pre {
		idle <- vu
	}
	reg.noteVUs(created)
	reg.markStart()
	hard, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	interval := time.Duration(float64(time.Second) / o.Rate)
	total := int64(math.Round(o.Rate * o.Duration.Seconds()))
	start := time.Now()
	var dropped int64
	for i := int64(0); i < total; i++ {
		if d := time.Until(start.Add(time.Duration(i) * interval)); d > 0 {
			t := time.NewTimer(d)
			select {
			case <-ctx.Done():
				t.Stop()
				i = total
				continue
			case <-t.C:
			}
		}
		var vu *vuState
		select {
		case vu = <-idle:
		default:
			if created < o.MaxVUs {
				created++
				vu = &vuState{ID: created}
				reg.noteVUs(created)
			}
		}
		if vu == nil {
			dropped++
			continue
		}
		wg.Add(1)
		goNamed(hard, "loadgen-iter", func() {
			defer wg.Done()
			fn(hard, vu)
			vu.Iter++
			reg.iteration()
			idle <- vu
		})
	}
	reg.dropped(dropped)
	waitGraceful(&wg, cancel)
	return ctx.Err()
}

// waitGraceful 等待进行中的迭代，超过 gracefulStop 后取消其上下文。
func waitGraceful(wg *sync.WaitGroup, cancel context.CancelFunc) {
	done := make(chan struct{})
	goNamed(context.Background(), "loadgen-wait", func() { wg.Wait(); close(done) })
	select {
	case <-done:
	case <-time.After(gracefulStop):
		cancel()
		<-done
	}
}

// rampOpts 对应 k6 ramping-vus 执行器（0 → Target 线性增加，保持 Hold）。
type rampOpts struct {
	Target int
	Ramp   time.Duration
	Hold   time.Duration
}

// rampingVUs 是闭合模型：每个 VU 循环执行迭代（迭代内部自带思考时间）。增加阶段按时间线性启动 VU；
// 到达结束时间后不再开始新迭代，进行中的迭代最多等待 gracefulStop。
func rampingVUs(ctx context.Context, reg *registry, o rampOpts, fn iterFunc) error {
	if o.Target <= 0 {
		return nil
	}
	hard, cancel := context.WithCancel(ctx)
	defer cancel()
	start := time.Now()
	end := start.Add(o.Ramp + o.Hold)
	var wg sync.WaitGroup
	for i := 1; i <= o.Target; i++ {
		at := start
		if o.Target > 1 {
			at = start.Add(time.Duration(float64(o.Ramp) * float64(i-1) / float64(o.Target-1)))
		}
		if !sleepUntil(ctx, at) {
			break
		}
		reg.noteVUs(i)
		vu := &vuState{ID: i}
		wg.Add(1)
		goNamed(hard, "loadgen-vu", func() {
			defer wg.Done()
			for time.Now().Before(end) && hard.Err() == nil {
				fn(hard, vu)
				vu.Iter++
				reg.iteration()
			}
		})
	}
	sleepUntil(ctx, end)
	waitGraceful(&wg, cancel)
	return ctx.Err()
}

// once 执行一次迭代（k6 shared-iterations，1 个 VU、1 次迭代）。
func once(ctx context.Context, reg *registry, fn iterFunc) error {
	reg.noteVUs(1)
	fn(ctx, &vuState{ID: 1})
	reg.iteration()
	return ctx.Err()
}

func sleepUntil(ctx context.Context, t time.Time) bool {
	return sleepCtx(ctx, time.Until(t))
}

// sleepCtx 睡眠 d，上下文取消时提前返回 false。
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

package registry

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

// CallLogSink 批量写入 platform.call_log（由 store 实现）。
type CallLogSink interface {
	WriteCallLogs(ctx context.Context, entries []CallLogEntry) error
}

// AsyncCallLogOptions 配置异步调用日志。默认每 1 秒或 500 条写一批（规格第 10.8 节），缓冲 10000 条。
type AsyncCallLogOptions struct {
	BatchSize int
	Interval  time.Duration
	Buffer    int
	OnError   func(error)
}

// AsyncCallLog 是非阻塞的调用日志写入器：LogCall 只入队，Run 在后台批量写出。缓冲满时丢弃并计数。
// Run 须由 cmd/zeokeel 通过 internal/run 启动。
type AsyncCallLog struct {
	sink    CallLogSink
	opts    AsyncCallLogOptions
	ch      chan CallLogEntry
	dropped atomic.Int64
}

var _ CallLogger = (*AsyncCallLog)(nil)

// NewAsyncCallLog 创建异步调用日志。
func NewAsyncCallLog(sink CallLogSink, opts AsyncCallLogOptions) *AsyncCallLog {
	if opts.BatchSize <= 0 {
		opts.BatchSize = 500
	}
	if opts.Interval <= 0 {
		opts.Interval = time.Second
	}
	if opts.Buffer <= 0 {
		opts.Buffer = 10000
	}
	if opts.OnError == nil {
		opts.OnError = func(err error) { slog.Default().Error("写入调用日志失败", "error", err) }
	}
	return &AsyncCallLog{sink: sink, opts: opts, ch: make(chan CallLogEntry, opts.Buffer)}
}

// LogCall 入队一条日志；不阻塞。
func (a *AsyncCallLog) LogCall(e CallLogEntry) {
	select {
	case a.ch <- e:
	default:
		a.dropped.Add(1)
	}
}

// Dropped 返回因缓冲满而丢弃的条数。
func (a *AsyncCallLog) Dropped() int64 { return a.dropped.Load() }

// Run 批量写出日志，直到 ctx 取消；取消时写出已入队的剩余日志后返回 nil。
func (a *AsyncCallLog) Run(ctx context.Context) error {
	ticker := time.NewTicker(a.opts.Interval)
	defer ticker.Stop()
	batch := make([]CallLogEntry, 0, a.opts.BatchSize)
	flush := func(ctx context.Context) {
		if len(batch) == 0 {
			return
		}
		if err := a.sink.WriteCallLogs(ctx, batch); err != nil {
			a.opts.OnError(err)
		}
		batch = batch[:0]
	}
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			for {
				select {
				case e := <-a.ch:
					batch = append(batch, e)
					if len(batch) >= a.opts.BatchSize {
						flush(fctx)
					}
				default:
					flush(fctx)
					return nil
				}
			}
		case e := <-a.ch:
			batch = append(batch, e)
			if len(batch) >= a.opts.BatchSize {
				flush(ctx)
			}
		case <-ticker.C:
			flush(ctx)
		}
	}
}

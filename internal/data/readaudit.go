package data

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 读审计批量写入的默认值（第 10.8 节：每 1 秒或 500 条）。
const (
	DefaultReadAuditQueue    = 10000
	DefaultReadAuditBatch    = 500
	DefaultReadAuditInterval = time.Second
)

// Counter 是只增计数器（*obs 的 Counter 满足），用于 zeokeel_audit_dropped_total（第 15.7 节）。
type Counter interface{ Inc() }

// BatchAuditorOptions 是 BatchAuditor 的参数。
type BatchAuditorOptions struct {
	DB        store.Beginner // runtime 连接池（以 zeokeel_app_<key>_rw 写入）
	QueueSize int            // 内存队列容量，默认 10000；满时丢弃
	BatchSize int            // 达到该条数立即刷写，默认 500
	Interval  time.Duration  // 定时刷写间隔，默认 1 秒
	Dropped   Counter        // 可选：队列满、已关闭或写入失败而丢弃的条数
	Logger    *slog.Logger
	NewID     func() uuid.UUID
}

// BatchAuditor 是 ReadAuditor 的实现：内存有界队列 + 定时 / 定量刷写；每批按应用分组，每个应用一个 rw 事务，
// 逐条 store.AppendAudit（接入应用审计哈希链，第 10.8.1 节）。进程崩溃时可能丢失最近一个间隔内的读审计（第 10.8 节）。
type BatchAuditor struct {
	o       BatchAuditorOptions
	mu      sync.RWMutex // 保护 closed 与 ch 的关闭
	closed  bool
	ch      chan ReadAudit
	started bool
	done    chan struct{}
	dropped atomic.Int64
	failed  atomic.Int64
}

// NewBatchAuditor 创建写入器；调用 Start 后才写库。
func NewBatchAuditor(o BatchAuditorOptions) (*BatchAuditor, error) {
	if o.DB == nil {
		return nil, errors.New("读审计: DB 必填")
	}
	if o.QueueSize <= 0 {
		o.QueueSize = DefaultReadAuditQueue
	}
	if o.BatchSize <= 0 {
		o.BatchSize = DefaultReadAuditBatch
	}
	if o.Interval <= 0 {
		o.Interval = DefaultReadAuditInterval
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.NewID == nil {
		o.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	return &BatchAuditor{o: o, ch: make(chan ReadAudit, o.QueueSize), done: make(chan struct{})}, nil
}

func (b *BatchAuditor) drop(n int64) {
	b.dropped.Add(n)
	if b.o.Dropped != nil {
		for i := int64(0); i < n; i++ {
			b.o.Dropped.Inc()
		}
	}
}

// Record 把一条读审计放入队列，不阻塞；队列已满或已关闭时丢弃并计数。
func (b *BatchAuditor) Record(a ReadAudit) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		b.drop(1)
		return
	}
	select {
	case b.ch <- a:
	default:
		b.drop(1)
	}
}

// Dropped 返回累计丢弃的条数（含写入失败的条数）。
func (b *BatchAuditor) Dropped() int64 { return b.dropped.Load() }

// Failed 返回因写入失败而丢弃的条数（也计入 Dropped 指标，但不计入 Dropped()）。
func (b *BatchAuditor) Failed() int64 { return b.failed.Load() }

// Start 用 internal/run 启动刷写 goroutine。写库使用不随 ctx 取消的上下文，保证 Close 时能刷完。
func (b *BatchAuditor) Start(ctx context.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.started || b.closed {
		return
	}
	b.started = true
	wctx := context.WithoutCancel(ctx)
	run.Go(ctx, "read-audit", func(context.Context) error {
		defer close(b.done)
		b.loop(wctx)
		return nil
	}, func(name string, err error) { b.o.Logger.Error("读审计写入器异常退出", "error", err) })
}

func (b *BatchAuditor) loop(ctx context.Context) {
	t := time.NewTicker(b.o.Interval)
	defer t.Stop()
	var buf []ReadAudit
	for {
		select {
		case a, ok := <-b.ch:
			if !ok {
				b.flush(ctx, buf)
				return
			}
			buf = append(buf, a)
			if len(buf) >= b.o.BatchSize {
				b.flush(ctx, buf)
				buf = nil
			}
		case <-t.C:
			if len(buf) > 0 {
				b.flush(ctx, buf)
				buf = nil
			}
		}
	}
}

// Close 停止接收、刷完队列中的记录并等待刷写 goroutine 结束（ctx 到期时返回其错误）。未 Start 时队列中的记录计为丢弃。
func (b *BatchAuditor) Close(ctx context.Context) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	close(b.ch)
	started := b.started
	b.mu.Unlock()
	if !started {
		b.drop(int64(len(b.ch)))
		return nil
	}
	select {
	case <-b.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("等待读审计刷写: %w", ctx.Err())
	}
}

// flush 按应用分组写入；某个应用写入失败只影响该应用的这批记录（记日志并计数）。
func (b *BatchAuditor) flush(ctx context.Context, buf []ReadAudit) {
	byApp := map[string][]ReadAudit{}
	var order []string
	for _, a := range buf {
		if _, ok := byApp[a.App]; !ok {
			order = append(order, a.App)
		}
		byApp[a.App] = append(byApp[a.App], a)
	}
	for _, app := range order {
		items := byApp[app]
		if err := b.write(ctx, app, items); err != nil {
			b.failed.Add(int64(len(items)))
			if b.o.Dropped != nil {
				for range items {
					b.o.Dropped.Inc()
				}
			}
			b.o.Logger.Error("写读审计失败", "app", app, "count", len(items), "error", err)
		}
	}
}

func (b *BatchAuditor) write(ctx context.Context, app string, items []ReadAudit) error {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	chain, err := store.AppAuditChain(app)
	if err != nil {
		return err
	}
	return store.InTx(ctx, b.o.DB, store.TxOptions{Role: n.RWRole, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		for _, a := range items {
			uid, client, ch := a.UserID, a.ClientID, string(a.Channel)
			e := store.AuditEntry{ID: b.o.NewID(), At: a.At, UserID: &uid, ClientID: &client, Channel: &ch,
				CapabilityID: a.CapabilityID, Outcome: "ok", RecordIDs: a.RecordIDs, FieldReads: a.FieldReads}
			if a.ObjectID != "" {
				obj := a.ObjectID
				e.ObjectID = &obj
			}
			if a.TraceID != "" {
				tr := a.TraceID
				e.TraceID = &tr
			}
			if _, err := store.AppendAudit(ctx, tx, chain, e); err != nil {
				return err
			}
		}
		return nil
	})
}

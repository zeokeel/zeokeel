//go:build chaos

package chaos

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	irun "github.com/zeokeel/zeokeel/internal/run"
)

const batchSize = 5

// writeLoad 以若干并发写入者持续写入客户记录：每个事务插入 batchSize 行。提交成功的批次记为 acked；
// 出错的批次（含提交结果未知：连接在 COMMIT 途中断开）记为 uncertain。
type writeLoad struct {
	a       *chaosApp
	mu      sync.Mutex
	acked   [][]uuid.UUID
	ackedAt []time.Time
	unsure  [][]uuid.UUID
	errs    int
	lastErr error
	stop    context.CancelFunc
	wg      sync.WaitGroup
	timeout time.Duration
}

func startWriteLoad(a *chaosApp, workers int, timeout time.Duration) *writeLoad {
	ctx, cancel := context.WithCancel(context.Background())
	w := &writeLoad{a: a, stop: cancel, timeout: timeout}
	for i := 0; i < workers; i++ {
		w.wg.Add(1)
		irun.Go(ctx, "chaos-writer", func(ctx context.Context) error {
			defer w.wg.Done()
			for ctx.Err() == nil {
				w.writeBatch(ctx)
			}
			return nil
		}, nil)
	}
	return w
}

func (w *writeLoad) writeBatch(parent context.Context) {
	ids := make([]uuid.UUID, batchSize)
	for i := range ids {
		ids[i] = uuid.Must(uuid.NewV7())
	}
	ctx, cancel := context.WithTimeout(context.Background(), w.timeout) // 不随 stop 取消：停止时让进行中的事务自然结束
	defer cancel()
	err := w.a.rw(ctx, func(ctx context.Context, tx pgx.Tx) error {
		for _, id := range ids {
			if _, err := tx.Exec(ctx, `INSERT INTO `+w.a.names.Schema+`.customer (id, created_at, created_by, updated_at, updated_by, owner_id, name)
 VALUES ($1, now(), $2, now(), $2, $2, $3)`, id, w.a.actor, "w-"+id.String()); err != nil {
				return err
			}
		}
		return nil
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil {
		w.unsure = append(w.unsure, ids)
		w.errs++
		w.lastErr = err
		if parent.Err() == nil {
			time.Sleep(20 * time.Millisecond)
		}
		return
	}
	w.acked = append(w.acked, ids)
	w.ackedAt = append(w.ackedAt, time.Now())
}

// finish 停止写入并等待进行中的事务结束。
func (w *writeLoad) finish() {
	w.stop()
	w.wg.Wait()
}

// ackedAfter 返回 t 之后确认的批次数。
func (w *writeLoad) ackedAfter(t time.Time) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, at := range w.ackedAt {
		if at.After(t) {
			n++
		}
	}
	return n
}

// verify：已确认的写入全部存在（无丢失）；结果未知的批次要么全部存在要么全部不存在（事务原子性）；
// 表中由写入者产生的行数 = 确认的行 + 结果未知但已提交的行（无重复、无凭空出现的行）。
func (w *writeLoad) verify(t *testing.T) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	present := map[uuid.UUID]bool{}
	var total int
	retry(t, 60*time.Second, func() error {
		return w.a.owner(func(ctx context.Context, tx pgx.Tx) error {
			clear(present)
			rows, err := tx.Query(ctx, `SELECT id FROM `+w.a.names.Schema+`.customer WHERE name LIKE 'w-%'`)
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			if err != nil {
				return err
			}
			for _, id := range ids {
				present[id] = true
			}
			total = len(ids)
			return nil
		})
	})
	if len(w.acked) == 0 {
		t.Fatalf("没有任何写入成功：%v", w.lastErr)
	}
	want := 0
	for _, b := range w.acked {
		for _, id := range b {
			if !present[id] {
				t.Fatalf("已确认提交的记录 %s 丢失", id)
			}
		}
		want += len(b)
	}
	committedUnsure := 0
	for _, b := range w.unsure {
		n := 0
		for _, id := range b {
			if present[id] {
				n++
			}
		}
		if n != 0 && n != len(b) {
			t.Fatalf("结果未知的批次部分提交：%d/%d", n, len(b))
		}
		if n == len(b) {
			committedUnsure++
		}
		want += n
	}
	if total != want {
		t.Fatalf("写入者产生的行数 = %d，期望 %d", total, want)
	}
	t.Logf("确认 %d 批，失败 %d 批（其中 %d 批实际已提交），最后一个错误：%v", len(w.acked), len(w.unsure), committedUnsure, w.lastErr)
}

package queue

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/run"
)

func startWorker(t *testing.T, w *Worker) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	run.Go(ctx, "test-worker", func(ctx context.Context) error {
		defer close(done)
		return w.Run(ctx)
	}, func(_ string, err error) { t.Errorf("worker: %v", err) })
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("worker 未退出")
		}
	}
}

func waitStatus(t *testing.T, db *DB, id uuid.UUID, status string) *Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		j, err := db.Get(context.Background(), id)
		if err == nil && j.Status == status {
			return j
		}
		time.Sleep(20 * time.Millisecond)
	}
	j, _ := db.Get(context.Background(), id)
	t.Fatalf("任务 %s 未进入 %s：%+v", id, status, j)
	return nil
}

func TestWorkerProcessesAndCompletes(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{q: 2}, Poll: 50 * time.Millisecond})
	w.Handle("echo", Handler{Run: func(ctx context.Context, j *Job) (Outcome, error) {
		return Outcome{Result: j.Payload}, nil
	}})
	stop := startWorker(t, w)
	defer stop()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "echo", Payload: json.RawMessage(`{"x":1}`)})
	w.Wake(q)
	j := waitStatus(t, db, id, StatusSucceeded)
	if string(j.Result) != `{"x": 1}` {
		t.Fatalf("result %s", j.Result)
	}
}

func TestWorkerRetryWithBackoff(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	var calls atomic.Int32
	var finalErr atomic.Value
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{q: 1}, Poll: 30 * time.Millisecond,
		Backoff:        func(*Job) time.Duration { return 0 },
		OnFinalFailure: func(_ context.Context, j *Job, err error) { finalErr.Store(err.Error()) }})
	w.Handle("flaky", Handler{Run: func(ctx context.Context, j *Job) (Outcome, error) {
		calls.Add(1)
		return Outcome{}, errors.New("暂时失败")
	}})
	stop := startWorker(t, w)
	defer stop()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "flaky", MaxAttempts: 3})
	j := waitStatus(t, db, id, StatusFailed)
	if calls.Load() != 3 || j.Attempts != 3 || j.LastError != "暂时失败" {
		t.Fatalf("calls=%d job=%+v", calls.Load(), j)
	}
	deadline := time.Now().Add(2 * time.Second)
	for finalErr.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if finalErr.Load() != "暂时失败" {
		t.Fatalf("OnFinalFailure 未调用: %v", finalErr.Load())
	}
}

func TestWorkerDefaultBackoffDelaysRetry(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{q: 1}, Poll: 30 * time.Millisecond})
	w.Handle("flaky", Handler{Run: func(ctx context.Context, j *Job) (Outcome, error) { return Outcome{}, errors.New("x") }})
	stop := startWorker(t, w)
	defer stop()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "flaky"})
	time.Sleep(500 * time.Millisecond)
	j, _ := db.Get(context.Background(), id)
	if j.Status != StatusQueued || j.Attempts != 1 || time.Until(j.RunAt) < time.Second {
		t.Fatalf("应按退避推迟重试: %+v", j)
	}
}

func TestWorkerPermanentError(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{q: 1}, Poll: 30 * time.Millisecond})
	w.Handle("bad", Handler{Run: func(ctx context.Context, j *Job) (Outcome, error) {
		return Outcome{}, Permanent(errors.New("参数错误"))
	}})
	stop := startWorker(t, w)
	defer stop()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "bad"})
	j := waitStatus(t, db, id, StatusFailed)
	if j.Attempts != 1 || j.LastError != "参数错误" {
		t.Fatalf("job %+v", j)
	}
}

func TestWorkerUnknownKindFails(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{q: 1}, Poll: 30 * time.Millisecond})
	stop := startWorker(t, w)
	defer stop()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "nope"})
	waitStatus(t, db, id, StatusFailed)
}

func TestWorkerPanicIsRetried(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	var n atomic.Int32
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{q: 1}, Poll: 30 * time.Millisecond,
		Backoff: func(*Job) time.Duration { return 0 }})
	w.Handle("p", Handler{Run: func(ctx context.Context, j *Job) (Outcome, error) {
		if n.Add(1) == 1 {
			panic("boom")
		}
		return Outcome{}, nil
	}})
	stop := startWorker(t, w)
	defer stop()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "p"})
	j := waitStatus(t, db, id, StatusSucceeded)
	if j.Attempts != 2 {
		t.Fatalf("attempts %d", j.Attempts)
	}
}

func TestWorkerContinueRequeues(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	var seqs []int
	var mu sync.Mutex
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{q: 1}, Poll: 30 * time.Millisecond})
	w.Handle("step", Handler{Run: func(ctx context.Context, j *Job) (Outcome, error) {
		var p struct{ Seq int }
		json.Unmarshal(j.Payload, &p)
		mu.Lock()
		seqs = append(seqs, p.Seq)
		mu.Unlock()
		if p.Seq < 3 {
			return Outcome{Continue: &Continuation{RunAt: time.Now(), NextSeq: p.Seq + 1, UniqueKey: "i:" + q}}, nil
		}
		return Outcome{}, nil
	}})
	stop := startWorker(t, w)
	defer stop()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "step", Payload: json.RawMessage(`{"seq":1}`), UniqueKey: "i:" + q + ":1"})
	waitStatus(t, db, id, StatusSucceeded)
	mu.Lock()
	defer mu.Unlock()
	if len(seqs) != 3 || seqs[2] != 3 {
		t.Fatalf("seqs %v", seqs)
	}
}

func TestWorkerConcurrencyLimit(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	var cur, peak atomic.Int32
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{q: 2}, Poll: 20 * time.Millisecond})
	w.Handle("slow", Handler{Run: func(ctx context.Context, j *Job) (Outcome, error) {
		c := cur.Add(1)
		for {
			p := peak.Load()
			if c <= p || peak.CompareAndSwap(p, c) {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
		cur.Add(-1)
		return Outcome{}, nil
	}})
	var ids []uuid.UUID
	for i := 0; i < 6; i++ {
		ids = append(ids, mustEnqueue(t, db, NewJob{Queue: q, Kind: "slow"}))
	}
	stop := startWorker(t, w)
	defer stop()
	for _, id := range ids {
		waitStatus(t, db, id, StatusSucceeded)
	}
	if peak.Load() != 2 {
		t.Fatalf("并发峰值 %d，期望 2", peak.Load())
	}
}

func TestWorkerLeaseLossStopsHandler(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	stopped := make(chan struct{})
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{q: 1}, Poll: 20 * time.Millisecond,
		RenewEvery: 50 * time.Millisecond})
	w.Handle("long", Handler{Run: func(ctx context.Context, j *Job) (Outcome, error) {
		<-ctx.Done()
		close(stopped)
		return Outcome{}, ctx.Err()
	}})
	stop := startWorker(t, w)
	defer stop()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "long"})
	waitStatus(t, db, id, StatusRunning)
	if ok, err := db.Cancel(context.Background(), id); !ok || err != nil {
		t.Fatal(ok, err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("取消后续约失败，处理器应被停止")
	}
	time.Sleep(100 * time.Millisecond)
	if j, _ := db.Get(context.Background(), id); j.Status != StatusCancelled {
		t.Fatalf("取消的任务不应被改写: %+v", j)
	}
}

func TestWorkerShutdownReleasesJob(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	started := make(chan struct{})
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{q: 1}, Poll: 20 * time.Millisecond})
	w.Handle("long", Handler{Run: func(ctx context.Context, j *Job) (Outcome, error) {
		close(started)
		<-ctx.Done()
		return Outcome{}, ctx.Err()
	}})
	stop := startWorker(t, w)
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "long"})
	<-started
	stop()
	j, _ := db.Get(context.Background(), id)
	if j.Status != StatusQueued || j.Attempts != 0 {
		t.Fatalf("退出时应归还任务: %+v", j)
	}
}

func TestWorkerReaperLoop(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", MaxAttempts: 1})
	db.Claim(context.Background(), q, uuid.New(), 1)
	db.InTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET locked_until = now() - interval '1 second' WHERE id = $1`, id)
		return err
	})
	var notified atomic.Bool
	w := NewWorker(db, Config{Instance: uuid.New(), Concurrency: map[string]int{}, Poll: 20 * time.Millisecond,
		ReapEvery: 30 * time.Millisecond,
		OnFinalFailure: func(_ context.Context, j *Job, err error) {
			if j.ID == id {
				notified.Store(true)
			}
		}})
	stop := startWorker(t, w)
	defer stop()
	waitStatus(t, db, id, StatusFailed)
	deadline := time.Now().Add(2 * time.Second)
	for !notified.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !notified.Load() {
		t.Fatal("租约过期且达上限的任务应触发失败通知")
	}
}

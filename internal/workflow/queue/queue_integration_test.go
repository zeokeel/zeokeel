package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

var qseq atomic.Int64

// testQueue 返回本测试独占的队列名（平台库在测试进程内共用）。
func testQueue() string { return fmt.Sprintf("tq%d_%d", time.Now().UnixNano()%1e6, qseq.Add(1)) }

func newDB(t *testing.T) *DB {
	t.Helper()
	env := storetest.New(t)
	return NewDB(env.Runtime)
}

func platformTx(t *testing.T, db *DB, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	if err := store.InTx(context.Background(), db.pool, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")}, fn); err != nil {
		t.Fatal(err)
	}
}

func mustEnqueue(t *testing.T, db *DB, j NewJob) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	platformTx(t, db, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, _, err = Enqueue(ctx, tx, j)
		return err
	})
	return id
}

func TestEnqueueAndGet(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", AppKey: "crm", Payload: json.RawMessage(`{"a":1}`), Priority: 3})
	j, err := db.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != StatusQueued || j.Queue != q || j.Kind != "k" || j.AppKey != "crm" || j.MaxAttempts != DefaultMaxAttempts || j.Priority != 3 {
		t.Fatalf("job = %+v", j)
	}
	if string(j.Payload) != `{"a": 1}` && string(j.Payload) != `{"a":1}` {
		t.Fatalf("payload %s", j.Payload)
	}
	if j.CreatedBy != uuid.MustParse(store.SystemUserID) {
		t.Fatalf("created_by 默认应为 system，得到 %v", j.CreatedBy)
	}
}

func TestEnqueueUniqueKeyDedup(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	key := "u:" + q
	var first, second bool
	platformTx(t, db, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if _, first, err = Enqueue(ctx, tx, NewJob{Queue: q, Kind: "k", UniqueKey: key}); err != nil {
			return err
		}
		_, second, err = Enqueue(ctx, tx, NewJob{Queue: q, Kind: "k", UniqueKey: key})
		return err
	})
	if !first || second {
		t.Fatalf("first=%v second=%v", first, second)
	}
	// 结束后同一 unique_key 可以再次入队（部分索引只约束 queued / running）
	ctx := context.Background()
	jobs, err := db.Claim(ctx, q, uuid.New(), 10)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("claim %v %v", jobs, err)
	}
	if ok, err := db.Complete(ctx, jobs[0].ID, *jobs[0].LockedBy, nil); err != nil || !ok {
		t.Fatalf("complete %v %v", ok, err)
	}
	var again bool
	platformTx(t, db, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		_, again, err = Enqueue(ctx, tx, NewJob{Queue: q, Kind: "k", UniqueKey: key})
		return err
	})
	if !again {
		t.Fatal("已结束的任务不应阻止同 unique_key 入队")
	}
}

func TestClaimOrderAndRunAt(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	low := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", Priority: 0})
	high := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", Priority: 5})
	mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", Priority: 9, RunAt: time.Now().Add(time.Hour)})
	inst := uuid.New()
	jobs, err := db.Claim(ctx, q, inst, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].ID != high || jobs[1].ID != low {
		t.Fatalf("claim 顺序错误: %+v", jobs)
	}
	for _, j := range jobs {
		if j.Status != StatusRunning || j.Attempts != 1 || j.LockedBy == nil || *j.LockedBy != inst || j.LockedUntil == nil {
			t.Fatalf("job = %+v", j)
		}
		if d := time.Until(*j.LockedUntil); d < 50*time.Second || d > 70*time.Second {
			t.Fatalf("租约应为 60 秒，得到 %v", d)
		}
	}
}

func TestConcurrentClaimNoDuplicates(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	const n = 60
	platformTx(t, db, func(ctx context.Context, tx pgx.Tx) error {
		for i := 0; i < n; i++ {
			if _, _, err := Enqueue(ctx, tx, NewJob{Queue: q, Kind: "k"}); err != nil {
				return err
			}
		}
		return nil
	})
	var mu sync.Mutex
	seen := map[uuid.UUID]int{}
	var wg sync.WaitGroup
	for w := 0; w < 6; w++ {
		inst := uuid.New()
		wg.Go(func() { // 模拟多个实例并发领取
			for {
				jobs, err := db.Claim(ctx, q, inst, 3)
				if err != nil {
					t.Error(err)
					return
				}
				if len(jobs) == 0 {
					return
				}
				mu.Lock()
				for _, j := range jobs {
					seen[j.ID]++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(seen) != n {
		t.Fatalf("领取了 %d 个不同任务，期望 %d", len(seen), n)
	}
	for id, c := range seen {
		if c != 1 {
			t.Fatalf("任务 %s 被领取 %d 次", id, c)
		}
	}
}

func TestRenewCompleteRequireLease(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	mustEnqueue(t, db, NewJob{Queue: q, Kind: "k"})
	inst := uuid.New()
	jobs, _ := db.Claim(ctx, q, inst, 1)
	j := jobs[0]
	if ok, err := db.Renew(ctx, j.ID, inst); err != nil || !ok {
		t.Fatalf("renew %v %v", ok, err)
	}
	if ok, _ := db.Renew(ctx, j.ID, uuid.New()); ok {
		t.Fatal("其他实例不能续约")
	}
	if ok, _ := db.Complete(ctx, j.ID, uuid.New(), nil); ok {
		t.Fatal("其他实例不能完成任务")
	}
	if ok, err := db.Complete(ctx, j.ID, inst, json.RawMessage(`{"n":2}`)); err != nil || !ok {
		t.Fatalf("complete %v %v", ok, err)
	}
	got, _ := db.Get(ctx, j.ID)
	if got.Status != StatusSucceeded || got.FinishedAt == nil || got.LockedBy != nil || string(got.Result) != `{"n": 2}` {
		t.Fatalf("job = %+v result=%s", got, got.Result)
	}
	if ok, _ := db.Renew(ctx, j.ID, inst); ok {
		t.Fatal("已完成的任务续约应影响 0 行")
	}
}

func TestFailRetryThenFailed(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", MaxAttempts: 2})
	inst := uuid.New()
	jobs, _ := db.Claim(ctx, q, inst, 1)
	ok, final, err := db.Fail(ctx, jobs[0].ID, inst, "boom", 0)
	if err != nil || !ok || final {
		t.Fatalf("fail %v %v %v", ok, final, err)
	}
	got, _ := db.Get(ctx, id)
	if got.Status != StatusQueued || got.LastError != "boom" || got.LockedBy != nil {
		t.Fatalf("job = %+v", got)
	}
	jobs, _ = db.Claim(ctx, q, inst, 1)
	if len(jobs) != 1 || jobs[0].Attempts != 2 {
		t.Fatalf("第二次领取 %+v", jobs)
	}
	ok, final, err = db.Fail(ctx, id, inst, "boom2", time.Minute)
	if err != nil || !ok || !final {
		t.Fatalf("fail %v %v %v", ok, final, err)
	}
	got, _ = db.Get(ctx, id)
	if got.Status != StatusFailed || got.FinishedAt == nil {
		t.Fatalf("job = %+v", got)
	}
}

func TestFailBackoffSetsRunAt(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k"})
	inst := uuid.New()
	db.Claim(ctx, q, inst, 1)
	if _, _, err := db.Fail(ctx, id, inst, "x", 30*time.Second); err != nil {
		t.Fatal(err)
	}
	got, _ := db.Get(ctx, id)
	if d := time.Until(got.RunAt); d < 20*time.Second || d > 40*time.Second {
		t.Fatalf("run_at 应约在 30 秒后，得到 %v", d)
	}
	if jobs, _ := db.Claim(ctx, q, inst, 1); len(jobs) != 0 {
		t.Fatal("退避期间不应被领取")
	}
}

func TestFailNowIsFinal(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k"})
	inst := uuid.New()
	db.Claim(ctx, q, inst, 1)
	if ok, err := db.FailNow(ctx, id, inst, "permanent"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	got, _ := db.Get(ctx, id)
	if got.Status != StatusFailed || got.LastError != "permanent" {
		t.Fatalf("job = %+v", got)
	}
}

func TestContinueRequeuesSameRow(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	inst := uuid.New()
	instanceID := uuid.New()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "workflow.step", Payload: json.RawMessage(`{"instance_id":"` + instanceID.String() + `","seq":1}`),
		UniqueKey: instanceID.String() + ":1"})
	db.Claim(ctx, q, inst, 1)
	at := time.Now().Add(-time.Second)
	if ok, err := db.Continue(ctx, id, inst, at, 4, instanceID.String()+":4"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	got, _ := db.Get(ctx, id)
	var p struct {
		Seq int `json:"seq"`
	}
	json.Unmarshal(got.Payload, &p)
	if got.Status != StatusQueued || got.Attempts != 0 || p.Seq != 4 || got.UniqueKey != instanceID.String()+":4" {
		t.Fatalf("job = %+v payload=%s", got, got.Payload)
	}
	// 旧序号的推进任务可以再次入队（不再冲突），新序号的会被去重
	platformTx(t, db, func(ctx context.Context, tx pgx.Tx) error {
		_, ins, err := Enqueue(ctx, tx, NewJob{Queue: q, Kind: "workflow.step", UniqueKey: instanceID.String() + ":4"})
		if ins {
			return fmt.Errorf("同序号的推进任务应被去重")
		}
		return err
	})
}

func TestCancel(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	queued := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", Priority: -1})
	running := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", Priority: 1})
	inst := uuid.New()
	jobs, _ := db.Claim(ctx, q, inst, 1)
	if jobs[0].ID != running {
		t.Fatal("expected running job")
	}
	for _, id := range []uuid.UUID{queued, running} {
		if ok, err := db.Cancel(ctx, id); err != nil || !ok {
			t.Fatal(ok, err)
		}
		got, _ := db.Get(ctx, id)
		if got.Status != StatusCancelled || got.FinishedAt == nil {
			t.Fatalf("job = %+v", got)
		}
	}
	if ok, _ := db.Renew(ctx, running, inst); ok {
		t.Fatal("已取消的任务续约应影响 0 行")
	}
	if ok, _ := db.Cancel(ctx, running); ok {
		t.Fatal("已取消的任务不能再取消")
	}
}

func TestReapExpiredLeases(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	a := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k"})
	b := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", MaxAttempts: 1})
	inst := uuid.New()
	db.Claim(ctx, q, inst, 2)
	platformTx(t, db, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET locked_until = now() - interval '1 second' WHERE id = ANY($1)`, []uuid.UUID{a, b})
		return err
	})
	n, err := db.ReapExpired(ctx)
	if err != nil || n < 2 {
		t.Fatalf("reap %d %v", n, err)
	}
	ga, _ := db.Get(ctx, a)
	gb, _ := db.Get(ctx, b)
	if ga.Status != StatusQueued || ga.LockedBy != nil {
		t.Fatalf("a = %+v", ga)
	}
	if gb.Status != StatusFailed || gb.FinishedAt == nil {
		t.Fatalf("b = %+v", gb)
	}
	// 租约过期后被重新领取，旧实例无法再完成
	jobs, _ := db.Claim(ctx, q, uuid.New(), 1)
	if len(jobs) != 1 || jobs[0].ID != a || jobs[0].Attempts != 2 {
		t.Fatalf("reclaim %+v", jobs)
	}
	if ok, _ := db.Complete(ctx, a, inst, nil); ok {
		t.Fatal("旧实例的完成必须被拒绝")
	}
}

func TestReleaseReturnsJob(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k"})
	inst := uuid.New()
	db.Claim(ctx, q, inst, 1)
	if ok, final, err := db.Release(ctx, id, inst); err != nil || !ok || final {
		t.Fatal(ok, final, err)
	}
	got, _ := db.Get(ctx, id)
	if got.Status != StatusQueued || got.Attempts != 0 || got.LockedBy != nil {
		t.Fatalf("job = %+v", got)
	}
}

// 归还不计数的次数有上限（ADR-474）：每次优雅退出都没跑完的任务（例如一直挂住到实例重启）在 MaxFreeReleases 次之后
// 归还也计入尝试次数，达到 max_attempts 时改为 failed，不会无限循环。
func TestReleaseFreeReturnsAreLimited(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", MaxAttempts: 2})
	inst := uuid.New()
	for i := 1; i <= MaxFreeReleases+2; i++ {
		if js, err := db.Claim(ctx, q, inst, 1); err != nil || len(js) != 1 {
			t.Fatalf("第 %d 次领取: %v %v", i, js, err)
		}
		ok, final, err := db.Release(ctx, id, inst)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		got, _ := db.Get(ctx, id)
		switch {
		case i <= MaxFreeReleases && (final || got.Status != StatusQueued || got.Attempts != 0):
			t.Fatalf("第 %d 次归还应不计数: final=%v %+v", i, final, got)
		case i == MaxFreeReleases+1 && (final || got.Status != StatusQueued || got.Attempts != 1):
			t.Fatalf("超过上限后归还应计数: final=%v %+v", final, got)
		case i == MaxFreeReleases+2:
			if !final || got.Status != StatusFailed || got.FinishedAt == nil || got.LastError == "" {
				t.Fatalf("达到 max_attempts 应失败: final=%v %+v", final, got)
			}
			return
		}
	}
}

// 续推进是真实进展：重置归还计数。
func TestContinueResetsReleases(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", MaxAttempts: 1})
	inst := uuid.New()
	for i := 0; i < MaxFreeReleases; i++ {
		db.Claim(ctx, q, inst, 1)
		db.Release(ctx, id, inst)
	}
	db.Claim(ctx, q, inst, 1)
	if ok, err := db.Continue(ctx, id, inst, time.Now(), 1, ""); err != nil || !ok {
		t.Fatal(ok, err)
	}
	db.Claim(ctx, q, inst, 1)
	if _, final, err := db.Release(ctx, id, inst); err != nil || final {
		t.Fatalf("续推进后归还应重新不计数: %v %v", final, err)
	}
}

func TestUpdateProgress(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k"})
	inst := uuid.New()
	db.Claim(ctx, q, inst, 1)
	if ok, err := db.UpdateProgress(ctx, id, inst, Progress{Done: 5, Total: 10, Message: "m"}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	got, _ := db.Get(ctx, id)
	var p Progress
	json.Unmarshal(got.Progress, &p)
	if p.Done != 5 || p.Total != 10 || p.Message != "m" {
		t.Fatalf("progress %s", got.Progress)
	}
	db.Cancel(ctx, id)
	if ok, _ := db.UpdateProgress(ctx, id, inst, Progress{Done: 6}); ok {
		t.Fatal("已取消任务的进度更新应影响 0 行（处理器据此停止）")
	}
}

func TestPurgeFinished(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	old := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k"})
	oldFailed := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k"})
	recentFailed := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k"})
	platformTx(t, db, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'succeeded', finished_at = now() - interval '8 days' WHERE id = $1;`, old)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE platform.job SET status = 'failed', finished_at = now() - interval '31 days' WHERE id = $1`, oldFailed)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE platform.job SET status = 'failed', finished_at = now() - interval '8 days' WHERE id = $1`, recentFailed)
		return err
	})
	if _, err := db.PurgeFinished(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uuid.UUID]bool{old: false, oldFailed: false, recentFailed: true} {
		_, err := db.Get(ctx, id)
		if exists := err == nil; exists != want {
			t.Fatalf("%s exists=%v want %v (%v)", id, exists, want, err)
		}
	}
}

// 队列健康统计（doctor，ADR-474）：近 24 小时失败数（按 kind）与最老的到期排队任务的等待时长。
func TestHealthStats(t *testing.T) {
	db := newDB(t)
	q := testQueue()
	kind := "health_" + q
	failed := mustEnqueue(t, db, NewJob{Queue: q, Kind: kind})
	mustEnqueue(t, db, NewJob{Queue: q, Kind: kind, RunAt: time.Now().Add(-time.Hour)})
	mustEnqueue(t, db, NewJob{Queue: q, Kind: kind, RunAt: time.Now().Add(time.Hour)}) // 未到期不算等待
	platformTx(t, db, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'failed', finished_at = now() WHERE id = $1`, failed)
		return err
	})
	var h Health
	platformTx(t, db, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		h, err = HealthStats(ctx, tx)
		return err
	})
	if h.FailedByKind[kind] != 1 || h.Failed24h < 1 {
		t.Fatalf("失败统计: %+v", h)
	}
	if h.OldestQueuedWait < 59*time.Minute {
		t.Fatalf("最老排队等待: %v", h.OldestQueuedWait)
	}
}

// ADR-507：续推进的新键已被另一条排队中的任务占用（同一步已有人入队）：本任务直接完成，不卡在 running 等租约过期重跑。
func TestContinueDuplicateKeyCompletes(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	inst := uuid.New()
	instanceID := uuid.New()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "workflow.step", Payload: json.RawMessage(`{"instance_id":"` + instanceID.String() + `","seq":1}`),
		UniqueKey: instanceID.String() + ":1"})
	db.Claim(ctx, q, inst, 1)
	other := mustEnqueue(t, db, NewJob{Queue: q, Kind: "workflow.step", Payload: json.RawMessage(`{"instance_id":"` + instanceID.String() + `","seq":4}`),
		UniqueKey: instanceID.String() + ":4"})
	ok, err := db.Continue(ctx, id, inst, time.Now(), 4, instanceID.String()+":4")
	if err != nil || !ok {
		t.Fatalf("键冲突时应直接完成本任务: %v %v", ok, err)
	}
	if got, _ := db.Get(ctx, id); got.Status != StatusSucceeded {
		t.Fatalf("本任务应完成: %s", got.Status)
	}
	if got, _ := db.Get(ctx, other); got.Status != StatusQueued {
		t.Fatalf("已排队的同一步任务不受影响: %s", got.Status)
	}
}

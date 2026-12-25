package queue

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// countingTx 统计 Exec / Query / QueryRow 次数（每次一个往返）。
type countingTx struct {
	pgx.Tx
	n int
}

func (c *countingTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.n++
	return c.Tx.Exec(ctx, sql, args...)
}
func (c *countingTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.n++
	return c.Tx.Query(ctx, sql, args...)
}
func (c *countingTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.n++
	return c.Tx.QueryRow(ctx, sql, args...)
}

// 一批任务一条语句入队并 NOTIFY 各队列（ADR-537）；unique_key 去重（含批内重复）与单条入队相同。
func TestEnqueueMany(t *testing.T) {
	env := storetest.New(t)
	db := NewDB(env.Runtime)
	ctx := context.Background()
	q1, q2 := testQueue(), testQueue()
	dup := "u:" + q1
	mustEnqueue(t, db, NewJob{Queue: q1, Kind: "k", UniqueKey: dup})

	l, err := pgx.Connect(ctx, env.RuntimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close(ctx)
	if _, err := l.Exec(ctx, "LISTEN "+store.ChannelJobs); err != nil {
		t.Fatal(err)
	}
	var calls int
	platformTx(t, db, func(ctx context.Context, tx pgx.Tx) error {
		c := &countingTx{Tx: tx}
		err := EnqueueMany(ctx, c, []NewJob{
			{Queue: q1, Kind: "a", AppKey: "crm", Payload: json.RawMessage(`{"x":1}`), Priority: 2},
			{Queue: q1, Kind: "b", UniqueKey: dup},                           // 已有 queued 的同键任务：去重
			{Queue: q2, Kind: "c", UniqueKey: "n:" + q2, AppKey: "crm@test"}, // 测试环境：env = test，键加前缀
			{Queue: q2, Kind: "d", UniqueKey: "n:" + q2, AppKey: "crm@test"}, // 批内重复：去重
		})
		calls = c.n
		return err
	})
	if calls != 1 {
		t.Fatalf("EnqueueMany 用了 %d 次往返，期望 1", calls)
	}
	j1, err := db.Claim(ctx, q1, uuid.New(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(j1) != 2 {
		t.Fatalf("q1 任务 %d 个", len(j1))
	}
	var a *Job
	for _, j := range j1 {
		if j.Kind == "a" {
			a = j
		}
		if j.Kind == "b" {
			t.Fatal("重复的 unique_key 不应入队")
		}
	}
	if a == nil || a.AppKey != "crm" || a.Priority != 2 || a.MaxAttempts != DefaultMaxAttempts {
		t.Fatalf("任务 a = %+v", a)
	}
	j2, err := db.Claim(ctx, q2, uuid.New(), 10)
	if err != nil || len(j2) != 1 || j2[0].Kind != "c" || !j2[0].Env.IsTest() {
		t.Fatalf("q2 %+v %v", j2, err)
	}
	got := map[string]bool{}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for len(got) < 2 {
		n, err := l.WaitForNotification(wctx)
		if err != nil {
			t.Fatalf("通知 %v（已收到 %v）", err, got)
		}
		if n.Payload == q1 || n.Payload == q2 {
			got[n.Payload] = true
		}
	}
}

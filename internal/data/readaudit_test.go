package data

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/run"
)

// noDB 的事务总是失败（单元测试不连库）。
type noDB struct{}

func (noDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return nil, errors.New("no db") }

type countCounter struct{ n atomic.Int64 }

func (c *countCounter) Inc() { c.n.Add(1) }

func TestBatchAuditorOptions(t *testing.T) {
	if _, err := NewBatchAuditor(BatchAuditorOptions{}); err == nil {
		t.Fatal("DB 必填")
	}
	b, err := NewBatchAuditor(BatchAuditorOptions{DB: noDB{}})
	if err != nil {
		t.Fatal(err)
	}
	if b.o.QueueSize != DefaultReadAuditQueue || b.o.BatchSize != DefaultReadAuditBatch || b.o.Interval != DefaultReadAuditInterval {
		t.Fatalf("默认值: %+v", b.o)
	}
}

// TestBatchAuditorDropWhenFull：队列满时 Record 不阻塞，丢弃并计数；关闭后同样丢弃。
func TestBatchAuditorDropWhenFull(t *testing.T) {
	c := &countCounter{}
	b, err := NewBatchAuditor(BatchAuditorOptions{DB: noDB{}, QueueSize: 2, Dropped: c})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	run.Go(context.Background(), "record", func(context.Context) error { // 验证不阻塞
		for i := 0; i < 5; i++ {
			b.Record(ReadAudit{App: "crm", At: time.Now(), UserID: uuid.New(), CapabilityID: "crm.x.get"})
		}
		close(done)
		return nil
	}, nil)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Record 阻塞")
	}
	if c.n.Load() != 3 || b.Dropped() != 3 {
		t.Fatalf("丢弃计数: %d %d", c.n.Load(), b.Dropped())
	}
	// 未启动时 Close 不写库，队列中的 2 条计为丢弃；之后 Record 也丢弃。
	if err := b.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.Record(ReadAudit{App: "crm"})
	if b.Dropped() != 6 {
		t.Fatalf("关闭后丢弃计数: %d", b.Dropped())
	}
	if err := b.Close(context.Background()); err != nil {
		t.Fatal("重复 Close 应无害")
	}
}

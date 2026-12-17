package store

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// countingTracer 统计发往数据库的语句数（每条一次往返）。
type countingTracer struct{ n atomic.Int64 }

func (c *countingTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n.Add(1)
	return ctx
}
func (c *countingTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// 每个运行时事务的准备工作（切换角色、会话变量、语句超时）合并为一条语句：一次 get 请求要开 2–3 个事务，
// 本机基线中这些往返占数据库语句数的大半（ADR-099）。事务总共 = begin + 准备 + commit。
func TestInTxSetupSingleRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	d := newDeployment(t)
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(d.runtimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	tr := &countingTracer{}
	cfg.ConnConfig.Tracer = tr
	cfg.MaxConns = 1
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	for _, opts := range []TxOptions{
		{Role: RolePlatformRW, Session: Session{UserID: u1, RequestID: "r"}, ReadOnly: true},
		{Role: RolePlatformRW, Session: Session{UserID: u1, RequestID: "r"}, StatementTimeout: 3 * time.Second},
	} {
		tr.n.Store(0)
		var user, uid, timeout string
		err := InTx(ctx, p, opts, func(ctx context.Context, tx pgx.Tx) error {
			before := tr.n.Load()
			err := tx.QueryRow(ctx, `SELECT current_user, current_setting('zeokeel.user_id'), current_setting('statement_timeout')`).Scan(&user, &uid, &timeout)
			tr.n.Add(-(tr.n.Load() - before))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if user != RolePlatformRW || uid != u1 {
			t.Fatalf("会话状态错误：user=%s uid=%s", user, uid)
		}
		if opts.StatementTimeout > 0 && timeout != "3s" {
			t.Fatalf("statement_timeout = %s", timeout)
		}
		if got := tr.n.Load(); got != 3 {
			t.Errorf("%+v：begin + 准备 + commit 应为 3 条语句，实际 %d", opts, got)
		}
	}
}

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

// 每个运行时事务的准备工作（切换角色、会话变量、语句超时）合并为一条语句（ADR-099），并与 BEGIN 一起以简单协议
// 发送（ADR-536）：事务总共 = (begin + 准备) + commit 两次往返。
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
		{Role: RolePlatformRW, Session: Session{UserID: u1, RequestID: `r'\x"; SELECT 1`}, StatementTimeout: 3 * time.Second},
	} {
		tr.n.Store(0)
		var user, uid, timeout, rid string
		var ro bool
		err := InTx(ctx, p, opts, func(ctx context.Context, tx pgx.Tx) error {
			before := tr.n.Load()
			err := tx.QueryRow(ctx, `SELECT current_user, current_setting('zeokeel.user_id'), current_setting('statement_timeout'), current_setting('zeokeel.request_id'), current_setting('transaction_read_only') = 'on'`).Scan(&user, &uid, &timeout, &rid, &ro)
			tr.n.Add(-(tr.n.Load() - before))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if user != RolePlatformRW || uid != u1 || rid != opts.Session.RequestID || ro != opts.ReadOnly {
			t.Fatalf("会话状态错误：user=%s uid=%s rid=%q ro=%v", user, uid, rid, ro)
		}
		if opts.StatementTimeout > 0 && timeout != "3s" {
			t.Fatalf("statement_timeout = %s", timeout)
		}
		if got := tr.n.Load(); got != 2 {
			t.Errorf("%+v：(begin + 准备) + commit 应为 2 次往返，实际 %d", opts, got)
		}
	}
	// 准备语句失败（角色不存在）：返回错误，事务不会泄漏到下一次借出的连接
	err = InTx(ctx, p, TxOptions{Role: "zeokeel_nosuch_role", Session: Session{UserID: u1}}, func(context.Context, pgx.Tx) error { return nil })
	if err == nil {
		t.Fatal("不存在的角色应失败")
	}
	var user string
	if err := InTx(ctx, p, TxOptions{Role: RolePlatformRW, Session: Session{UserID: u1}}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT current_user`).Scan(&user)
	}); err != nil || user != RolePlatformRW {
		t.Fatalf("失败后的下一个事务：user=%s err=%v", user, err)
	}
	// 单连接（*pgx.Conn）同样不能残留失败的事务块
	c, err := pgx.Connect(ctx, d.runtimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	if err := InTx(ctx, c, TxOptions{Role: "zeokeel_nosuch_role", Session: Session{UserID: u1}}, func(context.Context, pgx.Tx) error { return nil }); err == nil {
		t.Fatal("不存在的角色应失败")
	}
	if err := InTx(ctx, c, TxOptions{Role: RolePlatformRW, Session: Session{UserID: u1}}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT current_user`).Scan(&user)
	}); err != nil || user != RolePlatformRW {
		t.Fatalf("单连接失败后的下一个事务：user=%s err=%v", user, err)
	}
}

package data

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/crypto"
)

// sqlTracer 记录发往数据库的语句文本。
type sqlTracer struct {
	mu   sync.Mutex
	sqls []string
}

func (s *sqlTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	s.mu.Lock()
	s.sqls = append(s.sqls, d.SQL)
	s.mu.Unlock()
	return ctx
}
func (s *sqlTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// 写 outbox 与 NOTIFY 是同一条语句（ADR-537）；通知照常送达。
func TestEmitOutboxSingleStatement(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(e.env.RuntimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	tr := &sqlTracer{}
	cfg.ConnConfig.Tracer = tr
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	signer, err := crypto.NewSigner([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: p, Decider: fakeDecider{}, Signer: signer})
	svc.d.Snapshot = e.svc.d.Snapshot
	e.svc = svc

	l, err := pgx.Connect(ctx, e.env.RuntimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close(ctx)
	if _, err := l.Exec(ctx, `LISTEN zeokeel_outbox`); err != nil {
		t.Fatal(err)
	}
	e.mustInvoke(t, salesA, "opportunity", "create", `{"name":"通知"}`)
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	n, err := l.WaitForNotification(wctx)
	if err != nil || n.Payload != e.key {
		t.Fatalf("通知 %v %v", n, err)
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	outbox := 0
	for _, s := range tr.sqls {
		if strings.Contains(s, "outbox") {
			outbox++
			if !strings.Contains(s, "pg_notify") {
				t.Errorf("写 outbox 的语句应同时 NOTIFY：%s", s)
			}
		} else if strings.Contains(s, "pg_notify") {
			t.Errorf("单独的 NOTIFY 语句：%s", s)
		}
	}
	if outbox != 1 {
		t.Fatalf("写 outbox 语句 %d 条", outbox)
	}
}

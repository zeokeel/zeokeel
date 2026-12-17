package data

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// auditOnlyApp 建一个只有审计表（含哈希链）的应用。
func auditOnlyApp(t *testing.T, env *storetest.Env) store.AppNames {
	t.Helper()
	key := env.NewApp(t)
	n, _ := store.AppNamesFor(key)
	sys := pgx.Identifier{n.SysSchema}.Sanitize()
	stmts := []string{
		`CREATE TABLE ` + sys + `.audit (id uuid NOT NULL, at timestamptz NOT NULL, user_id uuid, client_id text, channel text, capability_id text NOT NULL, outcome text NOT NULL, args jsonb, result_summary jsonb, trace_id text, duration_ms int, object_id text, record_ids uuid[], field_reads text[], PRIMARY KEY (id, at))`,
		`GRANT SELECT, INSERT ON ` + sys + `.audit TO ` + pgx.Identifier{n.RWRole}.Sanitize(),
	}
	stmts = append(stmts, appChainDDL(t, key)...)
	err := store.MigratorTx(context.Background(), env.Migrator, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, strings.Join(stmts, ";\n"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func auditRows(t *testing.T, env *storetest.Env, n store.AppNames) (int, *store.ChainReport) {
	t.Helper()
	var cnt int
	var r *store.ChainReport
	key := strings.TrimPrefix(n.Schema, "app_")
	err := store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: n.RWRole, Session: store.SystemSession("t"), ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{n.SysSchema}.Sanitize()+`.audit`).Scan(&cnt); err != nil {
			return err
		}
		c, _ := store.AppAuditChain(key)
		var err error
		r, err = store.VerifyAuditChain(ctx, tx, c, store.VerifyOptions{})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return cnt, r
}

func TestBatchAuditorIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	a1, a2 := auditOnlyApp(t, env), auditOnlyApp(t, env)
	k1, k2 := strings.TrimPrefix(a1.Schema, "app_"), strings.TrimPrefix(a2.Schema, "app_")
	b, err := NewBatchAuditor(BatchAuditorOptions{DB: env.Runtime, BatchSize: 500, Interval: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	b.Start(context.Background())

	// 定时刷写：不足一批时在间隔后写入。
	rec := uuid.Must(uuid.NewV7())
	b.Record(ReadAudit{App: k1, At: time.Now(), UserID: uuid.Must(uuid.NewV7()), ClientID: "cli", Channel: contract.ChannelMCP,
		CapabilityID: k1 + ".customer.get", ObjectID: "obj_c", RecordIDs: []uuid.UUID{rec}, FieldReads: []string{"fld_phone"}, TraceID: "req-1"})
	deadline := time.Now().Add(3 * time.Second)
	for {
		if n, _ := auditRows(t, env, a1); n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("定时刷写未发生")
		}
		time.Sleep(20 * time.Millisecond)
	}
	err = store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: a1.RWRole, Session: store.SystemSession("t")}, func(ctx context.Context, tx pgx.Tx) error {
		var ch, capID, out, obj, trace string
		var reads []string
		var ids []uuid.UUID
		err := tx.QueryRow(ctx, `SELECT channel, capability_id, outcome, object_id, trace_id, field_reads, record_ids FROM `+
			pgx.Identifier{a1.SysSchema}.Sanitize()+`.audit`).Scan(&ch, &capID, &out, &obj, &trace, &reads, &ids)
		if err != nil {
			return err
		}
		if ch != "mcp" || capID != k1+".customer.get" || out != "ok" || obj != "obj_c" || trace != "req-1" ||
			fmt.Sprint(reads) != "[fld_phone]" || len(ids) != 1 || ids[0] != rec {
			t.Errorf("审计行: %s %s %s %s %s %v %v", ch, capID, out, obj, trace, reads, ids)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// 定量刷写 + 多应用 + 写入失败的应用（没有审计表）不影响其他应用；关闭时刷完。
	for i := 0; i < 1200; i++ {
		app := k1
		if i%2 == 1 {
			app = k2
		}
		b.Record(ReadAudit{App: app, At: time.Now(), UserID: uuid.Must(uuid.NewV7()), Channel: contract.ChannelUI, CapabilityID: app + ".customer.query"})
	}
	b.Record(ReadAudit{App: "nosuchapp", At: time.Now(), CapabilityID: "nosuchapp.x.query"})
	if err := b.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		n    store.AppNames
		want int
	}{{a1, 601}, {a2, 600}} {
		cnt, r := auditRows(t, env, c.n)
		if cnt != c.want || !r.OK() || r.HeadSeq != int64(c.want) || r.Unchained != 0 {
			t.Errorf("%s: %d 行 %+v", c.n.Schema, cnt, r)
		}
	}
	if b.Failed() != 1 || b.Dropped() != 0 {
		t.Fatalf("Failed = %d Dropped = %d", b.Failed(), b.Dropped())
	}
}

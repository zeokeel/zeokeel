package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/run"
)

// appAuditDDL 是第 4.6.1 节的应用审计表（正式环境由迁移引擎创建）。
func appAuditDDL(sys string) []string {
	return []string{
		`CREATE TABLE ` + sys + `.audit (
  id uuid NOT NULL, at timestamptz NOT NULL, user_id uuid, client_id text, channel text,
  capability_id text NOT NULL, outcome text NOT NULL, args jsonb, result_summary jsonb, trace_id text, duration_ms int,
  object_id text, record_ids uuid[], field_reads text[], PRIMARY KEY (id, at)) PARTITION BY RANGE (at)`,
		`CREATE TABLE ` + sys + `.audit_202612 PARTITION OF ` + sys + `.audit FOR VALUES FROM ('2026-12-01 00:00:00+00') TO ('2027-01-01 00:00:00+00')`,
	}
}

// setupAuditChains 建立部署（含平台链），并为应用 crm 建审计表与应用链（以应用 owner 执行 AuditChain.DDL）。
func setupAuditChains(t *testing.T) (*deployment, AuditChain, AuditChain) {
	t.Helper()
	ctx := context.Background()
	d := newDeployment(t)
	mig := newPool(t, d.migratorDSN)
	provisionApp(t, mig, "crm")
	app, err := AppAuditChain("crm")
	if err != nil {
		t.Fatal(err)
	}
	err = runTx(ctx, mig, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		// 平台链由迁移 0004 建立；DDL 可重复执行。
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+RolePlatformOwner); err != nil {
			return err
		}
		if err := execAll(ctx, tx, PlatformAuditChain().DDL()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE zeokeel_app_crm_owner`); err != nil {
			return err
		}
		stmts := append(appAuditDDL(`"app_crm_sys"`), app.DDL()...)
		stmts = append(stmts, `GRANT SELECT, INSERT ON "app_crm_sys".audit TO zeokeel_app_crm_rw`)
		return execAll(ctx, tx, stmts)
	})
	if err != nil {
		t.Fatal(err)
	}
	rt := newPool(t, d.runtimeDSN)
	err = InTx(ctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at)
VALUES ($1, 'crm', 'CRM', 'active', $2, now())`, uuid.Must(uuid.NewV7()), SystemUserID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return d, PlatformAuditChain(), app
}

func testEntry(i int) AuditEntry {
	uid := uuid.Must(uuid.NewV7())
	ch := "mcp"
	dur := i
	return AuditEntry{
		ID: uuid.Must(uuid.NewV7()), At: time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Millisecond),
		UserID: &uid, Channel: &ch, CapabilityID: "platform.user.create", Outcome: "ok",
		Args: json.RawMessage(fmt.Sprintf(`{"i": %d, "big": 1e2, "dec": 1.50, "s": "<a&b>"}`, i)), DurationMS: &dur,
	}
}

func verify(t *testing.T, db Beginner, role string, c AuditChain, opts VerifyOptions) *ChainReport {
	t.Helper()
	var r *ChainReport
	err := InTx(context.Background(), db, TxOptions{Role: role, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = VerifyAuditChain(ctx, tx, c, opts)
		return err
	})
	if err != nil {
		t.Fatalf("VerifyAuditChain: %v", err)
	}
	return r
}

func hasProblem(r *ChainReport, kind string, seq int64) bool {
	for _, p := range r.Problems {
		if p.Kind == kind && p.Seq == seq {
			return true
		}
	}
	return false
}

func TestAuditChainIntegration(t *testing.T) {
	d, plat, app := setupAuditChains(t)
	ctx := context.Background()
	rt := newPool(t, d.runtimeDSN)

	// 并发写入：16 个 goroutine 各 25 条，每条一个事务；另有回滚的事务不得留下空号。
	const workers, per = 16, 25
	g, gctx := run.WithContext(ctx)
	for w := 0; w < workers; w++ {
		g.Go(fmt.Sprintf("audit-%d", w), func(ctx context.Context) error {
			for i := 0; i < per; i++ {
				e := testEntry(w*per + i)
				err := InTx(gctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
					_, err := AppendAudit(ctx, tx, plat, e)
					return err
				})
				if err != nil {
					return err
				}
				if i%10 == 0 {
					rb := InTx(gctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
						if _, err := AppendAudit(ctx, tx, plat, testEntry(9999)); err != nil {
							return err
						}
						return fmt.Errorf("回滚")
					})
					if rb == nil || !strings.Contains(rb.Error(), "回滚") {
						return fmt.Errorf("期望回滚: %v", rb)
					}
				}
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	r := verify(t, rt, RolePlatformRW, plat, VerifyOptions{})
	if !r.OK() || r.Checked != workers*per || r.FirstSeq != 1 || r.LastSeq != workers*per || r.HeadSeq != workers*per || r.Unchained != 0 {
		t.Fatalf("并发写入后校验: %+v", r)
	}

	// 同一事务中连续写两条。
	var links []AuditLink
	err := InTx(ctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		for i := 0; i < 2; i++ {
			l, err := AppendAudit(ctx, tx, plat, testEntry(1000+i))
			if err != nil {
				return err
			}
			links = append(links, l)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if links[0].Seq != workers*per+1 || links[1].PrevHash != links[0].Hash || links[1].Seq != links[0].Seq+1 {
		t.Fatalf("同一事务两条: %+v", links)
	}
	last := links[1].Seq

	// 只校验末尾 N 条。
	if r := verify(t, rt, RolePlatformRW, plat, VerifyOptions{Tail: 10}); !r.OK() || r.Checked != 10 || r.FirstSeq != last-9 {
		t.Fatalf("Tail: %+v", r)
	}

	// 应用链：含 object_id、record_ids、field_reads。
	rw := "zeokeel_app_crm_rw"
	for i := 0; i < 5; i++ {
		e := testEntry(i)
		obj := "obj_customer"
		e.ObjectID, e.RecordIDs, e.FieldReads = &obj, []uuid.UUID{uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())}, []string{"fld_phone"}
		err := InTx(ctx, rt, TxOptions{Role: rw}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := AppendAudit(ctx, tx, app, e)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if r := verify(t, rt, rw, app, VerifyOptions{}); !r.OK() || r.Checked != 5 || r.HeadSeq != 5 {
		t.Fatalf("应用链: %+v", r)
	}

	// 定时校验任务入口与 doctor：健康时全部通过。
	reports, err := VerifyAllAuditChains(ctx, rt, VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 2 || reports[0].Chain != "platform" || reports[1].Chain != "app:crm" || !reports[0].OK() || !reports[1].OK() {
		t.Fatalf("VerifyAllAuditChains: %+v", reports)
	}
	bin, _ := PlatformMigrations()
	cs, err := Doctor(ctx, rt, DoctorOptions{Migrations: bin})
	if err != nil {
		t.Fatal(err)
	}
	if c := checkByID(t, cs, "audit_chain"); c.Status != StatusOK {
		t.Fatalf("doctor audit_chain: %+v", c)
	}

	// 篡改（以超级用户绕过授权）：改内容、改 prev_hash、删中间行、删末尾行、插入未入链的行。
	sdb := mustConnect(t, withUser(t, d.superDSN, "postgres", "postgres", d.db))
	defer sdb.Close(ctx)
	for _, s := range []string{
		`UPDATE platform.audit SET outcome = 'tampered' WHERE chain_seq = 50`,
		`UPDATE platform.audit SET args = '{"i": 1}' WHERE chain_seq = 70`,
		`DELETE FROM platform.audit WHERE chain_seq = 100`,
		`UPDATE platform.audit SET prev_hash = repeat('f', 64), hash = repeat('e', 64) WHERE chain_seq = 120`,
		fmt.Sprintf(`DELETE FROM platform.audit WHERE chain_seq = %d`, last),
		`INSERT INTO platform.audit (id, at, capability_id, outcome) VALUES (gen_random_uuid(), '2026-12-10 09:00:00+00', 'x', 'ok')`,
		`UPDATE "app_crm_sys".audit SET record_ids = record_ids[1:1] WHERE chain_seq = 3`,
	} {
		if _, err := sdb.Exec(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	r = verify(t, rt, RolePlatformRW, plat, VerifyOptions{})
	if r.OK() {
		t.Fatal("篡改后校验应失败")
	}
	for _, want := range []struct {
		kind string
		seq  int64
	}{
		{ProblemHash, 50}, {ProblemHash, 70}, {ProblemSeq, 101}, {ProblemHash, 120}, {ProblemLink, 121}, {ProblemHead, last},
	} {
		if !hasProblem(r, want.kind, want.seq) {
			t.Errorf("缺少问题 %s@%d: %+v", want.kind, want.seq, r.Problems)
		}
	}
	if r.Unchained != 1 {
		t.Errorf("Unchained = %d", r.Unchained)
	}
	if r := verify(t, rt, rw, app, VerifyOptions{}); r.OK() || !hasProblem(r, ProblemHash, 3) {
		t.Fatalf("应用链篡改: %+v", r)
	}
	cs, err = Doctor(ctx, rt, DoctorOptions{Migrations: bin})
	if err != nil {
		t.Fatal(err)
	}
	if c := checkByID(t, cs, "audit_chain"); c.Status != StatusError || len(c.Details) == 0 {
		t.Fatalf("doctor 应报错: %+v", c)
	}
	reports, err = VerifyAllAuditChains(ctx, rt, VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if reports[0].OK() || reports[1].OK() {
		t.Fatalf("篡改后 VerifyAllAuditChains 应失败: %+v", reports)
	}
}

// 写一条审计只要两次往返（ADR-537）：取链头（不存在时建立）并加锁一条，写审计并推进链头一条。
func TestAppendAuditTwoRoundTrips(t *testing.T) {
	d, _, app := setupAuditChains(t)
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(d.runtimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	tr := &countingTracer{}
	cfg.ConnConfig.Tracer = tr
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var links []AuditLink
	for i := 0; i < 3; i++ { // 第一次是新链（链头行尚不存在）
		err := InTx(ctx, p, TxOptions{Role: "zeokeel_app_crm_rw", Session: Session{UserID: SystemUserID}}, func(ctx context.Context, tx pgx.Tx) error {
			before := tr.n.Load()
			l, err := AppendAudit(ctx, tx, app, testEntry(i))
			if n := tr.n.Load() - before; n != 2 {
				t.Errorf("第 %d 次 AppendAudit 用了 %d 次往返，期望 2", i, n)
			}
			links = append(links, l)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if links[0].Seq != 1 || links[0].PrevHash != GenesisHash || links[2].Seq != 3 || links[2].PrevHash != links[1].Hash {
		t.Fatalf("链：%+v", links)
	}
	if r := verify(t, p, "zeokeel_app_crm_rw", app, VerifyOptions{}); !r.OK() || r.HeadSeq != 3 {
		t.Fatalf("校验：%+v", r)
	}
}

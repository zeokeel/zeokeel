package data

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// countSys 返回 app_<key>_sys 中表 table 满足 where 的行数（以 migrator 执行）。
func (e *testEnv) countSys(t *testing.T, table, where string, args ...any) int {
	t.Helper()
	var n int
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM app_"+e.key+"_sys."+table+" WHERE "+where, args...).Scan(&n)
	})
	return n
}

// TestPurgeDeleted：软删除超过 retention.trashDays 的记录由清理任务物理删除（第 7.8 节）：
// 先删中间表行（两个方向）、record_share、search_doc、file_link（不再被引用的文件交给 Linker 转为 orphan）、评论，
// 再删记录；仍被引用（23503）的记录跳过，下次再试；未到期与未删除的记录不动。重复执行无副作用。
func TestPurgeDeleted(t *testing.T) {
	e := newTestEnv(t)
	lk := &fakeLinker{fail: map[uuid.UUID]bool{}}
	e.svc.d.Linker = lk
	e.svc.d.Migrator = e.env.Migrator
	now := time.Now()
	e.svc.d.Now = func() time.Time { return now }
	e.app.TrashDays = 30
	sys := "app_" + e.key + "_sys"
	e.owner(t, `CREATE TABLE `+sys+`.search_doc (object_id text NOT NULL, record_id uuid NOT NULL, source text NOT NULL, field_id text NOT NULL,
  title text NOT NULL, content text NOT NULL, tokens tsvector NOT NULL, owner_id uuid, row_version bigint NOT NULL, updated_at timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, source))`)

	old, recent := now.Add(-40*24*time.Hour), now.Add(-10*24*time.Hour)
	c1 := e.seed(t, "customer", salesA, rec{"name": "c1", "deleted_at": old})    // 到期：被存活商机的 multiref 引用（中间表行随之删除）
	c2 := e.seed(t, "customer", salesA, rec{"name": "c2", "deleted_at": recent}) // 未到期
	c3 := e.seed(t, "customer", salesA, rec{"name": "c3", "deleted_at": old})    // 到期但被存活交易的 ref 引用：跳过
	c4 := e.seed(t, "customer", salesA, rec{"name": "c4"})                       // 未删除
	d1 := e.seed(t, "deal", salesA, rec{"name": "d1", "deleted_at": old})        // 到期：带全部附属数据
	d2 := e.seed(t, "deal", salesA, rec{"name": "d2", "customer": c3})           // 存活
	d3 := e.seed(t, "deal", salesA, rec{"name": "d3"})                           // 存活，multiref 指向 c1
	deal := e.app.Object("deal")
	f1 := e.seedFile(t, salesA, deal.Field("attachments").ID)
	e.exec(t, `INSERT INTO app_`+e.key+`.m2m_deal_contacts (source_id, target_id) VALUES ('`+d1.String()+`', '`+c4.String()+`'), ('`+d3.String()+`', '`+c1.String()+`')`)
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO ` + sys + `.file_link (file_id, object_id, record_id, field_id) VALUES ($1, $2, $3, $4)`, []any{f1, deal.ID, d1, deal.Field("attachments").ID}},
			{`INSERT INTO ` + sys + `.record_share (object_id, record_id, subject_type, subject_id, level, shared_by, created_at) VALUES ($1, $2, 'user', $3, 'read', $3, now())`, []any{deal.ID, d1, salesB}},
			{`INSERT INTO ` + sys + `.search_doc (object_id, record_id, source, field_id, title, content, tokens, row_version, updated_at) VALUES ($1, $2, 'field:x', 'x', 'd1', 'd1', ''::tsvector, 1, now())`, []any{deal.ID, d1}},
			{`INSERT INTO ` + sys + `.comment (id, object_id, record_id, author_id, body, created_at) VALUES ('01900000-0000-7000-8000-00000000c001', $1, $2, $3, 'a', now())`, []any{deal.ID, d1, salesA}},
			{`INSERT INTO ` + sys + `.comment (id, object_id, record_id, parent_id, author_id, body, created_at) VALUES ('01900000-0000-7000-8000-00000000c002', $1, $2, '01900000-0000-7000-8000-00000000c001', $3, 'b', now())`, []any{deal.ID, d1, salesA}},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				return err
			}
		}
		return nil
	})

	n, err := e.svc.PurgeDeleted(context.Background(), e.app)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("物理删除 %d 条，期望 2（c1、d1）", n)
	}
	for _, c := range []struct {
		table string
		id    uuid.UUID
		gone  bool
	}{{"customer", c1, true}, {"customer", c2, false}, {"customer", c3, false}, {"customer", c4, false},
		{"deal", d1, true}, {"deal", d2, false}, {"deal", d3, false}} {
		if got := e.row(t, c.table, c.id) == nil; got != c.gone {
			t.Errorf("%s %s 已删除 = %v，期望 %v", c.table, c.id, got, c.gone)
		}
	}
	var m2m int
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM app_`+e.key+`.m2m_deal_contacts`).Scan(&m2m)
	})
	if m2m != 0 {
		t.Errorf("中间表剩余 %d 行", m2m)
	}
	for _, tbl := range []string{"file_link", "record_share", "search_doc", "comment"} {
		if k := e.countSys(t, tbl, "record_id = $1", d1); k != 0 {
			t.Errorf("%s 剩余 %d 行", tbl, k)
		}
	}
	if len(lk.released) != 1 || lk.released[0] != f1 {
		t.Errorf("释放的文件 %v", lk.released)
	}

	// 重复执行：c3 仍被引用，不再有可删除的记录。
	if n, err = e.svc.PurgeDeleted(context.Background(), e.app); err != nil || n != 0 {
		t.Fatalf("重复执行: %d %v", n, err)
	}
	// 引用解除后下次清理删除 c3。
	e.exec(t, `UPDATE app_`+e.key+`.deal SET customer = NULL WHERE id = '`+d2.String()+`'`)
	if n, err = e.svc.PurgeDeleted(context.Background(), e.app); err != nil || n != 1 || e.row(t, "customer", c3) != nil {
		t.Fatalf("解除引用后: %d %v", n, err)
	}
}

// TestPurgeDeletedRequiresMigrator：未注入迁移器连接池时报错。
func TestPurgeDeletedRequiresMigrator(t *testing.T) {
	s := New(Deps{})
	if _, err := s.PurgeDeleted(context.Background(), testModel("x")); err == nil {
		t.Fatal("应报错")
	}
}

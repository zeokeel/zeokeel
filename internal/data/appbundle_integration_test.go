package data

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type exportedTable struct {
	t   BundleTable
	buf *bytes.Buffer
}

func exportAll(t *testing.T, e *testEnv) []exportedTable {
	t.Helper()
	var out []exportedTable
	err := e.svc.ExportTables(context.Background(), e.app, func(bt BundleTable) (io.Writer, error) {
		x := exportedTable{t: bt, buf: &bytes.Buffer{}}
		out = append(out, x)
		return x.buf, nil
	})
	require.NoError(t, err)
	return out
}

func jsonLines(t *testing.T, b []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m map[string]any
		d := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		d.UseNumber()
		require.NoError(t, d.Decode(&m), sc.Text())
		out = append(out, m)
	}
	return out
}

func tableNamed(tables []exportedTable, kind, name string) *exportedTable {
	for i := range tables {
		if tables[i].t.Kind == kind && tables[i].t.Name == name {
			return &tables[i]
		}
	}
	return nil
}

// rowsOf 以 migrator 读取表的全部行（to_jsonb），按 id 索引。
func (e *testEnv) rowsOf(t *testing.T, table string) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT to_jsonb(t)::text FROM "+pgx.Identifier{"app_" + e.key, table}.Sanitize()+" t")
		if err != nil {
			return err
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			var m map[string]any
			d := json.NewDecoder(bytes.NewReader([]byte(s)))
			d.UseNumber()
			if err := d.Decode(&m); err != nil {
				return err
			}
			out[m["id"].(string)] = m
		}
		return rows.Err()
	})
	return out
}

// 整表导出导入（应用导出包 v2，第 15.2 节）：保留记录 ID 与系统列；加密字段导出为明文、导入时以目标应用的
// 编解码器重新加密并重算盲索引；不存在的用户映射为 system；multiref 中间表与自动编号计数器一并恢复。
func TestAppBundleTablesRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := newTestEnv(t)
	src.svc.d.Migrator = src.env.Migrator
	_, bcol := withEncryptedPhone(t, src)

	ghost := uuid.MustParse("01900000-0000-7000-8000-00000000dead")
	created := src.mustInvoke(t, adminUser, "customer", "create", `{"name":"乙","phone":"13800000000"}`)
	encID := created["id"].(string)
	c1 := src.seed(t, "customer", adminUser, rec{"name": "甲", "level": "A"})
	cGhost := src.seed(t, "customer", ghost, rec{"name": "幽灵"})
	cDeleted := src.seed(t, "customer", adminUser, rec{"name": "已删", "deleted_at": time.Now(), "deleted_by": adminUser})
	opp := src.seed(t, "opportunity", adminUser, rec{"name": "商机", "customer": c1, "total": "12.34", "code": "OPP-2026-0007", "close_date": "2026-12-31"})
	deal := src.seed(t, "deal", salesA, rec{"name": "交易", "customer": c1, "lines_total": "5.00"})
	line := src.seed(t, "deal_line", salesA, rec{"label": "明细", "deal": deal, "subtotal": "5.00"})
	src.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO app_`+src.key+`.m2m_deal_contacts (source_id, target_id) VALUES ($1, $2), ($1, $3)`, deal, c1, cGhost); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO app_`+src.key+`_sys.counter (field_id, scope_key, next_value) VALUES ('fld_01JF8Z6X3T8ZK4MNT9Q2W7E009', '2026', 7)`)
		return err
	})

	tables := exportAll(t, src)
	var order []string
	for _, x := range tables {
		order = append(order, x.t.Kind+":"+x.t.Name)
	}
	idx := func(s string) int {
		for i, o := range order {
			if o == s {
				return i
			}
		}
		t.Fatalf("缺少 %s：%v", s, order)
		return -1
	}
	assert.Less(t, idx("table:customer"), idx("table:opportunity"), "被引用的对象在前")
	assert.Less(t, idx("table:deal"), idx("table:deal_line"))
	assert.Less(t, idx("table:deal_line"), idx("m2m:contacts"), "中间表在全部对象之后")
	assert.Equal(t, len(order)-1, idx("counter:counter"))
	ct := tableNamed(tables, "table", "customer")
	assert.Equal(t, "obj_01JF8Z6X3T8ZK4MNT9Q2W7C001", ct.t.ObjectID)
	m2m := tableNamed(tables, "m2m", "contacts")
	assert.Equal(t, "fld_01JF8Z6X3T8ZK4MNT9Q2W7D006", m2m.t.FieldID)

	custRows := jsonLines(t, ct.buf.Bytes())
	require.Len(t, custRows, 4, "软删除的记录也导出")
	for _, r := range custRows {
		assert.NotContains(t, r, bcol, "不导出盲索引列")
		if r["id"] == encID {
			assert.Equal(t, "13800000000", r["phone"], "加密字段导出为明文")
		}
	}

	// 导入到另一个应用（不同的 key 与数据密钥）。
	dst := newTestEnv(t)
	dst.svc.d.Migrator = dst.env.Migrator
	codec2, bcol2 := withEncryptedPhone(t, dst)
	require.Equal(t, bcol, bcol2)
	known := func(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
		out := map[uuid.UUID]bool{}
		for _, id := range ids {
			out[id] = id != ghost
		}
		return out, nil
	}
	importAll := func(e *testEnv) error {
		return e.svc.ImportTables(ctx, e.app, ImportOptions{KnownUsers: known}, func(ctx context.Context, im *Importer) error {
			require.NotNil(t, im.Tx())
			for _, x := range tables {
				if err := im.Table(ctx, x.t, bytes.NewReader(x.buf.Bytes())); err != nil {
					return err
				}
			}
			return nil
		})
	}
	require.NoError(t, importAll(dst))

	srcCust, dstCust := src.rowsOf(t, "customer"), dst.rowsOf(t, "customer")
	require.Len(t, dstCust, 4)
	for id, s := range srcCust {
		d := dstCust[id]
		require.NotNil(t, d, "保留记录 ID")
		for _, k := range []string{"name", "level", "created_at", "updated_at", "row_version", "deleted_at", "_calc_rev"} {
			assert.Equal(t, s[k], d[k], "%s.%s", s["name"], k)
		}
	}
	assert.Equal(t, srcCust[cDeleted.String()]["deleted_by"], dstCust[cDeleted.String()]["deleted_by"])
	assert.Equal(t, contract.SystemUserID.String(), dstCust[cGhost.String()]["owner_id"], "不存在的用户映射为 system")
	assert.Equal(t, contract.SystemUserID.String(), dstCust[cGhost.String()]["created_by"])
	assert.Equal(t, adminUser.String(), dstCust[c1.String()]["owner_id"])

	enc := dstCust[encID]
	assert.NotEqual(t, "13800000000", enc["phone"], "以密文保存")
	plain, err := codec2.Open(enc["phone"])
	require.NoError(t, err)
	assert.Equal(t, "13800000000", plain, "以目标应用的数据密钥加密")
	assert.Equal(t, `\x`+hex.EncodeToString(codec2.BlindIndex(encPhoneID, "13800000000")), enc[bcol], "重算盲索引")
	got := dst.mustInvoke(t, adminUser, "customer", "get", `{"id":"`+encID+`"}`)
	assert.Equal(t, "13800000000", got["phone"])

	dOpp := dst.rowsOf(t, "opportunity")[opp.String()]
	require.NotNil(t, dOpp)
	assert.Equal(t, json.Number("12.34"), dOpp["total"])
	assert.Equal(t, c1.String(), dOpp["customer"])
	assert.Equal(t, "OPP-2026-0007", dOpp["code"])
	assert.Equal(t, "2026-12-31", dOpp["close_date"])
	assert.NotNil(t, dst.rowsOf(t, "deal_line")[line.String()])
	var next, links int64
	dst.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM app_`+dst.key+`.m2m_deal_contacts`).Scan(&links); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT next_value FROM app_`+dst.key+`_sys.counter WHERE field_id = 'fld_01JF8Z6X3T8ZK4MNT9Q2W7E009' AND scope_key = '2026'`).Scan(&next)
	})
	assert.EqualValues(t, 7, next, "恢复自动编号计数器")
	assert.EqualValues(t, 2, links, "恢复 multiref 中间表")

	// 已有数据的应用拒绝导入（整体回滚，不留部分数据）。
	err = importAll(dst)
	require.Error(t, err)
	assert.Equal(t, contract.CodeConflict, codeOf(err))
}

// 自引用与前向引用：可空的引用列先写 NULL，全部行写入后再回填。
func TestAppBundleTablesDeferredRefs(t *testing.T) {
	ctx := context.Background()
	src := newTestEnv(t)
	src.svc.d.Migrator = src.env.Migrator
	c1 := src.seed(t, "customer", adminUser, rec{"name": "甲"})
	opp := src.seed(t, "opportunity", adminUser, rec{"name": "商机", "customer": c1})
	tables := exportAll(t, src)

	dst := newTestEnv(t)
	dst.svc.d.Migrator = dst.env.Migrator
	// 故意先导入 opportunity（引用尚未导入的 customer）。
	var rev []exportedTable
	for _, x := range tables {
		if x.t.Name == "opportunity" {
			rev = append([]exportedTable{x}, rev...)
		} else {
			rev = append(rev, x)
		}
	}
	err := dst.svc.ImportTables(ctx, dst.app, ImportOptions{}, func(ctx context.Context, im *Importer) error {
		for _, x := range rev {
			if err := im.Table(ctx, x.t, bytes.NewReader(x.buf.Bytes())); err != nil {
				return err
			}
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, c1.String(), dst.rowsOf(t, "opportunity")[opp.String()]["customer"])
}

func TestBundleTablesOrder(t *testing.T) {
	app := testModel("crm")
	ts, err := BundleTables(app)
	require.NoError(t, err)
	var names []string
	for _, x := range ts {
		names = append(names, x.Kind+":"+x.Name)
	}
	assert.Equal(t, []string{"table:customer", "table:opportunity", "table:deal", "table:deal_line", "m2m:contacts", "counter:counter"}, names)
}

// RecordIDs 按 ID 顺序分页返回对象的全部记录 ID（含回收站中的记录），供导入后重建检索索引。
func TestRecordIDs(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)
	e.svc.d.Migrator = e.env.Migrator
	a := e.seed(t, "customer", adminUser, rec{"name": "甲"})
	b := e.seed(t, "customer", adminUser, rec{"name": "乙"})
	c := e.seed(t, "customer", adminUser, rec{"name": "丙", "deleted_at": time.Now(), "deleted_by": adminUser})
	want := []uuid.UUID{a, b, c}
	slices.SortFunc(want, func(x, y uuid.UUID) int { return bytes.Compare(x[:], y[:]) })
	oid := e.app.Object("customer").ID

	page1, err := e.svc.RecordIDs(ctx, e.app, oid, uuid.Nil, 2)
	require.NoError(t, err)
	assert.Equal(t, want[:2], page1)
	page2, err := e.svc.RecordIDs(ctx, e.app, oid, page1[1], 2)
	require.NoError(t, err)
	assert.Equal(t, want[2:], page2)
	_, err = e.svc.RecordIDs(ctx, e.app, "obj_nosuch", uuid.Nil, 2)
	require.Error(t, err)
}

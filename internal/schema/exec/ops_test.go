package exec

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 第 6.6.2 节操作表中 M1 子集之外的操作。v1 → v2 同时包含：改名（对象、字段）、新增 NOT NULL（回填）、删除 NOT NULL、
// 删除默认值、修改默认值、删除字段与对象（回收站）、删除中间表、无损类型变更（小数精度、date → datetime）、
// text → enum、删除 multienum 选项（映射）、新增外键（已有列，引用改名中的表）。
const (
	fNote = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E405"
	fBorn = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E406"
	fVIP  = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E407"
	fTags = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E408"
	fOld  = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E409"
	fBud  = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E40A"
)

var (
	custExtra = "      phone: {type: string, title: 电话, default: x, x-zeokeel-id: " + st.CustPhoneID + "}\n" +
		"      note: {type: string, title: 备注, x-zeokeel-id: " + fNote + "}\n" +
		"      born: {type: string, format: date, title: 生日, x-zeokeel-id: " + fBorn + "}\n" +
		"      vip: {type: string, title: VIP, default: n, x-zeokeel-db: {notNull: true}, x-zeokeel-id: " + fVIP + "}\n" +
		"      tags: {type: array, title: 标签, x-zeokeel-type: multienum, items: {type: string, enum: [a, b, c]}, x-zeokeel-id: " + fTags + "}\n" +
		"      old: {type: string, title: 旧, x-zeokeel-id: " + fOld + "}\n" +
		"      buddy: {type: string, format: uuid, title: 伙伴, x-zeokeel-ref: {object: customer}, x-zeokeel-id: " + fBud + "}\n"
	projectSrc = `apiVersion: paas.example.com/v1
kind: Object
metadata: {name: project, id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E501, title: 项目}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E502}
      customers: {type: array, title: 客户, x-zeokeel-type: multiref, items: {type: string, format: uuid}, x-zeokeel-ref: {object: customer}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E505}
`
	richV1 = st.Join(st.Application, st.Customer+custExtra, st.Opportunity, projectSrc)
	richV2 = func() string {
		c := st.Customer + custExtra
		c = strings.Replace(c, "      level:\n", "      grade:\n", 1)
		c = strings.Replace(c, "title: 电话, default: x,", "title: 电话, default: x, x-zeokeel-db: {notNull: true},", 1)
		c = strings.Replace(c, "title: 备注,", "title: 备注, enum: [a, b],", 1)
		c = strings.Replace(c, "format: date, title: 生日", "format: date-time, title: 生日", 1)
		c = strings.Replace(c, "default: n, x-zeokeel-db: {notNull: true}, ", "", 1)
		c = strings.Replace(c, "enum: [a, b, c]", "enum: [a, b]", 1)
		c = strings.Replace(c, "      old: {type: string, title: 旧, x-zeokeel-id: "+fOld+"}\n", "", 1)
		c = strings.Replace(c, "x-zeokeel-ref: {object: customer}, x-zeokeel-id: "+fBud, "x-zeokeel-ref: {object: deal}, x-zeokeel-id: "+fBud, 1)
		o := strings.Replace(st.Opportunity, "name: opportunity\n", "name: deal\n", 1)
		o = strings.Replace(o, "x-zeokeel-type: money,", "x-zeokeel-type: money, x-zeokeel-precision: 20,", 1)
		o = strings.Replace(o, "default: 1,", "default: 2,", 1)
		return st.Join(st.Application, c, o)
	}()
	richOpts = plan.Options{EnumMappings: map[string]map[string]*string{fTags: {"c": ptr("a")}}}
)

func ptr(s string) *string { return &s }

// seedRich 写入 v1 的测试数据，返回客户 ID。
func (a *testApp) seedRich() []uuid.UUID {
	a.t.Helper()
	now := time.Now()
	var ids []uuid.UUID
	for i, row := range []struct {
		phone any
		tags  []string
	}{{nil, []string{"a", "c"}}, {"p1", []string{"c", "b"}}, {nil, nil}} {
		id := uuid.Must(uuid.NewV7())
		ids = append(ids, id)
		a.exec(`INSERT INTO `+a.names.Schema+`.customer (id, created_at, created_by, updated_at, updated_by, name, phone, note, born, tags, old)
VALUES ($1, $2, $3, $2, $3, $4, $5, 'a', '2026-01-02', $6, 'zzz')`, id, now, a.actor, "c"+string(rune('0'+i)), row.phone, row.tags)
	}
	a.exec(`UPDATE `+a.names.Schema+`.customer SET phone = NULL WHERE id = $1`, ids[0])
	a.exec(`INSERT INTO `+a.names.Schema+`.opportunity (created_at, created_by, updated_at, updated_by, name, customer) VALUES ($1, $2, $1, $2, 'o', $3)`,
		now, a.actor, ids[0])
	return ids
}

func (a *testApp) publishWith(src string, opts plan.Options) *plan.Plan {
	a.t.Helper()
	id, p := a.prepare(src, opts)
	if err := a.ex.Run(context.Background(), a.key, id); err != nil {
		a.t.Fatalf("执行迁移: %v\n%s", err, p.Text())
	}
	a.assertMatches()
	return p
}

func (a *testApp) scalar(sql string, dest any, args ...any) {
	a.t.Helper()
	a.rw(func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, sql, args...).Scan(dest) })
}

func TestExecStorageOps(t *testing.T) {
	a := newTestApp(t)
	a.publish(richV1)
	ids := a.seedRich()
	p := a.publishWith(richV2, richOpts)
	if p.Risk != plan.RiskHigh {
		t.Fatalf("风险 = %s", p.Risk)
	}
	s := a.names.Schema
	var n int
	a.scalar(`SELECT count(*) FROM `+s+`.customer WHERE phone IS NULL`, &n)
	if n != 0 {
		t.Fatal("NOT NULL 回填后不应有空值")
	}
	var tags []string
	a.scalar(`SELECT tags FROM `+s+`.customer WHERE id = $1`, &tags, ids[0])
	if strings.Join(tags, ",") != "a" {
		t.Fatalf("multienum 映射并去重后 = %v", tags)
	}
	a.scalar(`SELECT tags FROM `+s+`.customer WHERE id = $1`, &tags, ids[1])
	if strings.Join(tags, ",") != "a,b" {
		t.Fatalf("multienum 映射后 = %v", tags)
	}
	var born time.Time
	a.scalar(`SELECT born FROM `+s+`.customer WHERE id = $1`, &born, ids[0])
	if !born.Equal(time.Date(2026, 1, 1, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("date → datetime 按应用时区: %v", born)
	}
	var old string
	a.scalar(`SELECT _trash_t9q2w7e409 FROM `+s+`.customer WHERE id = $1`, &old, ids[0])
	if old != "zzz" {
		t.Fatal("删除的字段数据应保留在回收站列中")
	}
	a.scalar(`SELECT count(*) FROM `+s+`.deal`, &n)
	if n != 1 {
		t.Fatal("改名后数据应保留")
	}
	// 回收站登记：字段、对象、中间表、备份。
	rows := map[string]int{}
	a.rw(func(ctx context.Context, tx pgx.Tx) error {
		r, err := tx.Query(ctx, `SELECT kind || ':' || original_name FROM `+a.names.SysSchema+`.trash WHERE status = 'trashed' AND deleted_by = $1
		   AND purge_after > now() + interval '29 days'`, a.actor)
		if err != nil {
			return err
		}
		ks, err := pgx.CollectRows(r, pgx.RowTo[string])
		for _, k := range ks {
			rows[strings.SplitN(k, ":", 2)[0]]++
			rows[k]++
		}
		return err
	})
	if rows["column:old"] != 1 || rows["table:project"] != 1 || rows["table"] != 2 || rows["backup"] == 0 {
		t.Fatalf("回收站登记 = %v", rows)
	}
	a.scalar(`SELECT count(*) FROM pg_tables WHERE schemaname = $1`, &n, a.names.TrashSchema)
	if n < 3 {
		t.Fatalf("回收站 schema 中的表 = %d", n)
	}
	// contract 删除了过渡触发器与函数。
	a.scalar(`SELECT count(*) FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid JOIN pg_namespace ns ON ns.oid = c.relnamespace
	   WHERE ns.nspname = $1 AND NOT tg.tgisinternal`, &n, s)
	if n != 0 {
		t.Fatal("过渡触发器应已删除")
	}
	a.scalar(`SELECT count(*) FROM pg_proc pr JOIN pg_namespace ns ON ns.oid = pr.pronamespace WHERE ns.nspname = $1 AND pr.proname LIKE 'tg\_%'`, &n, a.names.SysSchema)
	if n != 0 {
		t.Fatal("过渡触发器函数应已删除")
	}
	// 别名：旧表名与旧列名在别名期内保留在快照中。
	m, _ := a.current()
	deal := m.Tables[st.OppID]
	if len(deal.Aliases) != 1 || deal.Aliases[0].Name != "opportunity" {
		t.Fatalf("表别名 = %+v", deal.Aliases)
	}
	if c := m.Tables[st.CustomerID].ColumnByField(st.CustLevelID); c.Name != "grade" || len(c.Aliases) != 1 || c.Aliases[0].Name != "level" {
		t.Fatalf("列别名 = %+v", c)
	}
	if mig := a.migration(p.MigrationID); mig != nil && mig.Status != "completed" {
		t.Fatalf("迁移状态 = %s", mig.Status)
	}
}

// 有损类型变更：选择中止时预检报告失败行数并阻止；选择置空时失败的行为 NULL（第 6.6.2、6.6.4 节）。
func TestLossyTypeChange(t *testing.T) {
	a := newTestApp(t)
	v1 := st.Join(st.Application, st.Customer+"      note: {type: string, title: 备注, x-zeokeel-id: "+fNote+"}\n")
	a.publish(v1)
	now := time.Now()
	for _, v := range []string{"12", "x", "7"} {
		a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name, note) VALUES ($1, $2, $1, $2, 'n', $3)`, now, a.actor, v)
	}
	v2 := strings.Replace(v1, "note: {type: string,", "note: {type: integer,", 1)
	using := map[string]string{fNote: `"note"`}
	id, _ := a.prepare(v2, plan.Options{Using: using})
	err := a.ex.Run(context.Background(), a.key, id)
	if err == nil || !strings.Contains(err.Error(), "转换失败") || !strings.Contains(err.Error(), "1 行") {
		t.Fatalf("应预检失败并报告行数: %v", err)
	}
	// 中止该迁移后选择置空重新发布。
	a.exec(`UPDATE `+a.names.SysSchema+`.migration SET status = 'aborted' WHERE id = $1`, id)
	a.exec(`UPDATE ` + a.names.SysSchema + `.current_state SET open_migration_id = NULL`)
	a.exec(`UPDATE ` + a.names.SysSchema + `.dsl_version SET status = 'discarded' WHERE status = 'draft'`)
	a.publishWith(v2, plan.Options{Using: using, LossyChoices: map[string]string{fNote: plan.LossyNull}})
	var sum, nulls int
	a.scalar(`SELECT coalesce(sum(note), 0) FROM `+a.names.Schema+`.customer`, &sum)
	a.scalar(`SELECT count(*) FROM `+a.names.Schema+`.customer WHERE note IS NULL`, &nulls)
	if sum != 19 || nulls != 1 {
		t.Fatalf("sum = %d nulls = %d", sum, nulls)
	}
}

// 新增 NOT NULL 且没有默认值：存在空值时预检阻止；修正数据后续跑完成（第 6.6.4 节）。
func TestNotNullWithoutDefaultPreflight(t *testing.T) {
	a := newTestApp(t)
	v1 := st.Join(st.Application, st.Customer+"      note: {type: string, title: 备注, x-zeokeel-id: "+fNote+"}\n")
	a.publish(v1)
	a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name) VALUES ($1, $2, $1, $2, 'n')`, time.Now(), a.actor)
	v2 := strings.Replace(v1, "title: 备注,", "title: 备注, x-zeokeel-db: {notNull: true},", 1)
	id, _ := a.prepare(v2, plan.Options{})
	if err := a.ex.Run(context.Background(), a.key, id); err == nil || !strings.Contains(err.Error(), "空值") {
		t.Fatalf("应预检失败: %v", err)
	}
	a.exec(`UPDATE ` + a.names.Schema + `.customer SET note = 'ok'`)
	if err := a.ex.Run(context.Background(), a.key, id); err != nil {
		t.Fatal(err)
	}
	a.assertMatches()
}

// 删除枚举选项未给出映射：存在被删除的值时预检阻止（第 6.6.4 节）；没有这样的值时直接发布。
func TestRemoveEnumUnmapped(t *testing.T) {
	a := newTestApp(t)
	v1 := st.Join(st.Application, st.Customer, st.Opportunity)
	a.publish(v1)
	now := time.Now()
	cid := uuid.Must(uuid.NewV7())
	a.exec(`INSERT INTO `+a.names.Schema+`.customer (id, created_at, created_by, updated_at, updated_by, name) VALUES ($3, $1, $2, $1, $2, 'c')`, now, a.actor, cid)
	a.exec(`INSERT INTO `+a.names.Schema+`.opportunity (created_at, created_by, updated_at, updated_by, name, customer, stage) VALUES ($1, $2, $1, $2, 'x', $3, 'lost')`,
		now, a.actor, cid)
	id, _ := a.prepare(strings.Replace(v1, "enum: [lead, won, lost]", "enum: [lead, won]", 1), plan.Options{})
	if err := a.ex.Run(context.Background(), a.key, id); err == nil || !strings.Contains(err.Error(), "未给出映射") {
		t.Fatalf("应预检失败: %v", err)
	}
	a.exec(`UPDATE ` + a.names.Schema + `.opportunity SET stage = 'won'`)
	if err := a.ex.Run(context.Background(), a.key, id); err != nil {
		t.Fatal(err)
	}
	a.assertMatches()
}

// fakeCalc 是测试用的计算字段回填器：把 score 设为 name 的长度。
type fakeCalc struct{ calls int }

var _ Calculator = (*fakeCalc)(nil)

func (f *fakeCalc) Recalc(ctx context.Context, tx pgx.Tx, app, table, objectID string, calcRev int, ids []uuid.UUID) error {
	f.calls++
	if objectID != st.CustomerID {
		return fmt.Errorf("objectID = %s", objectID)
	}
	_, err := tx.Exec(ctx, `UPDATE `+pgx.Identifier{"app_" + app, table}.Sanitize()+` SET score = char_length(name), _calc_rev = $2
 WHERE id = ANY ($1)`, ids, calcRev)
	return err
}

// 计算字段发布后回填（第 6.11.1 节）：分批调用回填器推进 _calc_rev，全部完成且各实例已加载新快照后列变为 active（新快照，不发布 DSL）。
func TestCalcBackfill(t *testing.T) {
	a := newTestApp(t)
	a.publish(base)
	for i := 0; i < 7; i++ {
		a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name) VALUES ($1, $2, $1, $2, 'abc')`, time.Now(), a.actor)
	}
	calc := &fakeCalc{}
	a.ex.Calc = calc
	a.ex.BackfillBatch = 3
	a.ex.BackfillSleep = time.Millisecond
	loadedCalls := 0
	a.ex.InstancesLoaded = func(ctx context.Context, app string, snap int64) (bool, error) {
		loadedCalls++
		return loadedCalls > 1, nil // 第一次：有实例尚未加载新快照
	}
	a.ex.InstanceWait = time.Millisecond
	v2 := base + "      score: {type: integer, title: 分, readOnly: true, x-zeokeel-formula: \"1\", x-zeokeel-id: " + st.CustPhoneID + "}\n"
	id, _ := a.prepare(v2, plan.Options{})
	if err := a.ex.Run(context.Background(), a.key, id); err != nil {
		t.Fatal(err)
	}
	var n int
	a.scalar(`SELECT count(*) FROM `+a.names.Schema+`.customer WHERE score = 3 AND _calc_rev = 1`, &n)
	if n != 7 || calc.calls < 3 || loadedCalls < 2 {
		t.Fatalf("回填行 = %d calls = %d loaded = %d", n, calc.calls, loadedCalls)
	}
	s := a.state()
	if s.SnapshotNo != 3 || *s.PublishedVersionNo != 2 {
		t.Fatalf("回填完成应写入新快照但不发布 DSL: %+v", s)
	}
	m, _ := a.current()
	if c := m.Tables[st.CustomerID].ColumnByField(st.CustPhoneID); c.Transition != physical.TransitionActive || m.Tables[st.CustomerID].CalcRev != 1 {
		t.Fatalf("列 = %+v", c)
	}
	var reason string
	a.scalar(`SELECT reason FROM `+a.names.SysSchema+`.schema_snapshot WHERE snapshot_no = 3`, &reason)
	if reason != "backfill_done" {
		t.Fatal(reason)
	}
	steps := a.steps(id)
	// 进度含总行数（表行数估计；未分析的表精确计数），供迁移进度页显示 rows / total。
	if last := steps[len(steps)-1]; last.Kind != plan.StepBackfillCalc || !strings.Contains(string(last.Progress), `"done": true`) ||
		!strings.Contains(string(last.Progress), `"total": 7`) {
		t.Fatalf("回填步骤进度 = %s", last.Progress)
	}
	// 没有配置回填器：失败并说明原因。
	b := newTestApp(t)
	b.publish(base)
	id, _ = b.prepare(v2, plan.Options{})
	if err := b.ex.Run(context.Background(), b.key, id); err == nil || !strings.Contains(err.Error(), "回填器") {
		t.Fatalf("应报告缺少回填器: %v", err)
	}
}

// rollupCalc 是测试用的回填器：对每行调用两个汇总函数并推进 _calc_rev（以 migrator 执行，函数属主可执行）。
type rollupCalc struct{}

func (rollupCalc) Recalc(ctx context.Context, tx pgx.Tx, app, table, objectID string, calcRev int, ids []uuid.UUID) error {
	for _, fid := range []string{st.CustOppTotalID, st.CustOppCountID} {
		fn, _ := naming.RollupFunctionName(objectID, fid)
		for _, id := range ids {
			if _, err := tx.Exec(ctx, `SELECT `+pgx.Identifier{"app_" + app + "_sys", fn}.Sanitize()+`($1)`, id); err != nil {
				return err
			}
		}
	}
	_, err := tx.Exec(ctx, `UPDATE `+pgx.Identifier{"app_" + app, table}.Sanitize()+` SET _calc_rev = $2 WHERE id = ANY ($1)`, ids, calcRev)
	return err
}

// 汇总函数由迁移生成（第 6.3、7.7 节）：新增汇总字段在 switch 中创建函数（属主 migrator、SECURITY DEFINER、只有 rw 可执行），
// 结构与快照一致；删除汇总字段时删除函数。
func TestRollupFunctionsMigrated(t *testing.T) {
	a := newTestApp(t)
	plain := st.Join(st.Application, st.Customer, st.Opportunity)
	a.publish(plain)
	cid := uuid.Must(uuid.NewV7())
	now := time.Now()
	a.exec(`INSERT INTO `+a.names.Schema+`.customer (id, created_at, created_by, updated_at, updated_by, name) VALUES ($3, $1, $2, $1, $2, 'c')`, now, a.actor, cid)
	for _, s := range []string{"won", "won", "lost"} {
		a.exec(`INSERT INTO `+a.names.Schema+`.opportunity (created_at, created_by, updated_at, updated_by, name, customer, stage, amount)
VALUES ($1, $2, $1, $2, $4, $3, $4, 10)`, now, a.actor, cid, s+uuid.NewString()[:4])
	}
	a.exec(`UPDATE ` + a.names.Schema + `.opportunity SET stage = 'won' WHERE name LIKE 'won%'`)
	a.ex.Calc = rollupCalc{}
	a.ex.InstancesLoaded = func(context.Context, string, int64) (bool, error) { return true, nil }
	a.publish(st.Join(st.Application, st.CustomerRollups(), st.Opportunity))
	var total string
	var count int
	a.queryRow(`SELECT opp_total::text, opp_count FROM `+a.names.Schema+`.customer`, []any{&total, &count})
	if total != "20.00" || count != 3 {
		t.Fatalf("汇总 = %s / %d", total, count)
	}
	fn, _ := naming.RollupFunctionName(st.CustomerID, st.CustOppTotalID)
	var owner string
	var definer, rwExec, pubExec bool
	a.queryRow(`SELECT pg_get_userbyid(p.proowner), p.prosecdef, has_function_privilege($2, p.oid, 'EXECUTE'), has_function_privilege('public', p.oid, 'EXECUTE')
  FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1 AND p.proname = $3`, []any{&owner, &definer, &rwExec, &pubExec},
		a.names.SysSchema, a.names.RWRole, fn)
	if owner != a.names.MigratorRole || !definer || !rwExec || pubExec {
		t.Fatalf("函数属主 = %s definer = %v rw = %v public = %v", owner, definer, rwExec, pubExec)
	}
	a.publish(plain)
	var n int
	a.queryRow(`SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1 AND p.proname LIKE 'rollup%'`, []any{&n}, a.names.SysSchema)
	if n != 0 {
		t.Fatalf("删除汇总字段后函数仍有 %d 个", n)
	}
}

// queryRow 以应用 migrator（BYPASSRLS）读取一行。
func (a *testApp) queryRow(sql string, dest []any, args ...any) {
	a.t.Helper()
	err := store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.MigratorRole},
		func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, sql, args...).Scan(dest...) })
	if err != nil {
		a.t.Fatal(err)
	}
}

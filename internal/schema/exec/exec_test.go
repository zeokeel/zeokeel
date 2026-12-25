package exec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
)

var (
	base    = st.Join(st.Application, st.Customer)
	withOpp = st.Join(st.Application, st.Customer, st.Opportunity)
)

func TestRunPublishesAndNotifies(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	ln, err := pgx.Connect(ctx, a.env.RuntimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close(ctx)
	if _, err := ln.Exec(ctx, "LISTEN "+store.ChannelEvents); err != nil {
		t.Fatal(err)
	}

	id, _ := a.prepare(base, plan.Options{})
	if err := a.ex.Run(ctx, a.key, id); err != nil {
		t.Fatal(err)
	}
	a.assertMatches()
	s := a.state()
	if s.SnapshotNo != 1 || s.PublishedVersionNo == nil || *s.PublishedVersionNo != 1 || s.OpenMigrationID != nil || s.FencingToken != 1 {
		t.Fatalf("状态 = %+v", s)
	}
	m := a.migration(id)
	if m.Status != "completed" || m.ToVersionNo == nil || *m.ToVersionNo != 1 || m.ToSnapshotNo == nil || *m.ToSnapshotNo != 1 ||
		m.StartedAt == nil || m.FinishedAt == nil || m.FencingToken == nil {
		t.Fatalf("迁移 = %+v", m)
	}
	for _, s := range a.steps(id) {
		if s.Status != "done" {
			t.Fatalf("步骤未完成: %+v", s)
		}
	}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	n, err := ln.WaitForNotification(wctx)
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := store.DecodeEvent(n.Payload)
	if ev.Type != store.EventDSLPublished || ev.App != a.key || ev.Snapshot != 1 {
		t.Fatalf("通知 = %+v", ev)
	}

	// 已完成的迁移重新运行：无操作。
	if err := a.ex.Run(ctx, a.key, id); err != nil {
		t.Fatal(err)
	}
	if s2 := a.state(); s2.SnapshotNo != 1 {
		t.Fatalf("重复运行不应改变状态: %+v", s2)
	}

	// 第二个版本：发布后原版本变为 superseded。
	a.publish(withOpp)
	a.rw(func(ctx context.Context, tx pgx.Tx) error {
		var statuses []string
		rows, err := tx.Query(ctx, `SELECT status FROM `+a.names.SysSchema+`.dsl_version ORDER BY version_no`)
		if err != nil {
			return err
		}
		statuses, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if strings.Join(statuses, ",") != "superseded,published" {
			t.Errorf("版本状态 = %v", statuses)
		}
		return nil
	})
}

// TestRoundTripRandom：随机生成 DSL 变更序列（新增字段 / 对象 / 索引、字段改名、删除、默认值、notNull、
// 无损类型变更、枚举选项增删），每次执行后 introspect 与快照完全一致（第 17.2 节第 2 条，a.publish 内断言）。
func TestRoundTripRandom(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed = %d", seed)
	r := rand.New(rand.NewPCG(seed, 1))
	a := newTestApp(t)
	a.publish(base)
	// 每种类型的定义序列：change 操作把字段推进到下一个定义（默认值、notNull、无损类型变更、枚举选项）。
	types := [][]string{
		{"type: string, title: 文本", "type: string, title: 文本, default: z", "type: string, title: 文本"},
		{"type: integer, title: 整数, default: 3", "type: integer, title: 整数, default: 5",
			"type: string, title: 整数, x-zeokeel-type: decimal, x-zeokeel-precision: 24, x-zeokeel-scale: 2"},
		{"type: string, title: 金额, x-zeokeel-type: money"},
		{"type: string, title: 小数, x-zeokeel-type: decimal, x-zeokeel-precision: 12, x-zeokeel-scale: 4",
			"type: string, title: 小数, x-zeokeel-type: decimal, x-zeokeel-precision: 16, x-zeokeel-scale: 4"},
		{"type: string, format: date, title: 日期", "type: string, format: date-time, title: 日期"},
		{"type: boolean, title: 布尔, default: false", "type: boolean, title: 布尔, default: false, x-zeokeel-db: {notNull: true}",
			"type: boolean, title: 布尔"},
		{"type: string, title: 枚举, enum: [a, b], default: a", "type: string, title: 枚举, enum: [a, b, c], default: b",
			"type: string, title: 枚举, enum: [a, c], default: a"},
		{"type: string, format: uuid, title: 人员, x-zeokeel-type: user", "type: string, format: uuid, title: 人员, x-zeokeel-type: user, default: $me"},
		{"type: string, format: uuid, title: 关联, x-zeokeel-ref: {object: customer}"},
		{"type: string, title: 必填, default: x, x-zeokeel-db: {notNull: true}", "type: string, title: 必填, default: x",
			"type: string, title: 必填, default: y, x-zeokeel-db: {notNull: true}"},
	}
	type field struct {
		id, name string
		ty, ver  int
	}
	type index struct {
		id, field string // field 为字段稳定 ID
		unique    bool
	}
	var fields []*field
	var indexes []index
	extra := "" // 新增对象的文档
	render := func() string {
		c := st.Customer
		for _, f := range fields {
			c += fmt.Sprintf("      %s: {x-zeokeel-id: %s, %s}\n", f.name, f.id, types[f.ty][f.ver])
		}
		src := st.Join(st.Application, c) + extra
		for _, ix := range indexes {
			for _, f := range fields {
				if f.id == ix.field {
					src = addCustomerIndex(src, ix.id, f.name, ix.unique)
				}
			}
		}
		return src
	}
	pick := func() *field { return fields[r.IntN(len(fields))] }
	kinds := map[string]int{}
	for step := 0; step < 12; step++ {
		op := r.IntN(7)
		if len(fields) == 0 {
			op = 0
		}
		switch op {
		case 0: // 新增字段
			fields = append(fields, &field{id: fid(step), name: fmt.Sprintf("f%d", step), ty: r.IntN(len(types))})
			kinds["add_field"]++
		case 1: // 新对象
			extra += "---\n" + fmt.Sprintf(`apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: o%d, id: obj_01JF8Z6X3T8ZK4MNT9Q2W7F%03d, title: 对象%d}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7F%03d}
      cust: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7G%03d}
  indexes:
    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7F%03d, fields: [name, cust]}
`, step, step, step, step, step, step)
			kinds["add_object"]++
		case 2: // 新增索引（CIC）
			indexes = append(indexes, index{id: fmt.Sprintf("idx_01JF8Z6X3T8ZK4MNT9Q2W7H%03d", step), field: pick().id, unique: r.IntN(2) == 0})
			kinds["add_index"]++
		case 3: // 改名
			pick().name = fmt.Sprintf("r%d", step)
			kinds["rename"]++
		case 4: // 删除（进入回收站），连同其索引
			f := pick()
			var keep []*field
			for _, x := range fields {
				if x != f {
					keep = append(keep, x)
				}
			}
			fields = keep
			var ki []index
			for _, ix := range indexes {
				if ix.field != f.id {
					ki = append(ki, ix)
				}
			}
			indexes = ki
			kinds["drop"]++
		default: // 默认值 / notNull / 类型 / 枚举选项变更
			f := pick()
			if f.ver+1 < len(types[f.ty]) {
				f.ver++
				kinds["change"]++
			}
		}
		p := a.publish(render())
		if !p.Supported() || len(p.Blocked) > 0 {
			t.Fatalf("随机序列只应包含可执行的操作:\n%s", p.Text())
		}
	}
	t.Logf("操作分布 = %v", kinds)
}

func fid(step int) string { return fmt.Sprintf("fld_01JF8Z6X3T8ZK4MNT9Q2W7E%03d", 500+step) }

// addCustomerIndex 在 customer 对象上追加一个索引（Customer 夹具没有 indexes 键时先加上）。
func addCustomerIndex(src, id, field string, unique bool) string {
	line := fmt.Sprintf("    - {id: %s, fields: [%s], unique: %v}\n", id, field, unique)
	parts := strings.SplitN(src, "---\n", 3) // [Application, Customer, 其余]
	c := parts[1]
	if !strings.Contains(c, "  indexes:\n") {
		c = strings.Replace(c, "  schema:\n", "  indexes:\n"+line+"  schema:\n", 1)
	} else {
		c = strings.Replace(c, "  indexes:\n", "  indexes:\n"+line, 1)
	}
	parts[1] = c
	return strings.Join(parts, "---\n")
}

// TestInterruptRecovery：在每个步骤之前、之中（事务提交前）、之后注入失败，重新运行后结果与无中断时一致（第 17.2 节第 3 条）。
func TestInterruptRecovery(t *testing.T) {
	v2 := st.Join(addCustomerIndex(st.Join(st.Application, st.Customer+"      phone: {type: string, title: 电话, x-zeokeel-id: "+st.CustPhoneID+"}\n"),
		st.OppIdxID, "phone", false), st.Opportunity)
	v2 = strings.Replace(v2, "idx_01JF8Z6X3T8ZK4MNT9Q2W7E420, fields: [customer, stage]", "idx_01JF8Z6X3T8ZK4MNT9Q2W7E422, fields: [customer, stage]", 1)
	// 先算出步骤数。
	probe := newTestApp(t)
	probe.publish(base)
	_, p := probe.prepare(v2, plan.Options{})
	if len(p.Steps) < 5 {
		t.Fatalf("计划步骤太少:\n%s", p.Text())
	}
	for _, s := range p.Steps {
		for _, point := range []string{"before", "in", "after"} {
			t.Run(fmt.Sprintf("%d_%s_%s", s.Seq, s.Kind, point), func(t *testing.T) {
				a := newTestApp(t)
				a.publish(base)
				id, _ := a.prepare(v2, plan.Options{})
				fired := false
				a.ex.failpoint = func(pt string, seq int) error {
					if !fired && pt == point && seq == s.Seq {
						fired = true
						return errInjected
					}
					return nil
				}
				err := a.ex.Run(context.Background(), a.key, id)
				if !fired {
					t.Skip("该位置不适用于此步骤")
				}
				if !errors.Is(err, errInjected) {
					t.Fatalf("应返回注入的失败: %v", err)
				}
				if m := a.migration(id); point == "after" && s.Seq == len(p.Steps) {
					// 最后一步完成后迁移已结束：中断不影响结果，续跑为无操作。
					if m.Status != "completed" {
						t.Fatalf("最后一步完成后迁移状态 = %s", m.Status)
					}
				} else if m.Status != "failed" || m.Error == nil {
					t.Fatalf("失败后迁移状态 = %s", m.Status)
				}
				if st := a.state(); s.Seq != len(p.Steps) && (st.OpenMigrationID == nil || *st.OpenMigrationID != id) {
					t.Fatalf("失败后保留迁移权: %+v", st)
				}
				if err := a.ex.Run(context.Background(), a.key, id); err != nil {
					t.Fatalf("续跑: %v", err)
				}
				if m := a.migration(id); m.Status != "completed" {
					t.Fatalf("续跑后迁移状态 = %s", m.Status)
				}
				if st := a.state(); st.SnapshotNo != 2 || *st.PublishedVersionNo != 2 || st.OpenMigrationID != nil {
					t.Fatalf("续跑后状态 = %+v", st)
				}
				a.assertMatches()
			})
		}
	}
}

func TestUniqueIndexPreflightAndInvalidIndex(t *testing.T) {
	a := newTestApp(t)
	a.publish(base)
	now := time.Now()
	for i := 0; i < 2; i++ {
		a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name) VALUES ($1, $2, $1, $2, 'dup')`,
			now, a.actor)
	}
	v2 := addCustomerIndex(base, st.OppUniqIdxID, "name", true)
	id, _ := a.prepare(v2, plan.Options{})
	err := a.ex.Run(context.Background(), a.key, id)
	if err == nil || !strings.Contains(err.Error(), "重复") || !strings.Contains(err.Error(), "dup") {
		t.Fatalf("重复值预检应失败并列出样例: %v", err)
	}
	// 绕过预检时 CIC 失败留下的 INVALID 索引必须立即删除（第 6.8.1 节）。
	a.exec(`DELETE FROM ` + a.names.Schema + `.customer WHERE ctid = (SELECT max(ctid) FROM ` + a.names.Schema + `.customer)`)
	a.exec(`UPDATE ` + a.names.Schema + `.customer SET name = 'ok'`)
	if err := a.ex.Run(context.Background(), a.key, id); err != nil {
		t.Fatalf("修正数据后续跑: %v", err)
	}
	a.assertMatches()
}

func TestCICLeavesNoInvalidIndex(t *testing.T) {
	a := newTestApp(t)
	a.publish(base)
	now := time.Now()
	for i := 0; i < 2; i++ {
		a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name) VALUES ($1, $2, $1, $2, 'dup')`, now, a.actor)
	}
	v2 := addCustomerIndex(base, st.OppUniqIdxID, "name", true)
	id, _ := a.prepare(v2, plan.Options{})
	a.ex.failpoint = func(pt string, seq int) error { return nil }
	a.ex.skipPreflight = true
	err := a.ex.Run(context.Background(), a.key, id)
	if err == nil {
		t.Fatal("唯一索引 CIC 应失败")
	}
	var n int
	a.rw(func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
			WHERE s.nspname = $1 AND c.relname = 'ux_t9q2w7e401_t9q2w7e421'`, a.names.Schema).Scan(&n)
	})
	if n != 0 {
		t.Fatal("失败的 CIC 留下的 INVALID 索引应已删除")
	}
}

func TestLeaseConflictAndBaseChanged(t *testing.T) {
	a := newTestApp(t)
	a.publish(base)
	id1, _ := a.prepare(withOpp, plan.Options{})
	// 另一个迁移持有迁移权。
	a.exec(`UPDATE ` + a.names.SysSchema + `.current_state SET open_migration_id = 'mig_other'`)
	err := a.ex.Run(context.Background(), a.key, id1)
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeConflict || !strings.Contains(ce.Message, "mig_other") {
		t.Fatalf("应返回 已有迁移进行中: %v", err)
	}
	a.exec(`UPDATE ` + a.names.SysSchema + `.current_state SET open_migration_id = NULL`)

	// 草稿不再基于当前发布版本：中止。
	a.exec(`UPDATE ` + a.names.SysSchema + `.current_state SET published_version_no = 7`)
	err = a.ex.Run(context.Background(), a.key, id1)
	if err == nil || !strings.Contains(err.Error(), "重新生成") {
		t.Fatalf("基线变化应中止: %v", err)
	}
	if m := a.migration(id1); m.Status != "aborted" {
		t.Fatalf("状态 = %s", m.Status)
	}
	if s := a.state(); s.OpenMigrationID != nil {
		t.Fatalf("中止后应释放迁移权: %+v", s)
	}
}

func TestFencingStopsStaleExecutor(t *testing.T) {
	a := newTestApp(t)
	a.publish(base)
	id, _ := a.prepare(withOpp, plan.Options{})
	a.ex.failpoint = func(pt string, seq int) error {
		if pt == "before" && seq == 2 {
			// 模拟其他执行器接管：令牌变化。
			a.exec(`UPDATE ` + a.names.SysSchema + `.current_state SET fencing_token = fencing_token + 100`)
		}
		return nil
	}
	err := a.ex.Run(context.Background(), a.key, id)
	if err == nil || !strings.Contains(err.Error(), "迁移权") {
		t.Fatalf("令牌变化后应立即停止: %v", err)
	}
}

func TestLockTimeoutPauses(t *testing.T) {
	a := newTestApp(t)
	a.publish(base)
	a.ex.LockRetries = 2
	ctx := context.Background()
	holder, err := a.env.Migrator.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, "SET LOCAL ROLE "+a.names.MigratorRole); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, "LOCK TABLE "+a.names.Schema+".customer IN ACCESS SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	id, _ := a.prepare(base+"      phone: {type: string, title: 电话, x-zeokeel-id: "+st.CustPhoneID+"}\n", plan.Options{})
	err = a.ex.Run(ctx, a.key, id)
	if err == nil || !strings.Contains(err.Error(), "暂停") {
		t.Fatalf("获取锁失败应暂停: %v", err)
	}
	m := a.migration(id)
	if m.Status != "paused" || len(m.BlockedBy) == 0 {
		t.Fatalf("迁移 = %s blocked_by = %s", m.Status, m.BlockedBy)
	}
	var blocked []map[string]any
	_ = json.Unmarshal(m.BlockedBy, &blocked)
	if len(blocked) == 0 || blocked[0]["pid"] == nil {
		t.Fatalf("blocked_by 应记录阻塞会话: %s", m.BlockedBy)
	}
	_ = holder.Rollback(ctx)
	if err := a.ex.Run(ctx, a.key, id); err != nil {
		t.Fatalf("释放锁后续跑: %v", err)
	}
	a.assertMatches()
}

func TestUnsupportedPlanFails(t *testing.T) {
	a := newTestApp(t)
	a.publish(base)
	id, _ := a.prepare(base+"      phone: {type: string, title: 电话, x-zeokeel-id: "+st.CustPhoneID+"}\n", plan.Options{})
	// 模拟包含当前版本尚未支持的步骤的计划。
	a.exec(`UPDATE `+a.names.SysSchema+`.migration SET plan = jsonb_set(plan, '{steps,0,supported}', 'false') WHERE id = $1`, id)
	err := a.ex.Run(context.Background(), a.key, id)
	if err == nil || !strings.Contains(err.Error(), "尚未支持") || !strings.Contains(err.Error(), "add_column") {
		t.Fatalf("应返回明确错误: %v", err)
	}
	if m := a.migration(id); m.Status != "failed" {
		t.Fatalf("状态 = %s", m.Status)
	}
}

func TestEnqueuePayload(t *testing.T) {
	a := newTestApp(t)
	id, _ := a.prepare(base, plan.Options{})
	a.rw(func(ctx context.Context, tx pgx.Tx) error {
		if err := Enqueue(ctx, tx, a.key, id, &a.actor, time.Now()); err != nil {
			return err
		}
		return Enqueue(ctx, tx, a.key, id, &a.actor, time.Now()) // 去重
	})
	var payload []byte
	var n int
	err := store.InTx(context.Background(), a.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*), min(payload::text) FROM platform.job WHERE unique_key = $1 AND kind = $2 AND queue = 'maintenance'`,
			"migration.run:"+id, JobKind).Scan(&n, &payload)
	})
	if err != nil || n != 1 {
		t.Fatalf("任务 = %d %v", n, err)
	}
	pl, err := ParsePayload(payload)
	if err != nil || pl.App != a.key || pl.MigrationID != id {
		t.Fatalf("payload = %+v %v", pl, err)
	}
	if err := a.ex.HandleJob(context.Background(), payload); err != nil {
		t.Fatal(err)
	}
	if m := a.migration(id); m.Status != "completed" {
		t.Fatalf("任务执行后 = %s", m.Status)
	}
}

// 重建定义改变、名字不变的索引（ADR-535）：旧快照的索引不带 id，再发布同一份 DSL 时在临时名下建好新索引再换上；
// 换上之前旧索引一直存在；换上的语句执行后、状态写入前崩溃，续跑不会删掉已换上的新索引。
func TestIndexRebuildSwap(t *testing.T) {
	a := newTestApp(t)
	a.publish(withOpp)
	ix := "ix_t9q2w7e410_t9q2w7e420"
	// 模拟旧版本发布的应用：快照与数据库中的非唯一索引都不带 id
	a.exec(`UPDATE ` + a.names.SysSchema + `.schema_snapshot s SET model = jsonb_set(model, '{tables,` + st.OppID + `,indexes}',
  (SELECT jsonb_agg(CASE WHEN i->>'unique' = 'false' AND i->>'method' = 'btree' AND jsonb_array_length(i->'columns') > 1
     THEN jsonb_set(i, '{columns}', (i->'columns') - (jsonb_array_length(i->'columns') - 1)) ELSE i END ORDER BY o)
   FROM jsonb_array_elements(model->'tables'->'` + st.OppID + `'->'indexes') WITH ORDINALITY AS x(i, o)))
WHERE snapshot_no = (SELECT snapshot_no FROM ` + a.names.SysSchema + `.current_state)`)
	a.ownerExec(`DROP INDEX ` + a.names.Schema + `.` + ix + `; CREATE INDEX ` + ix + ` ON ` + a.names.Schema + `.opportunity (customer, stage)`)
	id, p := a.prepare(withOpp, plan.Options{})
	var swapSeq int
	for _, s := range p.Steps {
		if s.Kind == plan.StepSwapIndex && s.DoneCheck.Index == ix {
			swapSeq = s.Seq
		}
	}
	if swapSeq == 0 {
		t.Fatalf("计划应重建 %s:\n%s", ix, p.Text())
	}
	indexDef := func(name string) string {
		var def string
		a.rw(func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT coalesce((SELECT pg_get_indexdef(c.oid) FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
WHERE s.nspname = $1 AND c.relname = $2), '')`, a.names.Schema, name).Scan(&def)
		})
		return def
	}
	crashed := false
	a.ex.failpoint = func(pt string, seq int) error {
		if pt != "before" || seq != swapSeq || crashed {
			return nil
		}
		if d := indexDef(ix); !strings.Contains(d, "(customer, stage)") {
			t.Errorf("换上之前旧索引应仍在: %q", d)
		}
		if d := indexDef(plan.RebuildTempName(ix)); !strings.Contains(d, "(customer, stage, id)") {
			t.Errorf("新索引应已建在临时名下: %q", d)
		}
		// 模拟换上的语句已执行、状态尚未写入时崩溃
		crashed = true
		a.ownerExec(`DROP INDEX ` + a.names.Schema + `.` + ix + `; ALTER INDEX ` + a.names.Schema + `.` + plan.RebuildTempName(ix) + ` RENAME TO ` + ix)
		return errors.New("模拟崩溃")
	}
	if err := a.ex.Run(context.Background(), a.key, id); err == nil {
		t.Fatal("应在换上索引时中断")
	}
	a.ex.failpoint = nil
	if err := a.ex.Run(context.Background(), a.key, id); err != nil {
		t.Fatalf("续跑: %v", err)
	}
	if d := indexDef(ix); !strings.Contains(d, "(customer, stage, id)") {
		t.Fatalf("续跑后应是新索引: %q", d)
	}
	if d := indexDef(plan.RebuildTempName(ix)); d != "" {
		t.Fatalf("临时索引应已不存在: %q", d)
	}
	a.assertMatches()
}

// ownerExec 以应用 owner 执行 DDL（索引归 owner 所有）。
func (a *testApp) ownerExec(sql string) {
	a.t.Helper()
	err := store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.OwnerRole},
		func(ctx context.Context, tx pgx.Tx) error { _, err := tx.Exec(ctx, sql); return err })
	if err != nil {
		a.t.Fatal(err)
	}
}

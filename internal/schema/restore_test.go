package schema_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

func (a *svcApp) trashItem(kind string) schema.TrashItem {
	a.t.Helper()
	items, err := a.svc.ListTrash(context.Background(), a.key, "trashed")
	if err != nil {
		a.t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == kind {
			return it
		}
	}
	a.t.Fatalf("回收站中没有 %s：%+v", kind, items)
	return schema.TrashItem{}
}

func (a *svcApp) restore(id uuid.UUID) *schema.PublishResult {
	a.t.Helper()
	ctx := context.Background()
	res, err := a.svc.RestoreTrash(ctx, a.key, a.actor, id)
	if err != nil {
		a.t.Fatal(err)
	}
	if err := a.svc.RunMigration(ctx, a.key, res.MigrationID); err != nil {
		a.t.Fatal(err)
	}
	return res
}

func (a *svcApp) assertNoDrift() {
	a.t.Helper()
	d, err := a.svc.DriftCheck(context.Background(), a.key)
	if err != nil || d.Blocking {
		a.t.Fatalf("漂移: %v %s", err, d.Text)
	}
}

// trash.restore（P1，第 6.12、6.15 节）：恢复字段——作为一次迁移执行，改名回原名、按 removed_constraints 重建约束，
// 发布含该字段的新 DSL 版本；删除期间新增的行在该列为 NULL；登记置为 restored。
func TestRestoreColumn(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	withPhone := st.Join(st.Application, st.Customer+
		"      phone: {type: string, title: 电话, default: \"000\", x-zeokeel-db: {notNull: true}, x-zeokeel-id: "+st.CustPhoneID+"}\n")
	a.publish(withPhone, schema.PublishOptions{})
	a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name, phone) VALUES (now(), $1, now(), $1, 'old', '123')`, a.actor)
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name) VALUES (now(), $1, now(), $1, 'new')`, a.actor)
	it := a.trashItem("column")
	if r, err := a.svc.EffectiveRisk(ctx, a.call("trash.restore", `{"id":"`+it.ID.String()+`"}`)); err != nil || r != 0 {
		t.Fatalf("trash.restore 使用静态风险 medium: %v %v", r, err)
	}
	res := a.restore(it.ID)
	if res.MigrationID == "" {
		t.Fatalf("%+v", res)
	}
	m, err := a.svc.GetMigration(ctx, a.key, res.MigrationID)
	if err != nil || m.Kind != "trash_restore" || m.Status != "completed" {
		t.Fatalf("迁移 = %+v %v", m, err)
	}
	var oldPhone, newPhone *string
	a.query(`SELECT (SELECT phone FROM `+a.names.Schema+`.customer WHERE name = 'old'), (SELECT phone FROM `+a.names.Schema+`.customer WHERE name = 'new')`,
		[]any{&oldPhone, &newPhone})
	// 原来 notNull：删除期间新增的行先为 NULL，恢复时按默认值回填后约束生效。
	if oldPhone == nil || *oldPhone != "123" || newPhone == nil || *newPhone != "000" {
		t.Fatalf("恢复后的值 = %v / %v", oldPhone, newPhone)
	}
	var def *string
	var nn bool
	a.query(`SELECT (SELECT column_default FROM information_schema.columns WHERE table_schema = $1 AND table_name = 'customer' AND column_name = 'phone'),
  EXISTS (SELECT 1 FROM pg_constraint WHERE conname LIKE 'nn\_%' AND contype = 'n' AND convalidated AND conrelid = ($1 || '.customer')::regclass)`, []any{&def, &nn}, a.names.Schema)
	if def == nil || !strings.Contains(*def, "000") || !nn {
		t.Fatalf("默认值 = %v NOT NULL = %v", def, nn)
	}
	v, err := a.svc.GetDSL(ctx, a.key, 0)
	if err != nil || !strings.Contains(v.Source, "phone") || !strings.Contains(v.Source, st.CustPhoneID) {
		t.Fatalf("发布的 DSL 应含恢复的字段: %v\n%s", err, v.Source)
	}
	if items, _ := a.svc.ListTrash(ctx, a.key, "restored"); len(items) != 1 {
		t.Fatalf("登记应为 restored: %+v", items)
	}
	a.assertNoDrift()
	// 已恢复的登记不能再恢复。
	if _, err := a.svc.RestoreTrash(ctx, a.key, a.actor, it.ID); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("重复恢复: %v", err)
	}
}

// 恢复字段时原名已被其他字段占用：conflict。
func TestRestoreColumnNameTaken(t *testing.T) {
	a := newSvcApp(t)
	a.publish(v1Src, schema.PublishOptions{})
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	it := a.trashItem("column")
	a.exec(`UPDATE ` + a.names.SysSchema + `.trash SET purge_after = now() - interval '1 day'`) // 原名不再被占用
	a.publish(st.Join(st.Application, st.Customer+"      phone: {type: string, title: 新电话, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4AA}\n"), schema.PublishOptions{})
	if _, err := a.svc.RestoreTrash(context.Background(), a.key, a.actor, it.ID); !isCode(err, contract.CodeConflict) || !strings.Contains(err.Error(), "phone") {
		t.Fatalf("原名被占用: %v", err)
	}
}

// 恢复对象：表移回业务 schema、重建自己的外键，发布含该对象的新版本。
func TestRestoreTable(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	full := st.Join(st.Application, st.Customer, st.Opportunity)
	a.publish(full, schema.PublishOptions{})
	cid := uuid.Must(uuid.NewV7())
	a.exec(`INSERT INTO `+a.names.Schema+`.customer (id, created_at, created_by, updated_at, updated_by, name) VALUES ($2, now(), $1, now(), $1, 'c')`, a.actor, cid)
	a.exec(`INSERT INTO `+a.names.Schema+`.opportunity (created_at, created_by, updated_at, updated_by, name, customer) VALUES (now(), $1, now(), $1, 'o', $2)`, a.actor, cid)
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	it := a.trashItem("table")
	a.restore(it.ID)
	var n, fks int
	a.query(`SELECT (SELECT count(*) FROM `+a.names.Schema+`.opportunity),
  (SELECT count(*) FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid JOIN pg_namespace s ON s.oid = t.relnamespace
    WHERE s.nspname = $1 AND t.relname = 'opportunity' AND c.contype = 'f' AND c.convalidated)`, []any{&n, &fks}, a.names.Schema)
	if n != 1 || fks != 1 {
		t.Fatalf("行 = %d 外键 = %d", n, fks)
	}
	v, _ := a.svc.GetDSL(ctx, a.key, 0)
	if !strings.Contains(v.Source, "name: opportunity") {
		t.Fatalf("发布的 DSL 应含恢复的对象:\n%s", v.Source)
	}
	a.assertNoDrift()
}

// 恢复对象时，同一次删除产生的、指向该对象的引用字段一并恢复（第 6.12 节）；其他迁移删除的引用字段不动。
func TestRestoreTableWithIncomingRefs(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	mainOpp := "      main_opp: {type: string, format: uuid, title: 主商机, x-zeokeel-ref: {object: opportunity}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4F1}\n"
	oldOpp := "      old_opp: {type: string, format: uuid, title: 旧商机, x-zeokeel-ref: {object: opportunity}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4F2}\n"
	a.publish(st.Join(st.Application, st.Customer+mainOpp+oldOpp, st.Opportunity), schema.PublishOptions{})
	a.publish(st.Join(st.Application, st.Customer+mainOpp, st.Opportunity), schema.PublishOptions{}) // old_opp 单独删除
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})                         // 对象与 main_opp 一起删除
	it := a.trashItem("table")
	a.restore(it.ID)
	v, _ := a.svc.GetDSL(ctx, a.key, 0)
	if !strings.Contains(v.Source, "main_opp:") || strings.Contains(v.Source, "old_opp:") {
		t.Fatalf("应一并恢复 main_opp、不恢复 old_opp:\n%s", v.Source)
	}
	var fks int
	a.query(`SELECT count(*) FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid JOIN pg_namespace s ON s.oid = t.relnamespace
    JOIN pg_attribute att ON att.attrelid = t.oid AND att.attnum = ANY (c.conkey)
    WHERE s.nspname = $1 AND t.relname = 'customer' AND att.attname = 'main_opp' AND c.contype = 'f'`, []any{&fks}, a.names.Schema)
	if fks != 1 {
		t.Fatalf("main_opp 的外键 = %d", fks)
	}
	left, _ := a.svc.ListTrash(ctx, a.key, "trashed")
	var cols []string
	for _, it := range left {
		if it.Kind != "backup" {
			cols = append(cols, it.Kind+":"+it.OriginalName)
		}
	}
	if len(cols) != 1 || cols[0] != "column:old_opp" {
		t.Fatalf("回收站剩余 = %v", cols)
	}
	a.assertNoDrift()
}

// 跨应用引用指向其他应用的同名对象，不是本应用对象的入向引用：恢复对象时不随之恢复（第 6.12 节、第 5.5.3 节）。
func TestRestoreTableSkipsCrossAppRefs(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	hrOpp := "      hr_opp: {type: string, format: uuid, title: 人事商机, x-zeokeel-ref: {app: hr, object: opportunity}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4F3}\n"
	a.publish(st.Join(st.Application, st.Customer+hrOpp, st.Opportunity), schema.PublishOptions{})
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{}) // 对象与 hr_opp 同一次迁移删除
	it := a.trashItem("table")
	a.restore(it.ID)
	v, _ := a.svc.GetDSL(ctx, a.key, 0)
	if !strings.Contains(v.Source, "name: opportunity") || strings.Contains(v.Source, "hr_opp:") {
		t.Fatalf("应只恢复对象，不恢复跨应用引用字段 hr_opp:\n%s", v.Source)
	}
	left, _ := a.svc.ListTrash(ctx, a.key, "trashed")
	var cols []string
	for _, it := range left {
		if it.Kind != "backup" {
			cols = append(cols, it.Kind+":"+it.OriginalName)
		}
	}
	if len(cols) != 1 || cols[0] != "column:hr_opp" {
		t.Fatalf("回收站剩余 = %v", cols)
	}
	a.assertNoDrift()
}

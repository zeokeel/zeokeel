package schema_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

type svcApp struct {
	t     *testing.T
	env   *storetest.Env
	svc   *schema.Service
	key   string
	names store.AppNames
	actor uuid.UUID
	now   time.Time
}

func newSvcApp(t *testing.T) *svcApp {
	t.Helper()
	a := &svcApp{t: t, actor: uuid.Must(uuid.NewV7()), now: time.Now()}
	a.env, a.svc = newService(t, func(d *schema.Deps) { d.Now = func() time.Time { return a.now } })
	a.key = newProvisioningApp(t, a.env, a.actor)
	a.names, _ = store.AppNamesFor(a.key)
	if err := a.svc.Provision(context.Background(), a.key, a.actor, ""); err != nil {
		t.Fatal(err)
	}
	return a
}

// publish 保存草稿、发布并执行迁移。
func (a *svcApp) publish(src string, opts schema.PublishOptions) *schema.PublishResult {
	a.t.Helper()
	ctx := context.Background()
	saved, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(a.t, a.svc, a.key, src)))
	if err != nil || !saved.Valid {
		a.t.Fatalf("保存草稿: %v %v", err, saved.Diagnostics)
	}
	pub, err := a.svc.PublishWith(ctx, a.key, a.actor, saved.ContentHash, opts)
	if err != nil {
		a.t.Fatal(err)
	}
	if err := a.svc.RunMigration(ctx, a.key, pub.MigrationID); err != nil {
		a.t.Fatal(err)
	}
	return pub
}

func (a *svcApp) exec(sql string, args ...any) {
	a.t.Helper()
	err := store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.OwnerRole},
		func(ctx context.Context, tx pgx.Tx) error { _, err := tx.Exec(ctx, sql, args...); return err })
	if err != nil {
		a.t.Fatal(err)
	}
}

func (a *svcApp) call(id string, args string) *contract.Call {
	return &contract.Call{CapabilityID: a.key + "." + id, Args: []byte(args), Principal: &contract.Principal{UserID: a.actor, Channel: contract.ChannelUI}}
}

var (
	phoneField = "      phone: {type: string, title: 电话, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	v1Src      = st.Join(st.Application, st.Customer+phoneField)
)

// 回收站：删除字段登记回收站并占用原名（第 6.5 节第 3 条）；trash.list；到期前手动清理（高风险）；清理后原名可用。
func TestTrashAndNameHold(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(v1Src, schema.PublishOptions{})
	pub := a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	if pub.Risk != "high" {
		t.Fatalf("删除字段的风险 = %s", pub.Risk)
	}
	items, err := a.svc.ListTrash(ctx, a.key, "trashed")
	if err != nil {
		t.Fatal(err)
	}
	var col *schema.TrashItem
	for i := range items {
		if items[i].Kind == "column" {
			col = &items[i]
		}
	}
	if col == nil || col.OriginalName != "phone" || col.TrashName != "_trash_t9q2w7e404" || col.Table != "customer" ||
		!col.PurgeAfter.After(a.now.Add(29*24*time.Hour)) {
		t.Fatalf("回收站 = %+v", items)
	}
	// 原名被占用：其他稳定 ID 不能使用 phone。
	reuse := st.Join(st.Application, st.Customer+"      phone: {type: string, title: 新电话, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4AA}\n")
	saved, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, reuse)))
	if err != nil || saved.Valid || !strings.Contains(saved.Diagnostics.Error(), "phone") {
		t.Fatalf("回收站中的名字不能重用: %+v %v", saved, err)
	}
	if r, err := a.svc.EffectiveRisk(ctx, a.call("trash.purge", `{"ids":["`+col.ID.String()+`"]}`)); err != nil || r != contract.RiskHigh {
		t.Fatalf("到期前清理的风险 = %v %v", r, err)
	}
	mig, err := a.svc.PurgeTrash(ctx, a.key, a.actor, []uuid.UUID{col.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.svc.RunMigration(ctx, a.key, mig.MigrationID); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = store.InTx(ctx, a.env.Runtime, store.TxOptions{Role: a.names.RWRole, Session: store.SystemSession("t")}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = $1 AND column_name = '_trash_t9q2w7e404'`, a.names.Schema).Scan(&n)
	})
	if n != 0 {
		t.Fatal("清理后列应已物理删除")
	}
	if items, _ := a.svc.ListTrash(ctx, a.key, "purged"); len(items) == 0 {
		t.Fatal("清理后登记应为 purged")
	}
	a.publish(reuse, schema.PublishOptions{}) // 清理后原名可用
}

// 定时清理：只清理到期的登记，风险为低（第 6.12 节）。
func TestScheduledPurge(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(v1Src, schema.PublishOptions{})
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	if err := a.svc.PurgeExpired(ctx, a.key); err != nil {
		t.Fatal(err)
	}
	if items, _ := a.svc.ListTrash(ctx, a.key, "purged"); len(items) != 0 {
		t.Fatal("未到期的不清理")
	}
	a.now = a.now.Add(31 * 24 * time.Hour)
	a.exec(`UPDATE ` + a.names.SysSchema + `.trash SET purge_after = now() - interval '1 day'`)
	if err := a.svc.PurgeExpired(ctx, a.key); err != nil {
		t.Fatal(err)
	}
	items, _ := a.svc.ListTrash(ctx, a.key, "trashed")
	if len(items) != 0 {
		t.Fatalf("到期的应全部清理: %+v", items)
	}
	ms, _ := a.svc.ListMigrations(ctx, a.key, 1)
	if ms[0].Kind != "trash_purge" || ms[0].Risk != "low" || ms[0].Status != "completed" {
		t.Fatalf("定时清理迁移 = %+v", ms[0])
	}
}

// 续跑与中止（第 6.15 节）：失败的迁移可续跑；中止后释放迁移权，草稿保持 draft。
func TestResumeAndAbort(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(v1Src, schema.PublishOptions{})
	for i := 0; i < 2; i++ {
		a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name, phone) VALUES (now(), $1, now(), $1, 'x', 'dup')`, a.actor)
	}
	uniq := strings.Replace(st.Customer+phoneField, "  schema:\n", "  indexes:\n    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E4AB, fields: [phone], unique: true}\n  schema:\n", 1)
	saved, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, st.Join(st.Application, uniq))))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := a.svc.Publish(ctx, a.key, a.actor, saved.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.svc.RunMigration(ctx, a.key, pub.MigrationID); err == nil {
		t.Fatal("重复值预检应失败")
	}
	if r, err := a.svc.EffectiveRisk(ctx, a.call("migration.resume", `{"id":"`+pub.MigrationID+`"}`)); err != nil || r != contract.RiskMedium {
		t.Fatalf("续跑风险 = %v %v", r, err)
	}
	a.exec(`UPDATE ` + a.names.Schema + `.customer SET phone = name || id::text`)
	m, err := a.svc.Resume(ctx, a.key, a.actor, pub.MigrationID)
	if err != nil || m.Status != "failed" {
		t.Fatalf("续跑 = %+v %v", m, err)
	}
	if err := a.svc.RunMigration(ctx, a.key, pub.MigrationID); err != nil {
		t.Fatal(err)
	}
	if m, err := a.svc.Resume(ctx, a.key, a.actor, pub.MigrationID); err != nil || m.Status != "completed" {
		t.Fatalf("续跑已完成的迁移是无操作: %+v %v", m, err)
	}

	// 失败后中止。
	a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name) VALUES (now(), $1, now(), $1, 'x')`, a.actor)
	nn := strings.Replace(uniq+"", "title: 电话,", "title: 电话, x-zeokeel-db: {notNull: true},", 1)
	saved, _ = a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, st.Join(st.Application, nn))))
	pub, err = a.svc.Publish(ctx, a.key, a.actor, saved.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.svc.RunMigration(ctx, a.key, pub.MigrationID); err == nil {
		t.Fatal("空值预检应失败")
	}
	m, err = a.svc.Abort(ctx, a.key, a.actor, pub.MigrationID)
	if err != nil || m.Status != "aborted" {
		t.Fatalf("中止 = %+v %v", m, err)
	}
	if d, err := a.svc.GetDraft(ctx, a.key); err != nil || d.Status != "draft" {
		t.Fatalf("中止后草稿保持 draft: %v", err)
	}
	if _, err := a.svc.Abort(ctx, a.key, a.actor, pub.MigrationID); !isCode(err, contract.CodeConflict) {
		t.Fatalf("已中止的迁移不能再中止: %v", err)
	}
	a.exec(`UPDATE ` + a.names.Schema + `.customer SET phone = 'p' || id::text WHERE phone IS NULL`)
	pub, err = a.svc.Publish(ctx, a.key, a.actor, "")
	if err != nil {
		t.Fatalf("中止后可以重新发布: %v", err)
	}
	if err := a.svc.RunMigration(ctx, a.key, pub.MigrationID); err != nil {
		t.Fatal(err)
	}
}

// 漂移（第 6.14 节）：检测、阻止发布、修复（critical）、接受（只允许多出与索引定义不同）。
func TestDrift(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(v1Src, schema.PublishOptions{})
	r, err := a.svc.DriftCheck(ctx, a.key)
	if err != nil || len(r.Differences) != 0 || r.Blocking {
		t.Fatalf("无漂移 = %+v %v", r, err)
	}
	// 非托管的多出索引：允许。
	a.exec(`CREATE INDEX my_idx ON ` + a.names.Schema + `.customer (name)`)
	r, _ = a.svc.DriftCheck(ctx, a.key)
	if len(r.Differences) != 1 || r.Blocking {
		t.Fatalf("非托管索引 = %+v", r)
	}
	// 托管对象被改动：阻止发布。
	a.exec(`DROP INDEX ` + a.names.Schema + `.ix_t9q2w7e401_sys_owner`)
	a.exec(`ALTER TABLE ` + a.names.Schema + `.customer ALTER COLUMN phone SET DEFAULT 'zz'`)
	r, _ = a.svc.DriftCheck(ctx, a.key)
	if !r.Blocking {
		t.Fatalf("托管对象缺失应阻止: %+v", r)
	}
	saved, _ := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, st.Join(st.Application, st.Customer+phoneField+
		"      fax: {type: string, title: 传真, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4AC}\n"))))
	if _, err := a.svc.Publish(ctx, a.key, a.actor, saved.ContentHash); !isCode(err, contract.CodeConflict) || !strings.Contains(err.Error(), "漂移") {
		t.Fatalf("漂移应阻止发布: %v", err)
	}
	if _, err := a.svc.DriftAccept(ctx, a.key, a.actor); !isCode(err, contract.CodeConflict) {
		t.Fatalf("缺失类差异不能接受: %v", err)
	}
	if rk, _ := a.svc.EffectiveRisk(ctx, a.call("migration.drift_repair", `{}`)); rk != contract.RiskCritical {
		t.Fatalf("drift_repair 风险 = %v", rk)
	}
	m, err := a.svc.DriftRepair(ctx, a.key, a.actor)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.svc.RunMigration(ctx, a.key, m.MigrationID); err != nil {
		t.Fatal(err)
	}
	if r, _ = a.svc.DriftCheck(ctx, a.key); r.Blocking || len(r.Differences) != 1 {
		t.Fatalf("修复后 = %+v", r)
	}
	// 托管索引定义不同：可以接受（以实际结构为准写入新快照）。
	a.exec(`DROP INDEX ` + a.names.Schema + `.ix_t9q2w7e401_sys_owner`)
	a.exec(`CREATE INDEX ix_t9q2w7e401_sys_owner ON ` + a.names.Schema + `.customer (owner_id, name)`)
	before, _ := a.svc.DriftCheck(ctx, a.key)
	acc, err := a.svc.DriftAccept(ctx, a.key, a.actor)
	if err != nil || !before.Blocking {
		t.Fatalf("接受 = %+v %v（之前 %+v）", acc, err, before)
	}
	if r, _ = a.svc.DriftCheck(ctx, a.key); r.Blocking {
		t.Fatalf("接受后 = %+v", r)
	}
	if _, err := a.svc.Publish(ctx, a.key, a.actor, saved.ContentHash); err != nil {
		t.Fatalf("接受漂移后可以发布: %v", err)
	}
}

// 发布能力的实际风险按计划（最低 medium）；DryRun 返回计划摘要（第 6.15 节）。
func TestPublishEffectiveRisk(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(v1Src, schema.PublishOptions{})
	if _, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, st.Join(st.Application, st.Customer)))); err != nil {
		t.Fatal(err)
	}
	var rr schema.RiskReporter = a.svc
	r, err := rr.EffectiveRisk(ctx, a.call("dsl.publish", `{}`))
	if err != nil || r != contract.RiskHigh {
		t.Fatalf("删除字段的发布风险 = %v %v", r, err)
	}
	if _, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, strings.Replace(v1Src, "title: 客户\n", "title: 顾客\n", 1)))); err != nil {
		t.Fatal(err)
	}
	if r, _ := rr.EffectiveRisk(ctx, a.call("dsl.publish", `{}`)); r != contract.RiskMedium {
		t.Fatalf("低风险计划的发布风险最低 medium: %v", r)
	}
	if r, _ := rr.EffectiveRisk(ctx, a.call("dsl.get", `{}`)); r != 0 {
		t.Fatalf("其他能力不覆盖: %v", r)
	}
	var publish contract.CapabilitySpec
	for _, s := range a.svc.AppSpecs(a.key) {
		if s.ID == a.key+".dsl.publish" {
			publish = s
		}
	}
	text, err := publish.DryRun(ctx, a.call("dsl.publish", `{}`))
	if err != nil || !strings.Contains(text, "风险") {
		t.Fatalf("DryRun = %q %v", text, err)
	}
	// 第一段是面向业务用户的摘要，技术详情在空行之后（第 12.4 节，ADR-040）。
	if first, _, _ := strings.Cut(text, "\n\n"); !strings.HasPrefix(first, "本次发布：修改 1 个对象") || strings.Contains(first, "ALTER") {
		t.Fatalf("DryRun 第一段应为摘要: %q", text)
	}
}

// recordingCalc 记录 Recalc 调用并推进 _calc_rev。
type recordingCalc struct{ objects []string }

func (c *recordingCalc) Recalc(ctx context.Context, tx pgx.Tx, app, table, objectID string, calcRev int, ids []uuid.UUID) error {
	c.objects = append(c.objects, objectID)
	_, err := tx.Exec(ctx, `UPDATE `+pgx.Identifier{"app_" + app, table}.Sanitize()+` SET _calc_rev = $2 WHERE id = ANY ($1)`, ids, calcRev)
	return err
}

// Deps.Calc 注入计算字段回填器（第 6.11.1 节；schema → data 注入边）。
func TestCalculatorInjected(t *testing.T) {
	calc := &recordingCalc{}
	a := &svcApp{t: t, actor: uuid.Must(uuid.NewV7()), now: time.Now()}
	a.env, a.svc = newService(t, func(d *schema.Deps) {
		d.Calc = calc
		d.InstancesLoaded = func(context.Context, string, int64) (bool, error) { return true, nil }
	})
	a.key = newProvisioningApp(t, a.env, a.actor)
	a.names, _ = store.AppNamesFor(a.key)
	if err := a.svc.Provision(context.Background(), a.key, a.actor, ""); err != nil {
		t.Fatal(err)
	}
	a.publish(v1Src, schema.PublishOptions{})
	a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name) VALUES (now(), $1, now(), $1, 'x')`, a.actor)
	a.publish(st.Join(st.Application, st.Customer+phoneField+"      score: {type: integer, title: 分, readOnly: true, x-zeokeel-formula: \"1\", x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4CC}\n"),
		schema.PublishOptions{})
	if len(calc.objects) == 0 || calc.objects[0] != st.CustomerID {
		t.Fatalf("回填器调用 = %v", calc.objects)
	}
}

// 有损类型变更：发布选项 using 给出 CEL 转换表达式（第 6.6.2 节、第 8.6 节），翻译为 USING 执行；不可翻译时 invalid_input。
func TestLossyTypeChangeWithCELUsing(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	note := func(typ string) string {
		return st.Join(st.Application, st.Customer+"      note: {type: "+typ+", title: 备注, x-zeokeel-id: "+st.CustPhoneID+"}\n")
	}
	a.publish(note("string"), schema.PublishOptions{})
	a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name, note) VALUES (now(), $1, now(), $1, 'x', 'abcd')`, a.actor)
	saved, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, note("integer"))))
	if err != nil || !saved.Valid {
		t.Fatal(err, saved.Diagnostics)
	}
	if _, err := a.svc.PublishWith(ctx, a.key, a.actor, saved.ContentHash, schema.PublishOptions{}); err == nil || !strings.Contains(err.Error(), "USING") {
		t.Fatalf("缺少 USING 应被阻止: %v", err)
	}
	bad := schema.PublishOptions{Using: map[string]string{st.CustPhoneID: "user.id"}}
	if _, err := a.svc.PublishWith(ctx, a.key, a.actor, saved.ContentHash, bad); err == nil || contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("不可翻译的表达式: %v", err)
	}
	a.publish(note("integer"), schema.PublishOptions{Using: map[string]string{st.CustPhoneID: "size(self.note) * 10"}})
	var n int
	err = store.MigratorTx(ctx, a.env.Migrator, store.MigratorTxOptions{Role: a.names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT note FROM `+a.names.Schema+`.customer`).Scan(&n)
	})
	if err != nil || n != 40 {
		t.Fatalf("转换结果 = %d %v", n, err)
	}
}

// 中止时完整清理（第 6.15 节）：发布之前已执行的结构变更按步骤倒序撤销（新建的表、列、索引、外键删除，
// online 中删除的索引重建），数据库恢复为当前快照的结构，没有漂移；之后可以重新发布。
func TestAbortCleansUp(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	idx := func(id, field string) string {
		return "  indexes:\n    - {id: " + id + ", fields: [" + field + "]}\n  schema:\n"
	}
	v1 := st.Join(st.Application, st.Replace(st.Customer, "  schema:\n", idx("idx_01JF8Z6X3T8ZK4MNT9Q2W7E4DD", "name"))+phoneField)
	v2 := st.Join(st.Application, st.Replace(st.Customer, "  schema:\n", idx("idx_01JF8Z6X3T8ZK4MNT9Q2W7E4EE", "email"))+
		"      email: {type: string, title: 邮箱, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4CC}\n", st.Opportunity)
	a.publish(v1, schema.PublishOptions{})
	saved, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, v2)))
	if err != nil || !saved.Valid {
		t.Fatal(err, saved.Diagnostics)
	}
	pub, err := a.svc.Publish(ctx, a.key, a.actor, saved.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	// 人为占用回收站列名，使 switch 中删除字段失败（expand、online 已执行）。
	a.exec(`ALTER TABLE ` + a.names.Schema + `.customer ADD COLUMN _trash_t9q2w7e404 text`)
	if err := a.svc.RunMigration(ctx, a.key, pub.MigrationID); err == nil {
		t.Fatal("switch 应失败")
	}
	var oppBefore bool
	a.query(`SELECT to_regclass($1 || '.opportunity') IS NOT NULL`, []any{&oppBefore}, a.names.Schema)
	if !oppBefore {
		t.Fatal("expand 应已建表（测试前提）")
	}
	m, err := a.svc.Abort(ctx, a.key, a.actor, pub.MigrationID)
	if err != nil || m.Status != "aborted" {
		t.Fatalf("中止 = %+v %v", m, err)
	}
	var opp, email, ixEmail, ixName bool
	a.query(`SELECT to_regclass($1 || '.opportunity') IS NOT NULL,
  EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = $1 AND table_name = 'customer' AND column_name = 'email'),
  to_regclass($1 || '.ix_t9q2w7e401_t9q2w7e4ee') IS NOT NULL, to_regclass($1 || '.ix_t9q2w7e401_t9q2w7e4dd') IS NOT NULL`,
		[]any{&opp, &email, &ixEmail, &ixName}, a.names.Schema)
	if opp || email || ixEmail || !ixName {
		t.Fatalf("清理后：表 %v 列 %v 新索引 %v 原索引 %v", opp, email, ixEmail, ixName)
	}
	d, err := a.svc.DriftCheck(ctx, a.key)
	if err != nil || d.Blocking {
		t.Fatalf("中止后不应有漂移: %v\n%s", err, d.Text)
	}
	a.exec(`ALTER TABLE ` + a.names.Schema + `.customer DROP COLUMN _trash_t9q2w7e404`)
	a.publish(v2, schema.PublishOptions{})
}

func (a *svcApp) query(sql string, dest []any, args ...any) {
	a.t.Helper()
	err := store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.MigratorRole},
		func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, sql, args...).Scan(dest...) })
	if err != nil {
		a.t.Fatal(err)
	}
}

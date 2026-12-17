package bi_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/bi"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// modelWithViews 编译 src 并填入 BIViews。
func modelWithViews(t *testing.T, src string) *physical.Model {
	t.Helper()
	app, m := compileModel(t, src)
	vs, err := bi.Views(app, m)
	if err != nil {
		t.Fatal(err)
	}
	m.BIViews = vs
	return m
}

func TestPlanFirstEnable(t *testing.T) {
	cur := physical.Empty(st.Key)
	next := modelWithViews(t, biSource())
	p, err := bi.PlanRebuild(st.Key, cur, next, true)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Enable || !p.Enabling || len(p.Drop) != 0 {
		t.Fatalf("plan = %+v", p)
	}
	want := []string{
		`CREATE VIEW "app_crm_bi"."customer" AS SELECT "id", "created_at", "created_by", "updated_at", "updated_by", "owner_id", "name", "level", "secret_note" FROM "app_crm"."customer" WHERE deleted_at IS NULL`,
		`GRANT SELECT ON "app_crm_bi"."customer" TO "zeokeel_app_crm_bi"`,
		`CREATE VIEW "app_crm_bi"."opportunity" AS SELECT "id", "created_at", "created_by", "updated_at", "updated_by", "owner_id", "name", "customer", "amount", "quantity", "stage" FROM "app_crm"."opportunity" WHERE deleted_at IS NULL`,
		`GRANT SELECT ON "app_crm_bi"."opportunity" TO "zeokeel_app_crm_bi"`,
		`CREATE VIEW "app_crm_bi"."opportunity__partners" AS SELECT m.source_id, m.target_id FROM "app_crm"."m2m_t9q2w7e410_t9q2w7e415" m` +
			` WHERE EXISTS (SELECT 1 FROM "app_crm"."opportunity" s WHERE s.id = m.source_id AND s.deleted_at IS NULL)` +
			` AND EXISTS (SELECT 1 FROM "app_crm"."customer" t WHERE t.id = m.target_id AND t.deleted_at IS NULL)`,
		`GRANT SELECT ON "app_crm_bi"."opportunity__partners" TO "zeokeel_app_crm_bi"`,
	}
	if !reflect.DeepEqual(p.Create, want) {
		t.Errorf("Create =\n%s\nwant\n%s", strings.Join(p.Create, "\n"), strings.Join(want, "\n"))
	}
	if len(p.Notes) != 3 || !strings.Contains(p.Notes[0], "新建") {
		t.Errorf("Notes = %v", p.Notes)
	}
}

func TestPlanUnchanged(t *testing.T) {
	cur := modelWithViews(t, biSource())
	next := modelWithViews(t, biSource())
	p, err := bi.PlanRebuild(st.Key, cur, next, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Drop)+len(p.Create)+len(p.Notes) != 0 || p.Enabling {
		t.Fatalf("无变化时不应有语句：%+v", p)
	}
}

func TestPlanAppendColumn(t *testing.T) {
	cur := modelWithViews(t, biSource())
	next := modelWithViews(t, st.Join(biApplication, biCustomer()+"      region: {type: string, title: 区域, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E408}\n", biOpportunity()))
	p, err := bi.PlanRebuild(st.Key, cur, next, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Drop) != 0 || len(p.Create) != 1 || !strings.HasPrefix(p.Create[0], `CREATE OR REPLACE VIEW "app_crm_bi"."customer" AS SELECT`) ||
		!strings.Contains(p.Create[0], `"secret_note", "region" FROM`) {
		t.Fatalf("末尾追加应 CREATE OR REPLACE：%+v", p)
	}
}

func TestPlanRenameColumnRecreates(t *testing.T) {
	cur := modelWithViews(t, biSource())
	next := modelWithViews(t, st.Join(biApplication, st.Replace(biCustomer(), "      level:\n", "      grade:\n"), biOpportunity()))
	p, err := bi.PlanRebuild(st.Key, cur, next, true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.Drop, []string{`DROP VIEW IF EXISTS "app_crm_bi"."customer"`}) {
		t.Errorf("Drop = %v", p.Drop)
	}
	if len(p.Create) != 2 || !strings.HasPrefix(p.Create[0], `CREATE VIEW "app_crm_bi"."customer"`) || !strings.HasPrefix(p.Create[1], "GRANT SELECT") {
		t.Errorf("Create = %v", p.Create)
	}
	if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "level") || !strings.Contains(p.Notes[0], "grade") {
		t.Errorf("改名必须在说明中列出受影响的视图与列：%v", p.Notes)
	}
}

func TestPlanTypeChangeRecreates(t *testing.T) {
	cur := modelWithViews(t, biSource())
	next := modelWithViews(t, biSource())
	next.Tables[st.CustomerID].Column("name").PGType = "text"
	cur.Tables[st.CustomerID].Column("name").PGType = "varchar(200)"
	p, err := bi.PlanRebuild(st.Key, cur, next, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Drop) != 1 || len(p.Create) != 2 {
		t.Fatalf("改类型应 DROP + CREATE：%+v", p)
	}
}

func TestPlanRemovedFieldAndObject(t *testing.T) {
	cur := modelWithViews(t, biSource())
	next := modelWithViews(t, st.Join(biApplication, st.Customer))
	p, err := bi.PlanRebuild(st.Key, cur, next, true)
	if err != nil {
		t.Fatal(err)
	}
	wantDrop := []string{
		`DROP VIEW IF EXISTS "app_crm_bi"."opportunity"`,
		`DROP VIEW IF EXISTS "app_crm_bi"."opportunity__partners"`,
		`DROP VIEW IF EXISTS "app_crm_bi"."customer"`, // 先删除目标中没有的视图，再处理需要重建的视图
	}
	if !reflect.DeepEqual(p.Drop, wantDrop) {
		t.Errorf("Drop = %v", p.Drop)
	}
	if len(p.Create) != 2 {
		t.Errorf("customer 删列后重建：%v", p.Create)
	}
}

func TestPlanDisable(t *testing.T) {
	cur := modelWithViews(t, biSource())
	next := modelWithViews(t, st.Join(st.Application, biCustomer(), biOpportunity()))
	p, err := bi.PlanRebuild(st.Key, cur, next, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Enable || len(p.Drop) != 3 || len(p.Create) != 0 {
		t.Fatalf("关闭 BI 删除全部视图：%+v", p)
	}
}

func TestPlanSourceChangedRecreates(t *testing.T) {
	cur := modelWithViews(t, biSource())
	next := modelWithViews(t, biSource())
	next.BIViews[0].Source = "obj_other"
	next.Tables["obj_other"] = next.Tables[st.CustomerID]
	p, err := bi.PlanRebuild(st.Key, cur, next, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Drop) != 1 || len(p.Create) != 2 {
		t.Fatalf("对象重建（稳定 ID 变化）应 DROP + CREATE：%+v", p)
	}
}

func TestPlanErrors(t *testing.T) {
	next := modelWithViews(t, biSource())
	if _, err := bi.PlanRebuild("Bad Key", physical.Empty(st.Key), next, true); err == nil {
		t.Error("非法 key 应报错")
	}
	next.BIViews[0].Source = "obj_missing"
	if _, err := bi.PlanRebuild(st.Key, physical.Empty(st.Key), next, true); err == nil {
		t.Error("视图来源不存在应报错")
	}
	next = modelWithViews(t, biSource())
	next.BIViews[0].Columns = append(next.BIViews[0].Columns, "nope")
	if _, err := bi.PlanRebuild(st.Key, physical.Empty(st.Key), next, true); err == nil {
		t.Error("视图列不存在应报错")
	}
}

func TestPlanEmptyAndM2MFKMissing(t *testing.T) {
	m := modelWithViews(t, biSource())
	p, err := bi.PlanRebuild(st.Key, m, m, true)
	if err != nil || p.Empty() {
		t.Fatalf("开启 BI 时 Enable = true，计划不为空：%+v %v", p, err)
	}
	p, err = bi.PlanRebuild(st.Key, physical.Empty(st.Key), physical.Empty(st.Key), false)
	if err != nil || !p.Empty() {
		t.Fatalf("未开启且无视图：%+v %v", p, err)
	}
	m.M2M[partnerID].ForeignKeys = nil
	if _, err := bi.PlanRebuild(st.Key, physical.Empty(st.Key), m, true); err == nil {
		t.Fatal("中间表缺外键应报错")
	}
}

func TestEnabled(t *testing.T) {
	if bi.Enabled(nil) || !bi.Enabled(st.App(t, biSource())) || bi.Enabled(st.App(t, st.Join(st.Application, st.Customer))) {
		t.Fatal("Enabled")
	}
}

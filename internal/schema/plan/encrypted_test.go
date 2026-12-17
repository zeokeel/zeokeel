package plan_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/plan"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// 删除加密字段（第 5.5.10 节）：密文列照常进回收站，盲索引列直接删除（不进回收站）。
func TestDropEncryptedField(t *testing.T) {
	enc := base + "      phone: {type: string, title: 电话, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	p := build(t, enc, base, plan.Options{})
	if len(p.Blocked) != 0 {
		t.Fatalf("计划不应被阻止：%v", p.Blocked)
	}
	var trash, drop bool
	for _, s := range p.Steps {
		all := strings.Join(s.Statements, "\n")
		if s.Kind == plan.StepTrashColumn && strings.Contains(all, `"phone"`) {
			trash = true
		}
		if s.Kind == plan.StepDropColumn && strings.Contains(all, `DROP COLUMN IF EXISTS "_bidx_t9q2w7e404"`) {
			if s.Phase != plan.PhaseSwitch {
				t.Fatalf("盲索引列应在 switch 阶段删除：%+v", s)
			}
			drop = true
		}
	}
	if !trash || !drop {
		t.Fatalf("步骤 trash=%v drop=%v：\n%s", trash, drop, p.Text())
	}
	// 新增加密字段：盲索引列与索引随之创建。
	p = build(t, base, enc, plan.Options{})
	if !strings.Contains(p.Text(), "_bidx_t9q2w7e404") {
		t.Fatalf("应创建盲索引列：\n%s", p.Text())
	}
}

// 从回收站恢复加密字段（第 5.5.10、6.12 节）：盲索引列重建后在回填阶段由密文重算（backfill_bidx）；
// 普通发布新增加密字段时没有存量数据，不需要回填。
func TestRestoreEncryptedFieldBackfillsBlindIndex(t *testing.T) {
	enc := base + "      phone: {type: string, title: 电话, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	find := func(p *plan.Plan) *plan.Step {
		for i := range p.Steps {
			if p.Steps[i].Kind == plan.StepBackfillBlindIndex {
				return &p.Steps[i]
			}
		}
		return nil
	}
	if s := find(build(t, base, enc, plan.Options{})); s != nil {
		t.Fatalf("新增字段不应回填：%+v", s)
	}
	p := build(t, base, enc, plan.Options{Restore: &plan.RestoreItem{ID: "x", Kind: "column", TrashName: "_trash_t9q2w7e404"}})
	s := find(p)
	if s == nil {
		t.Fatalf("恢复应回填盲索引：\n%s", p.Text())
	}
	if s.Phase != plan.PhaseBackfill || s.DoneCheck.Type != plan.CheckProgress || s.FieldID != st.CustPhoneID || s.Table != "customer" || len(s.Statements) != 2 {
		t.Fatalf("回填步骤 = %+v", s)
	}
	want := []string{
		`SELECT "id", "phone" FROM "app_crm"."customer" WHERE "_bidx_t9q2w7e404" IS NULL AND "phone" IS NOT NULL AND "id" > $1 ORDER BY "id" LIMIT $2`,
		`UPDATE "app_crm"."customer" SET "_bidx_t9q2w7e404" = $2 WHERE "id" = $1 AND "_bidx_t9q2w7e404" IS NULL AND "phone" = $3`,
	}
	for i, w := range want {
		if s.Statements[i] != w {
			t.Errorf("语句 %d = %s\n期望 %s", i, s.Statements[i], w)
		}
	}
}

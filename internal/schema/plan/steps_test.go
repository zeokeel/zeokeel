package plan_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

func caseByName(name string) (string, string, plan.Options) {
	for _, c := range cases {
		if c.name == name {
			return c.old, c.new, c.opts
		}
	}
	panic(name)
}

func stepsOf(p *plan.Plan, kind string) []plan.Step {
	var out []plan.Step
	for _, s := range p.Steps {
		if s.Kind == kind {
			out = append(out, s)
		}
	}
	return out
}

func mustContain(t *testing.T, what, got string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(got, s) {
			t.Errorf("%s 缺少 %q:\n%s", what, s, got)
		}
	}
}

// 新增 NOT NULL（第 6.9 节）：过渡触发器 → NOT VALID → 回填 → VALIDATE → contract 删除触发器。
func TestAddNotNullSteps(t *testing.T) {
	o, n, opts := caseByName("add_not_null")
	p := build(t, o, n, opts)
	tg := stepsOf(p, plan.StepTransitionTrigger)
	if len(tg) != 1 || tg[0].Phase != plan.PhaseExpand {
		t.Fatalf("触发器步骤 = %+v", tg)
	}
	mustContain(t, "触发器", strings.Join(tg[0].Statements, "\n"), `"tg_t9q2w7e401_2v4x6z8b1c"`, `IF NEW."phone" IS NULL THEN NEW."phone" := 'x'::text; END IF;`,
		`CREATE TRIGGER "tg_t9q2w7e401_2v4x6z8b1c" BEFORE INSERT OR UPDATE ON "app_crm"."customer"`)
	bf := stepsOf(p, plan.StepBackfill)
	if len(bf) != 1 || len(bf[0].Statements) != 2 || bf[0].DoneCheck.Type != plan.CheckProgress {
		t.Fatalf("回填 = %+v", bf)
	}
	mustContain(t, "回填", strings.Join(bf[0].Statements, "\n"), `WHERE "id" > $1 AND "phone" IS NULL ORDER BY "id" LIMIT $2`,
		`UPDATE "app_crm"."customer" SET "phone" = 'x'::text WHERE "id" = ANY ($1::uuid[]) AND "phone" IS NULL`)
	ct := stepsOf(p, plan.StepDropTrigger)
	if len(ct) != 1 || ct[0].Phase != plan.PhaseContract || len(ct[0].Statements) != 2 {
		t.Fatalf("contract = %+v", ct)
	}
	// 顺序：触发器在 NOT VALID 之前、回填在 VALIDATE 之前。
	var order []string
	for _, s := range p.Steps {
		order = append(order, s.Kind)
	}
	if got := strings.Join(order, ","); got != "transition_trigger,add_not_null,backfill,validate,publish,drop_trigger" {
		t.Fatalf("步骤顺序 = %s", got)
	}
	// 没有默认值：预检空值（有空值时阻止）、没有触发器与回填。
	noDef := strings.Replace(n, "default: x, ", "", 1)
	p = build(t, strings.Replace(o, "default: x, ", "", 1), noDef, opts)
	if len(stepsOf(p, plan.StepCheckNulls)) != 1 || len(stepsOf(p, plan.StepTransitionTrigger)) != 0 || len(stepsOf(p, plan.StepBackfill)) != 0 {
		t.Fatalf("没有默认值的计划:\n%s", p.Text())
	}
}

// 删除字段：switch 中删除约束、默认值、索引并登记回收站；高风险计划先备份小表（第 6.12、6.16 节）。
func TestDropColumnTrashAndBackup(t *testing.T) {
	o, n, opts := caseByName("drop_column")
	p := build(t, o, n, opts)
	tc := stepsOf(p, plan.StepTrashColumn)
	if len(tc) != 1 {
		t.Fatal(p.Text())
	}
	mustContain(t, "删除字段", strings.Join(tc[0].Statements, "\n"), `RENAME COLUMN "phone" TO "_trash_t9q2w7e404"`, `INSERT INTO "app_crm_sys"."trash"`,
		"'column'", "'"+st.CustPhoneID+"'", `"field":"phone"`)
	bk := stepsOf(p, plan.StepBackup)
	if len(bk) != 1 || bk[0].Phase != plan.PhaseOnline || len(bk[0].Statements) != 4 {
		t.Fatalf("备份 = %+v", bk)
	}
	mustContain(t, "备份", strings.Join(bk[0].Statements, "\n"), `"app_crm_trash"."bak_2v4x6z8b1c_t9q2w7e401"`, "INCLUDING DEFAULTS", "TRUNCATE", "'backup'")
}

// 有损类型变更选择置空：USING 对转换失败的行给 NULL；选择中止时预检失败行数（第 6.6.2、6.6.4 节）。
func TestLossyChoices(t *testing.T) {
	o, n, opts := caseByName("alter_type_lossy_null")
	p := build(t, o, n, opts)
	at := stepsOf(p, plan.StepAlterType)
	mustContain(t, "置空", strings.Join(at[0].Statements, "\n"), `USING CASE WHEN pg_input_is_valid(("note")::text, 'bigint') THEN (("note")::text)::bigint END`)
	if len(stepsOf(p, plan.StepCheckConversion)) != 0 {
		t.Fatal("选择置空时不需要预检")
	}
	opts.LossyChoices = nil
	p = build(t, o, n, opts)
	cc := stepsOf(p, plan.StepCheckConversion)
	if len(cc) != 1 || cc[0].Phase != plan.PhasePreflight {
		t.Fatalf("中止：应预检转换失败的行\n%s", p.Text())
	}
	mustContain(t, "预检", cc[0].Statements[0], `NOT pg_input_is_valid(("note")::text, 'bigint')`, "count(*) OVER ()")
	opts.LossyChoices = map[string]string{st.CustPhoneID: plan.LossyDefault}
	if p = build(t, o, n, opts); len(p.Blocked) == 0 {
		t.Fatal("没有默认值时不能选择使用默认值")
	}
}

// 字段与表同时改名并在改名后的列上建索引：expand/online 使用改名前的名字（改名在 switch 中执行）。
func TestOnlineUsesCurrentNames(t *testing.T) {
	o, n, opts := caseByName("rename_and_index")
	p := build(t, o, n, opts)
	cic := stepsOf(p, plan.StepCIC)
	if len(cic) != 1 || !strings.Contains(cic[0].Statements[0], `ON "app_crm"."customer" ("note", "id")`) {
		t.Fatalf("CIC 应使用当前名字:\n%s", p.Text())
	}
	if cic[0].DoneCheck.Index != "ix_t9q2w7e401_t9q2w7e499" {
		t.Fatal(cic[0].DoneCheck)
	}
}

// 计算字段：backfill 阶段的回填步骤携带新的 CalcRev。
func TestCalcBackfillStep(t *testing.T) {
	o, n, opts := caseByName("change_formula")
	p := build(t, o, n, opts)
	s := stepsOf(p, plan.StepBackfillCalc)
	if len(s) != 1 || s[0].Phase != plan.PhaseBackfill || s[0].CalcRev != 1 || s[0].ObjectID != st.CustomerID || s[0].DoneCheck.Type != plan.CheckProgress {
		t.Fatalf("计算回填 = %+v\n%s", s, p.Text())
	}
}

// 非发布迁移（漂移修复、清理）不含发布步骤；修复缺失的策略用 CREATE POLICY。
func TestNoPublishAndMissingPolicy(t *testing.T) {
	o, n, opts := caseByName("alter_policy")
	opts.NoPublish = true
	p := build(t, o, n, opts)
	if len(stepsOf(p, plan.StepPublish)) != 0 {
		t.Fatal("NoPublish 时不应有发布步骤")
	}
	for i := range p.Ops {
		if p.Ops[i].CurTable != nil {
			p.Ops[i].CurTable.Policies = nil
		}
	}
	p2, err := plan.Build(p.Ops, p.Target, plan.Options{Key: st.Key, MigrationID: "mig_01JG2K8M4N6P8R0T2V4X6Z8B1C", NoPublish: true})
	if err != nil {
		t.Fatal(err)
	}
	if s := stepsOf(p2, plan.StepAlterPolicy); len(s) == 0 || !strings.HasPrefix(s[0].Statements[0], "CREATE POLICY") {
		t.Fatalf("缺失的策略 = %+v", s)
	}
}

// 回收站清理计划：每项一个 purge 步骤（物理删除 + 登记置为 purged），同一事务。
func TestPurgePlan(t *testing.T) {
	target := physical.Empty(st.Key)
	p, err := plan.Purge([]plan.PurgeItem{
		{ID: "0193a000-0000-7000-8000-000000000001", Kind: "column", Table: "customer", TrashName: "_trash_t9q2w7e404", OriginalName: "phone"},
		{ID: "0193a000-0000-7000-8000-000000000002", Kind: "table", TrashName: "project", OriginalName: "project"},
		{ID: "0193a000-0000-7000-8000-000000000003", Kind: "column", TrashName: "_trash_x", OriginalName: "x"}, // 所在表已不在模型中
	}, target, plan.Options{Key: st.Key, MigrationID: "mig_01JG2K8M4N6P8R0T2V4X6Z8B1C"}, plan.RiskHigh)
	if err != nil {
		t.Fatal(err)
	}
	ss := stepsOf(p, plan.StepPurge)
	if len(ss) != 3 || len(p.Steps) != 3 || p.Risk != plan.RiskHigh || ss[0].Phase != plan.PhasePurge || ss[0].TxnGroup == nil {
		t.Fatalf("清理计划 = %s", p.Text())
	}
	if !strings.Contains(ss[0].Statements[0], `DROP COLUMN IF EXISTS "_trash_t9q2w7e404"`) || !strings.Contains(ss[0].Statements[1], "'purged'") ||
		!strings.Contains(ss[1].Statements[0], `DROP TABLE IF EXISTS "app_crm_trash"."project"`) || len(ss[2].Statements) != 1 {
		t.Fatalf("语句 = %q", [][]string{ss[0].Statements, ss[1].Statements, ss[2].Statements})
	}
	if !strings.Contains(p.Text(), "phone") {
		t.Fatalf("说明应列出清理项:\n%s", p.Text())
	}
}

// 汇总函数（第 6.8 节：switch 阶段生成汇总函数；第 7.7 节）：新增 / 定义变化 → rollup_function，删除 → drop_function；风险低。
func TestRollupFunctionSteps(t *testing.T) {
	plain := st.Join(st.Application, st.Customer, st.Opportunity)
	rolled := st.Join(st.Application, st.CustomerRollups(), st.Opportunity)
	p := build(t, plain, rolled, plan.Options{})
	fs := stepsOf(p, plan.StepRollupFunction)
	if len(fs) != 2 || p.Risk != plan.RiskLow {
		t.Fatalf("步骤 = %+v 风险 = %s", fs, p.Risk)
	}
	for _, s := range fs {
		if s.Phase != plan.PhaseSwitch || s.Table != "customer" {
			t.Fatalf("步骤 = %+v", s)
		}
		mustContain(t, "汇总函数", strings.Join(s.Statements, "\n"), `SET LOCAL ROLE "zeokeel_app_crm_migrator"`, `CREATE OR REPLACE FUNCTION "app_crm_sys"."rollup_t9q2w7e401_`,
			`GRANT EXECUTE ON FUNCTION`, `SET LOCAL ROLE "zeokeel_app_crm_owner"`)
	}
	// 汇总函数在发布步骤之前（同一 switch 事务）。
	if last := p.Steps[len(p.Steps)-1]; last.Kind != plan.StepBackfillCalc {
		t.Fatalf("最后一步 = %s", last.Kind)
	}
	p = build(t, rolled, plain, plan.Options{})
	ds := stepsOf(p, plan.StepDropFunction)
	if len(ds) != 2 || ds[0].Phase != plan.PhaseSwitch {
		t.Fatalf("删除 = %+v", ds)
	}
	mustContain(t, "删除汇总函数", strings.Join(ds[0].Statements, "\n"), `DROP FUNCTION IF EXISTS "app_crm_sys"."rollup_t9q2w7e401_`)
}

func TestDescribeFunctionOps(t *testing.T) {
	f := &physical.Function{Name: "rollup_a_b"}
	if got := plan.Describe(diff.Op{Kind: diff.CreateFunction, Table: "customer", Function: f}); got != "生成汇总函数 rollup_a_b（对象 customer）" {
		t.Error(got)
	}
	if got := plan.Describe(diff.Op{Kind: diff.DropFunction, Table: "customer", Function: f}); got != "删除汇总函数 rollup_a_b（对象 customer）" {
		t.Error(got)
	}
}

// trash.restore（第 6.12 节）：对象从回收站移回业务 schema 的步骤排在 expand 最前；登记在最后的 switch 事务中置为 restored。
func TestRestoreSteps(t *testing.T) {
	src := st.Join(st.Application, st.Customer)
	p := build(t, src, src, plan.Options{Restore: &plan.RestoreItem{ID: "0193b3e0-0000-7000-8000-000000000001", Kind: "table", TrashName: "opportunity"}})
	rs := stepsOf(p, plan.StepRestore)
	if len(rs) != 2 || rs[0].Phase != plan.PhaseExpand || p.Steps[0].Kind != plan.StepRestore || rs[1].Phase != plan.PhaseSwitch {
		t.Fatalf("步骤 = %+v", p.Steps)
	}
	mustContain(t, "移回", rs[0].Statements[0], `ALTER TABLE "app_crm_trash"."opportunity" SET SCHEMA "app_crm"`)
	mustContain(t, "登记", rs[1].Statements[0], `SET status = 'restored', restored_at = now() WHERE id = '0193b3e0-0000-7000-8000-000000000001'`)
	p = build(t, src, src, plan.Options{Restore: &plan.RestoreItem{ID: "x", Kind: "column", TrashName: "_trash_a"}})
	if rs := stepsOf(p, plan.StepRestore); len(rs) != 1 || rs[0].Phase != plan.PhaseSwitch {
		t.Fatalf("字段恢复只登记（改名由 diff 的 rename 完成）: %+v", rs)
	}
	// 同一次删除产生的指向该对象的引用字段一并恢复：每个登记一个 switch 登记步骤。
	p = build(t, src, src, plan.Options{Restore: &plan.RestoreItem{ID: "t", Kind: "table", TrashName: "opportunity"},
		RestoreAlso: []plan.RestoreItem{{ID: "c1", Kind: "column", TrashName: "_trash_a"}, {ID: "c2", Kind: "column", TrashName: "_trash_b"}}})
	rs = stepsOf(p, plan.StepRestore)
	if len(rs) != 4 || rs[0].Phase != plan.PhaseExpand {
		t.Fatalf("一并恢复的步骤 = %+v", rs)
	}
	mustContain(t, "一并恢复", rs[2].Statements[0]+rs[3].Statements[0], `WHERE id = 'c1'`)
	mustContain(t, "一并恢复", rs[2].Statements[0]+rs[3].Statements[0], `WHERE id = 'c2'`)
}

// 中止（第 6.15 节）：发布之前的步骤带撤销语句，中止时按序号倒序执行，使数据库恢复为当前快照的结构。
func TestUndoStatements(t *testing.T) {
	idx := "  indexes:\n    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E4DD, fields: [name]}\n"
	v1 := st.Join(st.Application, st.Replace(st.Customer, "  schema:\n", idx+"  schema:\n"))
	idx2 := "  indexes:\n    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E4EE, fields: [email]}\n"
	v2 := st.Join(st.Application, st.Replace(st.Customer, "  schema:\n", idx2+"  schema:\n")+
		"      email: {type: string, title: 邮箱, x-zeokeel-id: "+st.CustPhoneID+"}\n", st.Opportunity)
	p := build(t, v1, v2, plan.Options{})
	undo := map[string]string{}
	for _, s := range p.Steps {
		undo[s.Kind] += strings.Join(s.Undo, ";")
	}
	mustContain(t, "create_table", undo[plan.StepCreateTable], `DROP TABLE IF EXISTS "app_crm"."opportunity"`)
	mustContain(t, "add_column", undo[plan.StepAddColumn], `ALTER TABLE IF EXISTS "app_crm"."customer" DROP COLUMN IF EXISTS "email"`)
	mustContain(t, "add_foreign_key", undo[plan.StepAddForeignKey], `DROP CONSTRAINT IF EXISTS "fk_t9q2w7e410_t9q2w7e412"`)
	mustContain(t, "cic", undo[plan.StepCIC], `DROP INDEX IF EXISTS "app_crm"."ix_t9q2w7e401_t9q2w7e4ee"`)
	mustContain(t, "drop_index", undo[plan.StepDropIndex], `CREATE INDEX IF NOT EXISTS "ix_t9q2w7e401_t9q2w7e4dd" ON "app_crm"."customer"`)
	if undo[plan.StepPublish] != "" {
		t.Fatal("发布步骤没有撤销")
	}
	o, n, opts := caseByName("add_not_null")
	p = build(t, o, n, opts)
	for _, s := range p.Steps {
		undo[s.Kind] = strings.Join(s.Undo, ";")
	}
	mustContain(t, "add_not_null", undo[plan.StepAddNotNull], `DROP CONSTRAINT IF EXISTS "nn_t9q2w7e401_`)
	mustContain(t, "transition_trigger", undo[plan.StepTransitionTrigger], `DROP TRIGGER IF EXISTS "tg_t9q2w7e401_2v4x6z8b1c" ON "app_crm"."customer"`,
		`DROP FUNCTION IF EXISTS "app_crm_sys"."tg_t9q2w7e401_2v4x6z8b1c"()`)
	src := st.Join(st.Application, st.Customer)
	p = build(t, src, src, plan.Options{Restore: &plan.RestoreItem{ID: "x", Kind: "table", TrashName: "opportunity"}})
	mustContain(t, "restore", strings.Join(p.Steps[0].Undo, ";"), `ALTER TABLE IF EXISTS "app_crm"."opportunity" SET SCHEMA "app_crm_trash"`)
}

// 第 6.6.1 节：6.6.2 表中没有 "严重" 的操作，发布计划的风险最高为 high（critical 只用于删除应用与漂移修复）。
func TestPublishRiskNeverCritical(t *testing.T) {
	for _, c := range cases {
		if p := build(t, c.old, c.new, c.opts); p.Risk == plan.RiskCritical {
			t.Errorf("%s 的风险为 critical", c.name)
		}
	}
}

// 索引定义变了、名字不变（例如旧快照的索引还没有追加 id，ADR-535）：先在临时名下 CREATE INDEX CONCURRENTLY 建好新索引，
// 再删旧索引并把新索引改回原名（swap_index），期间始终有可用的索引；不生成 "先删后建"。
func TestIndexRebuildKeepsIndex(t *testing.T) {
	in := diff.Input{CurApp: st.App(t, withOpp), TargetApp: st.App(t, withOpp)}
	target, err := physical.Compile(in.TargetApp, physical.Options{Key: st.Key, Content: st.Content(t, withOpp), Policies: st.RolePolicies{}})
	if err != nil {
		t.Fatal(err)
	}
	// 旧快照：同一份 DSL，但非唯一索引不带 id
	cur, err := physical.Compile(in.CurApp, physical.Options{Key: st.Key, Content: st.Content(t, withOpp), Policies: st.RolePolicies{}})
	if err != nil {
		t.Fatal(err)
	}
	opp := cur.Tables[st.OppID]
	for _, ix := range opp.Indexes {
		if n := len(ix.Columns); n > 1 && strings.HasPrefix(ix.Columns[n-1], "id") {
			ix.Columns = ix.Columns[:n-1]
		}
	}
	in.Cur, in.Target = cur, target
	p, err := plan.Build(diff.Diff(in), target, plan.Options{Key: st.Key, Timezone: "Asia/Shanghai", MigrationID: "mig_01JG2K8M4N6P8R0T2V4X6Z8B1C"})
	if err != nil {
		t.Fatal(err)
	}
	if d := stepsOf(p, plan.StepDropIndex); len(d) != 0 {
		t.Fatalf("重建索引不应先删后建:\n%s", p.Text())
	}
	cic, swap := stepsOf(p, plan.StepCIC), stepsOf(p, plan.StepSwapIndex)
	if len(cic) == 0 || len(swap) != len(cic) {
		t.Fatalf("每个重建的索引应有一个 CIC 与一个 swap_index:\n%s", p.Text())
	}
	var found bool
	for i, c := range cic {
		s := swap[i]
		if c.Phase != plan.PhaseOnline || s.Phase != plan.PhaseOnline || s.Seq < c.Seq {
			t.Fatalf("swap 应在 CIC 之后、都在 online: %+v %+v", c, s)
		}
		if !strings.HasSuffix(c.DoneCheck.Index, "_zkn") || s.DoneCheck.Index+"_zkn" != c.DoneCheck.Index {
			t.Fatalf("CIC 应建在临时名 <原名>_zkn 下: %+v / %+v", c.DoneCheck, s.DoneCheck)
		}
		if c.DoneCheck.Index == "ix_t9q2w7e410_t9q2w7e420_zkn" {
			found = true
			mustContain(t, "CIC", c.Statements[0], `CREATE INDEX CONCURRENTLY "ix_t9q2w7e410_t9q2w7e420_zkn" ON "app_crm"."opportunity" ("customer", "stage", "id")`)
			mustContain(t, "swap", strings.Join(s.Statements, "\n"),
				`DROP INDEX CONCURRENTLY IF EXISTS "app_crm"."ix_t9q2w7e410_t9q2w7e420"`,
				`ALTER INDEX IF EXISTS "app_crm"."ix_t9q2w7e410_t9q2w7e420_zkn" RENAME TO "ix_t9q2w7e410_t9q2w7e420"`)
			// 中止：先改回临时名，再按旧定义补回原索引，最后删临时索引（倒序执行）
			mustContain(t, "swap 撤销", strings.Join(s.Undo, "\n"),
				`ALTER INDEX IF EXISTS "app_crm"."ix_t9q2w7e410_t9q2w7e420" RENAME TO "ix_t9q2w7e410_t9q2w7e420_zkn"`,
				`CREATE INDEX IF NOT EXISTS "ix_t9q2w7e410_t9q2w7e420" ON "app_crm"."opportunity" ("customer", "stage")`)
		}
	}
	if !found {
		t.Fatalf("应重建普通索引:\n%s", p.Text())
	}
}

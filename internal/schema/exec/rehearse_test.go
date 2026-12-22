package exec

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
)

// rehearseInput 生成从当前快照到 src 的计划（不写迁移），作为预演输入。
func (a *testApp) rehearseInput(src string) RehearseInput {
	a.t.Helper()
	src = a.src(src)
	cur, curApp := a.current()
	target := st.AppKey(a.t, src, a.key)
	tm, err := physical.Compile(target, physical.Options{Key: a.key, Content: st.Content(a.t, src), Policies: st.RolePolicies{}, Prev: cur})
	if err != nil {
		a.t.Fatal(err)
	}
	p, err := plan.Build(diff.Diff(diff.Input{Cur: cur, Target: tm, CurApp: curApp, TargetApp: target}), tm,
		plan.Options{Key: a.key, Timezone: "Asia/Shanghai", MigrationID: "mig_01JF8Z6X3T8ZK4MNT9Q2W7E4RR"})
	if err != nil {
		a.t.Fatal(err)
	}
	return RehearseInput{Key: a.key, Timezone: "Asia/Shanghai", Cur: cur, CurApp: curApp, Target: tm, Plan: p, SampleRows: 2}
}

// shadowSchemas 返回仍存在的临时 schema。
func (a *testApp) shadowSchemas() []string {
	a.t.Helper()
	var out []string
	err := store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.MigratorRole},
		func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT nspname FROM pg_namespace WHERE nspname LIKE $1 ORDER BY 1`, "app_"+a.key+"_shadow_%")
			if err != nil {
				return err
			}
			out, err = pgx.CollectRows(rows, pgx.RowTo[string])
			return err
		})
	if err != nil {
		a.t.Fatal(err)
	}
	return out
}

// 预演（第 6.6.5 节）：在临时 schema 中按当前快照重建结构、抽样复制数据，执行计划的结构步骤，
// 报告每步耗时与锁、与目标模型比对，结束后删除临时 schema；生产 schema 不变。
func TestRehearse(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, st.Customer, st.Opportunity))
	for i := 0; i < 3; i++ {
		cid := uuid.Must(uuid.NewV7())
		a.exec(`INSERT INTO `+a.names.Schema+`.customer (id, created_at, created_by, updated_at, updated_by, name) VALUES ($2, now(), $1, now(), $1, 'c')`, a.actor, cid)
		a.exec(`INSERT INTO `+a.names.Schema+`.opportunity (created_at, created_by, updated_at, updated_by, name, customer, amount) VALUES (now(), $1, now(), $1, $3, $2, 10)`, a.actor, cid, fmt.Sprint("o", i))
	}
	idx := "  indexes:\n    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E4DD, fields: [name]}\n"
	v2 := st.Join(st.Application, st.Replace(st.CustomerRollups(), "  schema:\n", idx+"  schema:\n"), st.Opportunity)
	in := a.rehearseInput(v2)
	in.Suffix = "abc12345"
	r, err := a.ex.Rehearse(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK || r.Error != "" || len(r.Differences) != 0 {
		t.Fatalf("预演应成功: %+v", r)
	}
	if r.Shadow != "app_"+a.key+"_shadow_abc12345" || r.SampleRows["customer"] != 2 || r.SampleRows["opportunity"] == 0 {
		t.Fatalf("预演结果 = %+v", r)
	}
	var cic, publish *RehearsalStep
	for i, s := range r.Steps {
		switch s.Kind {
		case plan.StepCIC:
			cic = &r.Steps[i]
		case plan.StepPublish:
			publish = &r.Steps[i]
		}
	}
	if cic == nil || cic.Error != "" || cic.Skipped != "" || !hasLock(cic.Locks, "customer", "ShareLock") {
		t.Fatalf("CIC 步骤 = %+v", cic)
	}
	if publish == nil || publish.Skipped == "" {
		t.Fatalf("发布步骤应跳过: %+v", publish)
	}
	if s := a.shadowSchemas(); len(s) != 0 {
		t.Fatalf("临时 schema 未清理: %v", s)
	}
	// 生产结构不变：仍与当前快照一致，汇总函数没有建到生产 schema。
	a.assertMatches()
	var fns int
	a.rw(func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1 AND p.proname LIKE 'rollup%'`,
			a.names.SysSchema).Scan(&fns)
	})
	if fns != 0 {
		t.Fatalf("生产 schema 中出现了汇总函数 %d 个", fns)
	}

	// 失败的步骤：报告错误与步骤，之后的步骤不执行，临时 schema 同样清理。
	bad := a.rehearseInput(v2)
	bad.Plan.Steps = append([]plan.Step{{Seq: 0, Kind: plan.StepAddColumn, Phase: plan.PhaseExpand, Supported: true,
		Statements: []string{`ALTER TABLE "app_` + a.key + `"."nope" ADD COLUMN x int`}}}, bad.Plan.Steps...)
	r, err = a.ex.Rehearse(ctx, bad)
	if err != nil {
		t.Fatal(err)
	}
	if r.OK || len(r.Steps) != 1 || !strings.Contains(r.Steps[0].Error, "nope") || !strings.Contains(r.Error, "#0") {
		t.Fatalf("失败的预演 = %+v", r)
	}
	if !strings.Contains(r.Steps[0].Statement, "_shadow_") {
		t.Fatalf("失败语句应已改写到临时 schema: %s", r.Steps[0].Statement)
	}
	if s := a.shadowSchemas(); len(s) != 0 {
		t.Fatalf("失败后临时 schema 未清理: %v", s)
	}
}

func hasLock(ls []RehearsalLock, table, mode string) bool {
	for _, l := range ls {
		if l.Table == table && l.Mode == mode {
			return true
		}
	}
	return false
}

// 改写：只改写应用的四个 schema（含函数体），不改写角色名与 round_half_even。
func TestShadowRewrite(t *testing.T) {
	n, _ := store.AppNamesFor("crm")
	rw := newShadow(n, "x1234567").rewrite
	got := rw(`UPDATE "app_crm"."c" SET a = (SELECT 1 FROM app_crm_sys.t, "app_crm_trash".x, "app_crm_bi".v) ` +
		`GRANT EXECUTE TO "zeokeel_app_crm_rw" WHERE "app_crm_sys".round_half_even(1, 0) = app_crm_sys.round_half_even(1, 0) AND z = 'app_crmx'`)
	want := `UPDATE "app_crm_shadow_x1234567"."c" SET a = (SELECT 1 FROM app_crm_shadow_x1234567_sys.t, "app_crm_shadow_x1234567_trash".x, ` +
		`"app_crm_shadow_x1234567_bi".v) GRANT EXECUTE TO "zeokeel_app_crm_rw" WHERE "app_crm_sys".round_half_even(1, 0) = app_crm_sys.round_half_even(1, 0) AND z = 'app_crmx'`
	if got != want {
		t.Fatalf("改写\n got %s\nwant %s", got, want)
	}
	if s := randomSuffix(); len(s) != 8 || strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
		t.Fatalf("随机后缀 = %q", s)
	}
}

// TestRehearseFileField：附件字段的外键引用系统 schema 的 files 表；临时系统 schema 中的副本要带主键，
// 否则含附件字段的应用每次预演都在加外键时失败（ADR-508，由 DSL 变异测试发现）。
func TestRehearseFileField(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, st.Customer))
	file := "      contract: {type: string, format: uuid, title: 合同, x-zeokeel-type: file, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4FF}\n"
	v2 := st.Join(st.Application, st.Replace(st.Customer, "        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E403\n", "        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E403\n"+file))
	r, err := a.ex.Rehearse(ctx, a.rehearseInput(v2))
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK || len(r.Differences) != 0 {
		t.Fatalf("含附件字段的预演应成功: %s %v", r.Error, r.Differences)
	}
}

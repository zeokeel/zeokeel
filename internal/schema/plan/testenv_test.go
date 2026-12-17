package plan_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/plan"
)

// 测试策略（第 6.20.2 节）：不备份；删除的字段、对象登记回收站后立即到期（trashDays = 0）。
func TestTestPolicyNoBackupImmediatePurge(t *testing.T) {
	o, n, opts := caseByName("drop_column")
	opts.NoBackup, opts.ImmediatePurge = true, true
	p := build(t, o, n, opts)
	if bk := stepsOf(p, plan.StepBackup); len(bk) != 0 {
		t.Fatalf("测试策略不应备份：%+v", bk)
	}
	if strings.Contains(strings.Join(p.Notes, "\n"), "备份反映") {
		t.Fatal("不备份时不应有备份说明")
	}
	tc := stepsOf(p, plan.StepTrashColumn)
	if len(tc) != 1 {
		t.Fatal(p.Text())
	}
	mustContain(t, "立即到期", strings.Join(tc[0].Statements, "\n"), "interval '0 days'")
	// 正式版：按 trashDays（默认 30 天）
	o, n, opts = caseByName("drop_column")
	p = build(t, o, n, opts)
	mustContain(t, "正式版回收站", strings.Join(stepsOf(p, plan.StepTrashColumn)[0].Statements, "\n"), "interval '30 days'")
	if len(stepsOf(p, plan.StepBackup)) != 1 {
		t.Fatal("正式版高风险计划应备份")
	}
}

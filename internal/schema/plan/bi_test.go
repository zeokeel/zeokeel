package plan_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/bi"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
)

// 第 6.18 节：BI 视图的删除在 switch 事务最前、开启与重建在 switch 末尾（发布之前）；说明并入计划；首次开启风险为高。
func TestBuildBISteps(t *testing.T) {
	bp := &bi.Plan{Key: "crm", Enable: true, Enabling: true,
		Drop: []string{`DROP VIEW IF EXISTS "app_crm_bi"."customer"`}, Create: []string{`CREATE VIEW v`, `GRANT SELECT ON v TO r`},
		Notes: []string{"BI 视图 customer 重建；移除或改名的列：level"}}
	p := build(t, base, base+phone, plan.Options{BI: bp})
	var kinds []string
	for _, s := range p.Steps {
		if s.Phase == plan.PhaseSwitch {
			kinds = append(kinds, s.Kind)
		}
	}
	want := []string{plan.StepBIDropViews, plan.StepBIEnable, plan.StepBICreateViews, plan.StepPublish}
	if !slices.Equal(kinds, want) {
		t.Fatalf("switch 步骤 = %v，want %v", kinds, want)
	}
	for _, s := range p.Steps {
		switch s.Kind {
		case plan.StepBIDropViews:
			if !slices.Equal(s.Statements, bp.Drop) {
				t.Errorf("drop = %v", s.Statements)
			}
		case plan.StepBICreateViews:
			if !slices.Equal(s.Statements, bp.Create) {
				t.Errorf("create = %v", s.Statements)
			}
		}
	}
	if !slices.Contains(p.Notes, bp.Notes[0]) || p.Risk != plan.RiskHigh || !strings.Contains(strings.Join(p.Notes, "\n"), "不做应用层的行级、字段级权限裁剪") {
		t.Fatalf("notes = %v risk = %s", p.Notes, p.Risk)
	}
	if !strings.Contains(p.Text(), "level") {
		t.Fatal("计划文本包含 BI 说明")
	}
}

func TestBuildBIEmpty(t *testing.T) {
	p := build(t, base, base+phone, plan.Options{BI: &bi.Plan{Key: "crm", Drop: []string{}, Create: []string{}, Notes: []string{}}})
	for _, s := range p.Steps {
		if strings.HasPrefix(s.Kind, "bi_") {
			t.Fatalf("空的 BI 计划不生成步骤：%v", s.Kind)
		}
	}
	if p.Risk == plan.RiskHigh {
		t.Fatal("未开启 BI 不提高风险")
	}
}

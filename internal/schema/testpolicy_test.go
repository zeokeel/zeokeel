package schema

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
)

// 第 6.20.2 节 "测试策略" 差异表：每一行一个用例。
func TestMigrationPolicyTable(t *testing.T) {
	prod, test := PolicyFor(contract.EnvProd), PolicyFor(contract.EnvTest)
	rows := []struct {
		name       string
		prod, test any
		wantP      any
		wantT      any
	}{
		{"确认：正式版按风险人工确认，测试版无", prod.Confirm, test.Confirm, true, false},
		{"备份：正式版高风险步骤前备份，测试版不备份", prod.Backup, test.Backup, true, false},
		{"回收站：测试版立即入队清理（trashDays = 0）", prod.ImmediatePurge, test.ImmediatePurge, false, true},
		{"别名保留期：测试版为 0", prod.AliasDays == nil, test.AliasDays != nil && *test.AliasDays == 0, true, true},
		{"contract 阶段：测试版不等待别名期满", prod.WaitAliasExpiry, test.WaitAliasExpiry, true, false},
		{"发布前回填、预检、锁超时：相同", prod.Preflight && prod.Backfill, test.Preflight && test.Backfill, true, true},
		{"漂移检测：测试版不检查", prod.DriftCheck, test.DriftCheck, true, false},
		{"secretRef 存在性：测试版跳过", prod.CheckSecretRefs, test.CheckSecretRefs, true, false},
		{"迁移风险上限：正式版 ≤ high，测试版不限", prod.MaxRisk, test.MaxRisk, plan.RiskHigh, plan.Risk("")},
		{"BI 视图：测试环境不提供", prod.BI, test.BI, true, false},
	}
	for _, r := range rows {
		if r.prod != r.wantP || r.test != r.wantT {
			t.Errorf("%s：正式版 %v（期望 %v），测试版 %v（期望 %v）", r.name, r.prod, r.wantP, r.test, r.wantT)
		}
	}
}

// 测试策略落到计划选项上。
func TestPolicyPlanOptions(t *testing.T) {
	var o plan.Options
	PolicyFor(contract.EnvTest).applyPlan(&o)
	if !o.NoBackup || !o.ImmediatePurge {
		t.Fatalf("测试策略的计划选项 = %+v", o)
	}
	o = plan.Options{}
	PolicyFor(contract.EnvProd).applyPlan(&o)
	if o.NoBackup || o.ImmediatePurge {
		t.Fatalf("正式版的计划选项 = %+v", o)
	}
	if err := PolicyFor(contract.EnvProd).checkRisk(plan.RiskHigh); err != nil {
		t.Fatal(err)
	}
	if err := PolicyFor(contract.EnvProd).checkRisk(plan.RiskCritical); err == nil {
		t.Fatal("正式版计划风险不得超过 high")
	}
	if err := PolicyFor(contract.EnvTest).checkRisk(plan.RiskCritical); err != nil {
		t.Fatal("测试版不限风险")
	}
}

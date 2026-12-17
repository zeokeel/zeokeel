package schema

import (
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
)

// MigrationPolicy 是迁移引擎按环境区分的策略（第 6.20.2 节 "测试策略"）。正式版与测试版的差异全部列在这里；
// 由应用引用的环境（store.AppNames.Env）选择，迁移引擎的其余流程两环境相同。
type MigrationPolicy struct {
	Env contract.Env
	// Confirm：发布需要按风险人工确认（由 registry 对 <app>.dsl.publish 执行）；测试环境的同步是后台任务，不确认。
	Confirm bool
	// Backup：高风险步骤前备份小表（第 6.16 节）。
	Backup bool
	// ImmediatePurge：删除的字段、对象移入回收站后立即到期并清理（相当于 trashDays = 0）。
	ImmediatePurge bool
	// AliasDays 非 nil 时覆盖 retention.aliasDays（测试版为 0：改名后旧名立即失效）。
	AliasDays *int
	// WaitAliasExpiry：contract 阶段等待别名期满（测试版没有别名，各实例加载新快照后立即执行）。
	WaitAliasExpiry bool
	// Preflight、Backfill：预检与发布前回填（两环境相同，锁超时同样相同）。
	Preflight, Backfill bool
	// DriftCheck：发布前检查结构漂移（第 6.14 节）；测试版结构异常时以重置恢复。
	DriftCheck bool
	// CheckSecretRefs：发布校验第 5 步检查 secretRef 存在（测试环境不执行 Webhook 与连接器）。
	CheckSecretRefs bool
	// MaxRisk 是计划风险上限；空表示不限。
	MaxRisk plan.Risk
	// BI：生成 BI 视图与登录角色（第 6.18 节）；测试环境不提供。
	BI bool
}

// PolicyFor 返回环境的迁移策略。
func PolicyFor(env contract.Env) MigrationPolicy {
	if env.IsTest() {
		zero := 0
		return MigrationPolicy{Env: env, ImmediatePurge: true, AliasDays: &zero, Preflight: true, Backfill: true}
	}
	return MigrationPolicy{Env: env, Confirm: true, Backup: true, WaitAliasExpiry: true, Preflight: true, Backfill: true,
		DriftCheck: true, CheckSecretRefs: true, MaxRisk: plan.RiskHigh, BI: true}
}

// applyPlan 把策略写入计划选项。
func (p MigrationPolicy) applyPlan(o *plan.Options) {
	o.NoBackup = !p.Backup
	o.ImmediatePurge = p.ImmediatePurge
	if !p.BI {
		o.BI = nil
	}
}

// checkRisk 检查计划风险不超过上限。
func (p MigrationPolicy) checkRisk(r plan.Risk) error {
	if p.MaxRisk != "" && r.Rank() > p.MaxRisk.Rank() {
		return contract.Errorf(contract.CodeConflict, "迁移计划风险 %s 超过上限 %s", r, p.MaxRisk)
	}
	return nil
}

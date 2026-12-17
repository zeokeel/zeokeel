package templates

import "testing"

// 报销审批示范组织审批能力（ADR-072、073）：逐级上级到总监、超过 5 万财务会签、通过后抄送财务。
func TestExpenseApprovalUsesOrgFeatures(t *testing.T) {
	app := mustApp(t, "expense")
	var steps = map[string]bool{}
	for _, ap := range app.Approvals {
		if ap.Metadata.Name != "claim_approval" {
			continue
		}
		if ap.Spec.Dedupe != "adjacent" {
			t.Errorf("dedupe = %q", ap.Spec.Dedupe)
		}
		for _, s := range ap.Spec.Steps {
			if len(s.Assignees) == 1 && s.Assignees[0].ManagerChain != nil && s.Assignees[0].ManagerChain.UntilLevel != "" {
				steps["chain"] = true
			}
			if len(s.Parallel) >= 2 && s.Join == "all" {
				steps["parallel"] = true
			}
			if len(s.CC) > 0 {
				steps["cc"] = true
			}
		}
	}
	for _, k := range []string{"chain", "parallel", "cc"} {
		if !steps[k] {
			t.Errorf("报销审批缺少 %s", k)
		}
	}
}

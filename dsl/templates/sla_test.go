package templates

import (
	"strings"
	"testing"
)

// itsm 的服务时限按工作日历计时（ADR-091），oa 的请假单给出工作日天数（ADR-090）。
func TestWorkCalendarTemplates(t *testing.T) {
	itsm := mustApp(t, "itsm")
	if itsm.Application.Spec.Calendar != "default" {
		t.Errorf("itsm 应指定默认日历：%q", itsm.Application.Spec.Calendar)
	}
	ticket := itsm.Object("ticket")
	if len(ticket.Spec.SLA) != 2 || ticket.Spec.SLA[0].Name != "response" || ticket.Spec.SLA[1].Name != "resolve" {
		t.Fatalf("ticket 应有首次响应与解决时限：%+v", ticket.Spec.SLA)
	}
	r := ticket.Spec.SLA[1]
	if r.Fields == nil || r.Fields.Due != "due_at" || r.Fields.State != "resolve_sla" || r.WarnBefore != "1h" ||
		r.OnBreach == nil || r.OnBreach.Notify == nil || r.OnBreach.Notify.ToRole != "it_manager" {
		t.Errorf("解决时限：%+v", r)
	}
	if f := ticket.Field("due_at"); f == nil || f.XFormula != "" {
		t.Error("due_at 由服务时限写回，不再是公式")
	}
	for _, w := range itsm.Workflows {
		if w.Metadata.Name == "remind_sla" {
			t.Error("逐单超时提醒已由服务时限代替")
		}
	}
	leave := mustApp(t, "oa").Object("leave_request")
	if f := leave.Field("workdays"); f == nil || !strings.Contains(f.XFormula, "workdaysBetween(") {
		t.Errorf("请假单应有按工作日历计算的工作日天数：%+v", f)
	}
}

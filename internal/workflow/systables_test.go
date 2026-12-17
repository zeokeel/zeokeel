package workflow

import (
	"strings"
	"testing"
)

func TestSysTablesDDL(t *testing.T) {
	sql, err := SysTablesDDL("crm")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"app_crm_sys.outbox", "app_crm_sys.flow_instance", "app_crm_sys.flow_step",
		"app_crm_sys.approval_instance", "app_crm_sys.approval_task", "app_crm_sys.webhook_state", `TO zeokeel_app_crm_rw`} {
		if !strings.Contains(sql, want) {
			t.Errorf("缺少 %s", want)
		}
	}
	if strings.Contains(sql, "{{") {
		t.Error("占位符未替换")
	}
	if _, err := SysTablesDDL("Bad-Key"); err == nil {
		t.Error("非法 key 应报错")
	}
}

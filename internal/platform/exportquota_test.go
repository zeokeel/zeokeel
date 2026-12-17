package platform

import (
	"encoding/json"
	"testing"
)

// quota.export_rows_per_day.roles：{"<应用 key>": {"<角色名>": 正整数}}（第 8.12 节按角色覆盖导出额度）。
func TestValidateExportRoleQuotas(t *testing.T) {
	for _, ok := range []string{`{}`, `{"crm": {}}`, `{"crm": {"sales": 500, "admin": 1000000}, "hr": {"hr_admin": 1}}`} {
		if err := validateSetting(SettingExportRowsByRole, json.RawMessage(ok)); err != nil {
			t.Errorf("%s 应合法：%v", ok, err)
		}
	}
	for _, bad := range []string{`5`, `[]`, `{"crm": 5}`, `{"crm": {"sales": 0}}`, `{"crm": {"sales": 1.5}}`,
		`{"crm": {"sales": "10"}}`, `{"crm": {"": 10}}`, `{"": {"sales": 10}}`} {
		if err := validateSetting(SettingExportRowsByRole, json.RawMessage(bad)); err == nil {
			t.Errorf("%s 应被拒绝", bad)
		}
	}
}

func TestParseExportRoleQuotas(t *testing.T) {
	m, err := ParseExportRoleQuotas(json.RawMessage(`{"crm": {"sales": 500}}`))
	if err != nil || m["crm"]["sales"] != 500 {
		t.Fatalf("%v %v", m, err)
	}
	if m, err := ParseExportRoleQuotas(nil); err != nil || m != nil {
		t.Fatalf("未设置: %v %v", m, err)
	}
}

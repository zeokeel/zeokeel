package platform

import (
	"encoding/json"
	"errors"
	"fmt"
)

// SettingExportRowsByRole 是按角色覆盖的导出额度（第 8.12 节）：{"<应用 key>": {"<角色名>": 每人每天行数}}。
const SettingExportRowsByRole = "quota.export_rows_per_day.roles"

// ParseExportRoleQuotas 解析并校验 quota.export_rows_per_day.roles；raw 为空（未设置）时返回 nil。
func ParseExportRoleQuotas(raw json.RawMessage) (map[string]map[string]int, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var m map[string]map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, errors.New(`必须是 {"<应用 key>": {"<角色名>": 正整数}} 形式的对象`)
	}
	out := make(map[string]map[string]int, len(m))
	for app, roles := range m {
		if app == "" {
			return nil, errors.New("应用 key 不能为空")
		}
		out[app] = make(map[string]int, len(roles))
		for role, n := range roles {
			if role == "" {
				return nil, fmt.Errorf("应用 %s 的角色名不能为空", app)
			}
			if !positiveNumber(n, true) || n.(float64) > 1<<31-1 {
				return nil, fmt.Errorf("应用 %s 角色 %s 的额度必须是正整数", app, role)
			}
			out[app][role] = int(n.(float64))
		}
	}
	return out, nil
}

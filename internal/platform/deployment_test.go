package platform

import (
	"encoding/json"
	"testing"
)

// 部署环境标识的设置校验（ADR-097）：标识为不超过 20 个字的文本；颜色为预设色名或 #RRGGBB。
func TestValidateDeploymentSettings(t *testing.T) {
	cases := []struct {
		key, value string
		ok         bool
	}{
		{SettingEnvLabel, `"测试环境"`, true},
		{SettingEnvLabel, `""`, true},
		{SettingEnvLabel, `"一二三四五六七八九十一二三四五六七八九十一"`, false},
		{SettingEnvLabel, `1`, false},
		{SettingEnvColor, `"orange"`, true},
		{SettingEnvColor, `"#1677ff"`, true},
		{SettingEnvColor, `"#12345"`, false},
		{SettingEnvColor, `"pink;"`, false},
		{SettingEnvColor, `""`, true},
	}
	for _, c := range cases {
		err := validateSetting(c.key, json.RawMessage(c.value))
		if (err == nil) != c.ok {
			t.Errorf("%s = %s: err = %v, want ok = %v", c.key, c.value, err, c.ok)
		}
	}
}

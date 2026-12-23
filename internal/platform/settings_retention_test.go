package platform

import (
	"encoding/json"
	"testing"
)

// 网络日志的保留天数不得低于 180 天（《网络安全法》第二十一条，ADR-525）；0 表示永久保留。
func TestNetworkLogRetentionSettingFloor(t *testing.T) {
	for _, key := range []string{"audit.retention_days", "call_log.retention_days", "agent.activity_retention_days"} {
		for _, v := range []string{`179`, `30`, `1`, `-1`, `180.5`, `"365"`} {
			if err := validateSetting(key, json.RawMessage(v)); err == nil {
				t.Errorf("%s = %s 应被拒绝", key, v)
			}
		}
		for _, v := range []string{`0`, `180`, `365`, `3650`} {
			if err := validateSetting(key, json.RawMessage(v)); err != nil {
				t.Errorf("%s = %s 应接受: %v", key, v, err)
			}
		}
	}
}

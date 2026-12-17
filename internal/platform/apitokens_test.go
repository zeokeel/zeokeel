package platform

import (
	"encoding/json"
	"testing"
)

// api_token.* 设置按类型校验（第 15.1.2 节，ADR-080）。
func TestValidateAPITokenSettings(t *testing.T) {
	ok := map[string]string{"api_token.enabled": `false`, "api_token.allow_mcp": `true`, "api_token.max_days": `90`, "api_token.service_max_days": `3650`}
	for k, v := range ok {
		if err := validateSetting(k, json.RawMessage(v)); err != nil {
			t.Errorf("%s=%s: %v", k, v, err)
		}
	}
	bad := map[string]string{"api_token.enabled": `"yes"`, "api_token.allow_mcp": `1`, "api_token.max_days": `0`, "api_token.service_max_days": `3651`}
	for k, v := range bad {
		if err := validateSetting(k, json.RawMessage(v)); err == nil {
			t.Errorf("%s=%s 应被拒绝", k, v)
		}
	}
	if err := validateSetting("api_token.max_days", json.RawMessage(`1.5`)); err == nil {
		t.Error("非整数")
	}
}

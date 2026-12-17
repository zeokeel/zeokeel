package platform

import (
	"encoding/json"
	"strings"
	"testing"
)

// 企业分词词典 search.custom_words（第 13.2.1 节、第 15.1.2 节、ADR-057）。
func TestValidateSearchCustomWords(t *testing.T) {
	many := make([]string, MaxCustomWords+1)
	for i := range many {
		many[i] = "词" + strings.Repeat("x", i%5) + string(rune('a'+i%26))
	}
	for _, bad := range []any{
		"泽珂云", []any{1}, []string{"含 空格"}, []string{""}, []string{strings.Repeat("长", 33)}, many, nil,
	} {
		raw, _ := json.Marshal(bad)
		if err := validateSetting(SettingSearchCustomWords, raw); err == nil {
			t.Errorf("应拒绝 %s", raw)
		}
	}
	for _, ok := range []any{[]string{}, []string{"泽珂云", "华东大区", "ZK-Cloud"}} {
		raw, _ := json.Marshal(ok)
		if err := validateSetting(SettingSearchCustomWords, raw); err != nil {
			t.Errorf("应接受 %s: %v", raw, err)
		}
	}
}

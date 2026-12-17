package platform

import (
	"context"
	"encoding/json"
	"testing"
)

// platform.assistant.status 的 personal 字段（工作台个人助理可用性，向后兼容扩展）。
func TestAssistantStatusPersonal(t *testing.T) {
	cases := []struct {
		name       string
		configured *bool
		disabled   bool
		want       string
	}{
		{"未注入配置", nil, false, `{"available":false,"reason":"not_configured"}`},
		{"未配置", new(false), false, `{"available":false,"reason":"not_configured"}`},
		{"已配置", new(true), false, `{"available":true}`},
		{"总开关关闭", new(true), true, `{"available":false,"reason":"disabled"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Service{}
			if c.configured != nil {
				v := *c.configured
				s.d.AssistantConfigured = func(context.Context) (bool, error) { return v, nil }
			}
			s.SetAssistantEnabled(!c.disabled)
			res, err := s.assistantStatus(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(res.Value)
			var out struct {
				Configured *bool           `json:"configured"`
				Personal   json.RawMessage `json:"personal"`
			}
			if err := json.Unmarshal(b, &out); err != nil {
				t.Fatal(err)
			}
			if out.Configured == nil {
				t.Fatalf("configured 字段缺失：%s", b)
			}
			if string(out.Personal) != c.want {
				t.Fatalf("personal = %s，want %s", out.Personal, c.want)
			}
		})
	}
	// outSchema 增加 personal 属性但不 required
	specs := (&Service{}).assistantStatusSpecs()
	var sch struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(specs[0].Output, &sch); err != nil {
		t.Fatal(err)
	}
	if _, ok := sch.Properties["personal"]; !ok || len(sch.Required) != 1 || sch.Required[0] != "configured" {
		t.Fatalf("outSchema = %s", specs[0].Output)
	}
}

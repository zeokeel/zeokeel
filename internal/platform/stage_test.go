package platform

import "testing"

func TestMinStage(t *testing.T) {
	cases := []struct{ a, b, want string }{
		{StageWrite, StageReadonly, StageReadonly},
		{StageWriteConfirm, StageWrite, StageWriteConfirm},
		{StageOff, StageWrite, StageOff},
		{StageReadonly, StageWriteConfirm, StageReadonly},
	}
	for _, c := range cases {
		if got := MinStage(c.a, c.b); got != c.want {
			t.Errorf("MinStage(%s, %s) = %s, want %s", c.a, c.b, got, c.want)
		}
	}
}

func TestClientStage(t *testing.T) {
	pol := map[string]ClientPolicy{
		"agent-a": {MaxStage: StageReadonly},
		"agent-b": {Apps: []string{"crm"}, MaxStage: StageWriteConfirm},
	}
	cases := []struct{ client, app, want string }{
		{"agent-a", "crm", StageReadonly},
		{"agent-a", "oa", StageReadonly},
		{"agent-b", "crm", StageWriteConfirm},
		{"agent-b", "oa", StageOff},  // 不在允许列表中
		{"other", "crm", StageWrite}, // 没有策略
	}
	for _, c := range cases {
		if got := clientStage(pol, c.client, c.app); got != c.want {
			t.Errorf("clientStage(%s, %s) = %s, want %s", c.client, c.app, got, c.want)
		}
	}
}

func TestParseClientPolicy(t *testing.T) {
	if _, err := ParseClientPolicy([]byte(`{"a":{"maxStage":"write"}}`)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`[]`, `{"a":{"maxStage":"admin"}}`, `{"a":{}}`, `{"":{"maxStage":"off"}}`} {
		if _, err := ParseClientPolicy([]byte(bad)); err == nil {
			t.Errorf("%s 应校验失败", bad)
		}
	}
}

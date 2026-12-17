package platform

import (
	"encoding/json"
	"slices"
	"testing"
)

// ADR-083：企业微信、钉钉、飞书的厂商登录配置（IMConfig），严格解码、按类型校验并补默认值。
func TestNormalizeIMConfig(t *testing.T) {
	ok := map[string]struct{ kind, cfg string }{
		"企业微信":  {IdPKindWeCom, `{"clientId":"ww-corp","agentId":"1000002","linkEmail":true}`},
		"钉钉":    {IdPKindDingTalk, `{"clientId":"ding-key","agentId":"3000001","corpId":"dingcorp","messaging":true}`},
		"钉钉只登录": {IdPKindDingTalk, `{"clientId":"ding-key"}`},
		"飞书":    {IdPKindFeishu, `{"clientId":"cli_x","domain":"lark","subjectField":"union_id","messaging":true,"messageKinds":["approval","system","sla"]}`},
	}
	for name, c := range ok {
		out, err := normalizeIdPConfig(c.kind, json.RawMessage(c.cfg))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var m IMConfig
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatal(err)
		}
		if !m.QR() || !m.InApp() {
			t.Errorf("%s: qrLogin、inAppLogin 默认应为 true: %s", name, out)
		}
		if c.kind == IdPKindFeishu && name == "飞书" && (m.Domain != "lark" || m.Subject() != "union_id") {
			t.Errorf("%s: %s", name, out)
		}
		if c.kind == IdPKindDingTalk && !slices.Equal(m.Kinds(), []string{"approval", "mention"}) {
			t.Errorf("%s: messageKinds 默认应为 approval、mention: %v", name, m.Kinds())
		}
	}
	// ADR-422：扫码与客户端内免登都关闭 = 不用于登录（只用于通讯录 / 通知），允许保存
	if _, err := normalizeIdPConfig(IdPKindFeishu, json.RawMessage(`{"clientId":"c","qrLogin":false,"inAppLogin":false}`)); err != nil {
		t.Errorf("两种登录都关（不用于登录）应允许: %v", err)
	}
	var nl IMConfig
	_ = json.Unmarshal([]byte(`{"clientId":"c","qrLogin":false,"inAppLogin":false}`), &nl)
	if nl.LoginEnabled() {
		t.Error("两种登录都关时 LoginEnabled 应为 false")
	}
	var f IMConfig
	out, _ := normalizeIdPConfig(IdPKindFeishu, json.RawMessage(`{"clientId":"cli_x"}`))
	_ = json.Unmarshal(out, &f)
	if f.Domain != "feishu" || f.Subject() != "user_id" {
		t.Errorf("飞书默认 domain = feishu、subjectField = user_id: %s", out)
	}

	bad := map[string]struct{ kind, cfg string }{
		"未知字段":           {IdPKindWeCom, `{"clientId":"ww","agentId":"1","issuer":"https://x"}`},
		"缺 clientId":     {IdPKindFeishu, `{}`},
		"企微缺 agentId":    {IdPKindWeCom, `{"clientId":"ww"}`},
		"企微 agentId 非数字": {IdPKindWeCom, `{"clientId":"ww","agentId":"abc"}`},
		"钉钉通知缺 agentId":  {IdPKindDingTalk, `{"clientId":"k","messaging":true}`},
		"飞书 domain":      {IdPKindFeishu, `{"clientId":"c","domain":"larksuite"}`},
		"飞书 subject":     {IdPKindFeishu, `{"clientId":"c","subjectField":"email"}`},
		"通知类别":           {IdPKindFeishu, `{"clientId":"c","messageKinds":["spam"]}`},
	}
	for name, c := range bad {
		if _, err := normalizeIdPConfig(c.kind, json.RawMessage(c.cfg)); err == nil {
			t.Errorf("%s: 应校验失败", name)
		}
	}
}

func TestParseIMSecret(t *testing.T) {
	s, err := ParseIMSecret("plain-app-secret")
	if err != nil || s.App != "plain-app-secret" || s.Contact != "" {
		t.Fatalf("纯文本视为应用 Secret: %+v %v", s, err)
	}
	s, err = ParseIMSecret(`{"app":"a1","contact":"c1"}`)
	if err != nil || s.App != "a1" || s.Contact != "c1" || s.ForDirectory() != "c1" {
		t.Fatalf("JSON: %+v %v", s, err)
	}
	if s, _ := ParseIMSecret(`{"app":"a1"}`); s.ForDirectory() != "a1" {
		t.Fatal("没有通讯录 Secret 时同步用应用 Secret")
	}
	for _, bad := range []string{`{"contact":"c"}`, `{"app":"a","x":1}`, `{bad`} {
		if _, err := ParseIMSecret(bad); err == nil {
			t.Errorf("%s 应失败", bad)
		}
	}
}

// 新类型的组织同步只允许同名提供方；oidc 仍允许 wecom / dingtalk（ADR-083 第 7 条）。
func TestNormalizeSyncIMKinds(t *testing.T) {
	ok := []struct{ kind, sync string }{
		{IdPKindFeishu, `{"provider":"feishu","enabled":true}`},
		{IdPKindWeCom, `{"provider":"wecom","enabled":true,"handoverTo":"manager"}`},
		{IdPKindDingTalk, `{"provider":"dingtalk","enabled":false}`},
		{IdPKindOIDC, `{"provider":"wecom","enabled":true,"corpId":"ww"}`},
	}
	for _, c := range ok {
		if _, err := normalizeSync(c.kind, json.RawMessage(c.sync)); err != nil {
			t.Errorf("%s %s: %v", c.kind, c.sync, err)
		}
	}
	bad := []struct{ kind, sync string }{
		{IdPKindFeishu, `{"provider":"wecom","enabled":true}`},
		{IdPKindWeCom, `{"provider":"dingtalk","enabled":true}`},
		{IdPKindOIDC, `{"provider":"feishu","enabled":true}`},
	}
	for _, c := range bad {
		if _, err := normalizeSync(c.kind, json.RawMessage(c.sync)); err == nil {
			t.Errorf("%s %s: 应拒绝", c.kind, c.sync)
		}
	}
}

func TestNormalizeIdPSecretIM(t *testing.T) {
	got, err := normalizeIdPSecret(IdPKindFeishu, `{"app":"a","contact":"c"}`)
	if err != nil || got != `{"app":"a","contact":"c"}` {
		t.Fatalf("%s %v", got, err)
	}
	if got, _ := normalizeIdPSecret(IdPKindWeCom, "plain"); got != `{"app":"plain"}` {
		t.Fatalf("纯文本规范化为 JSON: %s", got)
	}
	if got, _ := normalizeIdPSecret(IdPKindOIDC, `{"app":"x"}`); got != `{"app":"x"}` {
		t.Fatal("OIDC 密钥原样保存")
	}
	if _, err := normalizeIdPSecret(IdPKindDingTalk, `{"contact":"c"}`); err == nil {
		t.Fatal("缺应用 Secret 应失败")
	}
}

// 助理在等你（agent_waiting）跟随审批推送：开启了审批工作通知的 IdP 无需重新配置（ADR-244）；
// 配置里可显式包含 agent_waiting / agent_task。
func TestIMPushKindsAgentWaitingFollowsApproval(t *testing.T) {
	c := &IMConfig{}
	if got := c.PushKinds(); !slices.Equal(got, []string{"approval", "mention", "agent_waiting"}) {
		t.Fatalf("默认推送类别 = %v", got)
	}
	c = &IMConfig{MessageKinds: []string{"system"}}
	if got := c.PushKinds(); !slices.Equal(got, []string{"system"}) {
		t.Fatalf("未含审批时不追加: %v", got)
	}
	c = &IMConfig{MessageKinds: []string{"approval", "agent_waiting"}}
	if got := c.PushKinds(); !slices.Equal(got, []string{"approval", "agent_waiting"}) {
		t.Fatalf("不重复追加: %v", got)
	}
	ok := &IMConfig{ClientID: "c", MessageKinds: []string{"agent_waiting", "agent_task"}}
	if err := ok.Validate(IdPKindFeishu); err != nil {
		t.Fatalf("agent_waiting / agent_task 应为合法类别: %v", err)
	}
	if DefaultNotifyChannels("agent_waiting")[0] != "im" || len(DefaultNotifyChannels("agent_task")) != 0 {
		t.Fatal("agent_waiting 默认推 IM，agent_task 默认只站内")
	}
}

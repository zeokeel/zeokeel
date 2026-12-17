package platform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// connector_run / connector_send 共用的命令分类（第 23.5.3 节，ADR-401）。

const classifyRulesYAML = `
- match: [im, +chat-list]
  kind: read
  title: 查看群列表
- match: [im, +messages-send]
  kind: outbound
  title: 发消息
  confirm_flag: null
- match: [mail, +send]
  when_flags: [--confirm-send]
  kind: outbound
  title: 发送邮件
- match: [mail, +send]
  kind: self_write
  title: 存邮件草稿
- match: [todo, task, done]
  kind: self_write
  title: 完成待办
  confirm_flag: --yes
- match: [contact, org, create]
  kind: blocked
  reason: 创建组织属于管理员操作，个人助理不能执行
- match: [auth]
  kind: blocked
- match: [api]
  kind: outbound
  title: 直接调用开放接口
`

func classifyRules(t *testing.T) []ConnectorCommandRule {
	t.Helper()
	rules, err := ParseConnectorCommands([]byte(classifyRulesYAML))
	require.NoError(t, err)
	return rules
}

func TestClassifyConnectorCommand(t *testing.T) {
	rules := classifyRules(t)
	cases := []struct {
		name  string
		argv  []string
		kind  string
		known bool
		title string
	}{
		{"只读", []string{"im", "+chat-list", "--page-size", "20"}, ConnectorKindRead, true, "查看群列表"},
		{"对外", []string{"im", "+messages-send", "--chat-id", "oc_1", "--text", "hi"}, ConnectorKindOutbound, true, "发消息"},
		{"条件参数命中：带 --confirm-send 才是对外", []string{"mail", "+send", "--to", "a@x.com", "--confirm-send"}, ConnectorKindOutbound, true, "发送邮件"},
		{"条件参数 = 写法也算", []string{"mail", "+send", "--confirm-send=true"}, ConnectorKindOutbound, true, "发送邮件"},
		{"不带条件参数落到下一条：只存草稿", []string{"mail", "+send", "--to", "a@x.com"}, ConnectorKindSelfWrite, true, "存邮件草稿"},
		{"屏蔽", []string{"contact", "org", "create", "--name", "x"}, ConnectorKindBlocked, true, ""},
		{"短前缀屏蔽整组", []string{"auth", "logout"}, ConnectorKindBlocked, true, ""},
		{"通用 api 归为对外", []string{"api", "GET", "/open-apis/x"}, ConnectorKindOutbound, true, "直接调用开放接口"},
		{"表里没有的命令按对外处理（D3）", []string{"im", "+chat-delete", "--chat-id", "oc_1"}, ConnectorKindOutbound, false, ""},
		{"以参数开头取不到命令：按对外处理", []string{"--as", "user", "im", "+chat-list"}, ConnectorKindOutbound, false, ""},
		{"前缀不完整不匹配", []string{"im"}, ConnectorKindOutbound, false, ""},
		{"查看帮助不执行业务：只读", []string{"im", "+messages-send", "--help"}, ConnectorKindRead, true, "查看命令帮助"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := ClassifyConnectorCommand(rules, c.argv)
			assert.Equal(t, c.kind, v.Kind)
			assert.Equal(t, c.known, v.Known)
			if c.title != "" {
				assert.Equal(t, c.title, v.Title)
			}
		})
	}
}

func TestClassifyConnectorCommandBlockedReason(t *testing.T) {
	rules := classifyRules(t)
	v := ClassifyConnectorCommand(rules, []string{"contact", "org", "create"})
	assert.Equal(t, "创建组织属于管理员操作，个人助理不能执行", v.Reason)
	v = ClassifyConnectorCommand(rules, []string{"auth", "login"})
	assert.NotEmpty(t, v.Reason, "没写原因的屏蔽命令给通用说明")
}

func TestClassifyConnectorCommandConfirmFlag(t *testing.T) {
	rules := classifyRules(t)
	assert.Equal(t, "--yes", ClassifyConnectorCommand(rules, []string{"todo", "task", "done", "--id", "1"}).ConfirmFlag)
	assert.Equal(t, "", ClassifyConnectorCommand(rules, []string{"im", "+messages-send"}).ConfirmFlag, "null 视为没有")
}

func TestValidateConnectorArgv(t *testing.T) {
	assert.Error(t, ValidateConnectorArgv(nil))
	assert.Error(t, ValidateConnectorArgv([]string{""}))
	assert.Error(t, ValidateConnectorArgv([]string{"im", "a\x00b"}))
	long := make([]string, 129)
	for i := range long {
		long[i] = "x"
	}
	assert.Error(t, ValidateConnectorArgv(long))
	assert.NoError(t, ValidateConnectorArgv([]string{"im", "+chat-list"}))
}

func TestConnectorRuleCommandText(t *testing.T) {
	assert.Equal(t, "im +messages-send", ConnectorCommandText([]string{"im", "+messages-send", "--text", "secret"}))
	assert.Equal(t, "", ConnectorCommandText([]string{"--help"}))
}

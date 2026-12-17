package platform

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// connector_account 状态机与五种显示状态（第 23.5.1.1 节，ADR-384）。

func TestConnectorAccountTransitions(t *testing.T) {
	ok := []struct {
		from string
		ev   ConnectorEventKind
		to   string
	}{
		{"", ConnectorAuthorized, "connected"},
		{"connected", ConnectorAuthorized, "connected"},
		{"expired", ConnectorAuthorized, "connected"},
		{"error", ConnectorAuthorized, "connected"},
		{"connected", ConnectorExpired, "expired"},
		{"error", ConnectorExpired, "expired"},
		{"expired", ConnectorExpired, "expired"},
		{"connected", ConnectorFailed, "error"},
		{"error", ConnectorFailed, "error"},
		{"error", ConnectorRecovered, "connected"},
		{"connected", ConnectorRecovered, "connected"},
		{"connected", ConnectorDisconnected, ""},
		{"expired", ConnectorDisconnected, ""},
		{"error", ConnectorDisconnected, ""},
		{"", ConnectorDisconnected, ""},
	}
	for _, c := range ok {
		got, err := nextConnectorAccountStatus(c.from, c.ev)
		require.NoError(t, err, "%q --%s-->", c.from, c.ev)
		assert.Equal(t, c.to, got, "%q --%s-->", c.from, c.ev)
	}
	bad := []struct {
		from string
		ev   ConnectorEventKind
	}{
		{"", ConnectorExpired}, {"", ConnectorFailed}, {"", ConnectorRecovered},
		{"expired", ConnectorRecovered}, {"expired", ConnectorFailed},
		{"connected", "bogus"},
	}
	for _, c := range bad {
		_, err := nextConnectorAccountStatus(c.from, c.ev)
		assert.Error(t, err, "%q --%s--> 应非法", c.from, c.ev)
	}
}

func TestDeriveConnectorStatus(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Minute), now.Add(time.Hour)
	acct := func(status string, exp *time.Time, lastErr string) *connectorAccountRow {
		return &connectorAccountRow{Mode: ConnectorModePersonal, Status: status, ExpiresAt: exp, LastError: lastErr, Enabled: true}
	}
	cases := []struct {
		name       string
		in         connectorStatusInput
		status     string
		text       string
		action     string
		hintSubstr string
	}{
		{"未开通", connectorStatusInput{Open: false, Mode: ConnectorModeOrg}, ConnectorStatusNotEnabled, "管理员还没有开通", "none", ""},
		{"企业凭据可用", connectorStatusInput{Open: true, Mode: ConnectorModeOrg}, ConnectorStatusAvailable, "可用", "detail", "无需授权"},
		{"企业凭据出错", connectorStatusInput{Open: true, Mode: ConnectorModeOrg, Account: &connectorAccountRow{Mode: ConnectorModeOrg, Status: "error", LastError: "对方服务连不上"}}, ConnectorStatusError, "连接出错", "retry", "对方服务连不上"},
		{"个人未连接", connectorStatusInput{Open: true, Mode: ConnectorModePersonal}, ConnectorStatusNotConnected, "未连接", "authorize", "授权一次"},
		{"个人已连接", connectorStatusInput{Open: true, Mode: ConnectorModePersonal, Account: acct("connected", &future, "")}, ConnectorStatusAvailable, "已连接", "detail", ""},
		{"个人到期", connectorStatusInput{Open: true, Mode: ConnectorModePersonal, Account: acct("connected", &past, "")}, ConnectorStatusExpired, "需要重新授权", "reauthorize", ""},
		{"个人已过期", connectorStatusInput{Open: true, Mode: ConnectorModePersonal, Account: acct("expired", nil, "")}, ConnectorStatusExpired, "需要重新授权", "reauthorize", ""},
		{"个人出错", connectorStatusInput{Open: true, Mode: ConnectorModePersonal, Account: acct("error", &future, "被对方拒绝")}, ConnectorStatusError, "连接出错", "retry", "被对方拒绝"},
		{"个人出错无原因", connectorStatusInput{Open: true, Mode: ConnectorModePersonal, Title: "飞书", Account: acct("error", nil, "")}, ConnectorStatusError, "连接出错", "retry", "暂时连不上飞书"},
		{"账号是 org 但当前方式是 personal", connectorStatusInput{Open: true, Mode: ConnectorModePersonal, Account: &connectorAccountRow{Mode: ConnectorModeOrg, Status: "connected"}}, ConnectorStatusNotConnected, "未连接", "authorize", ""},
	}
	for _, c := range cases {
		c.in.Now = now
		got := deriveConnectorStatus(c.in)
		assert.Equal(t, c.status, got.Status, c.name)
		assert.Equal(t, c.text, got.Text, c.name)
		assert.Equal(t, c.action, got.Action, c.name)
		if c.hintSubstr != "" {
			assert.Contains(t, got.Hint, c.hintSubstr, c.name)
		}
	}
}

func TestEffectiveConnectorMode(t *testing.T) {
	both := &ConnectorManifest{Identity: ConnectorIdentity{Modes: []string{"org", "personal"}, Default: "org"}}
	personalOnly := &ConnectorManifest{Identity: ConnectorIdentity{Modes: []string{"personal"}, Default: "personal"}}
	orgOnly := &ConnectorManifest{Identity: ConnectorIdentity{Modes: []string{"org"}, Default: "org"}}
	assert.Equal(t, []string{"org"}, allowedConnectorModes(both, false), "默认不允许个人授权（D5）")
	assert.Equal(t, []string{"org", "personal"}, allowedConnectorModes(both, true))
	assert.Equal(t, []string{"personal"}, allowedConnectorModes(personalOnly, false), "只支持个人授权的始终允许")
	assert.Equal(t, []string{"org"}, allowedConnectorModes(orgOnly, true))

	assert.Equal(t, "org", effectiveConnectorMode(both, false, nil))
	assert.Equal(t, "personal", effectiveConnectorMode(both, true, &connectorAccountRow{Mode: "personal"}), "员工选过个人授权")
	assert.Equal(t, "org", effectiveConnectorMode(both, false, &connectorAccountRow{Mode: "personal"}), "管理员关掉个人授权后回到企业凭据")
	assert.Equal(t, "personal", effectiveConnectorMode(personalOnly, false, nil))
}

func TestConnectorErrors(t *testing.T) {
	cases := map[string]string{
		ConnectorReasonNotEnabled:   "公司还没有开通飞书",
		ConnectorReasonNotConnected: "你还没有连接飞书",
		ConnectorReasonExpired:      "飞书授权已过期",
		ConnectorReasonUnreachable:  "暂时连不上飞书",
	}
	for reason, want := range cases {
		err := connectorError(reason, "飞书")
		require.NotNil(t, err)
		assert.Contains(t, err.Message, want)
		assert.Equal(t, reason, err.Details["reason"])
	}
}

func TestConnectorNoun(t *testing.T) {
	assert.Equal(t, "飞书连接器", connectorNoun("飞书"))
	assert.Equal(t, "演示连接器", connectorNoun("演示连接器"))
	assert.Equal(t, "公司还没有开通演示连接器，需要管理员开通", connectorError(ConnectorReasonNotEnabled, "演示连接器").Message)
}

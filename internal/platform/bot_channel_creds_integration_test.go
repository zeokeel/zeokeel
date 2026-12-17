package platform

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 渠道层读取企业应用凭据（第 23.6.3.1 节）：飞书 / 钉钉用企业应用的 App ID / Secret，企业微信用智能机器人的 BotID / Secret；
// 停用的身份源（企业应用先建出来的停用身份源，ADR-381）也能读。
func TestBotChannelAppCredentials(t *testing.T) {
	f := newConnFixture(t)
	e := f.e
	ctx := context.Background()
	sec, err := e.svc.BotChannelAppCredentials(ctx, "feishu")
	require.NoError(t, err)
	assert.Nil(t, sec, "未配置时返回空")

	e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "feishu", "appId": "cli_demo", "secret": "s3cret", "domain": "lark"})
	e.mustInvoke(t, e.admin, "platform.enterprise_app.save", map[string]any{"kind": "wecom", "appId": "ww1", "secret": "app-s", "agentId": "1000002", "botId": "aibot1", "botSecret": "bot-s"})
	e.exec(t, `UPDATE platform.idp SET enabled = false WHERE kind = 'feishu'`)

	sec, err = e.svc.BotChannelAppCredentials(ctx, "feishu")
	require.NoError(t, err)
	require.NotNil(t, sec)
	assert.Equal(t, "cli_demo", sec.AppID)
	assert.Equal(t, "s3cret", sec.Secret)
	assert.Equal(t, "lark", sec.Domain)

	sec, err = e.svc.BotChannelAppCredentials(ctx, "wecom_bot")
	require.NoError(t, err)
	require.NotNil(t, sec)
	assert.Equal(t, "aibot1", sec.BotID)
	assert.Equal(t, "bot-s", sec.BotSecret)
}

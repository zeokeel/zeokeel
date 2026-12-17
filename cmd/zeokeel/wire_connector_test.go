package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// 三个命令行连接器的驱动在装配时登记（第 23.5.2 节，ADR-402）；企业微信没有 IM 客户端时也登记（调用时报"连不上"）。
func TestRegisterCLIConnectorDrivers(t *testing.T) {
	svc, err := platform.New(platform.Deps{DB: browserFailDB{}})
	require.NoError(t, err)
	registerCLIConnectorDrivers(svc, nil)
	for _, n := range []string{"lark", "dingtalk", "wecom"} {
		assert.True(t, svc.HasConnectorDriver(n), n)
	}
	assert.False(t, svc.HasConnectorDriver("demo"))
	assert.True(t, svc.ConnectorSendEnabled(), "对外发送闸门随命令行连接器一起开启（ADR-405）")
}

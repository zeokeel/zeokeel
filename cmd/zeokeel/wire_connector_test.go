package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/config"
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

// 启动时导入镜像内置的连接器包（ADR-492）：没有内置包时静默跳过；包损坏只记警告，不影响启动。
func TestImportBundledConnectorsAtStartup(t *testing.T) {
	var buf bytes.Buffer
	env := &serveEnv{cfg: &config.Config{}, log: slog.New(slog.NewTextHandler(&buf, nil))}
	env.cfg.Connectors.Dir = filepath.Join(t.TempDir(), "connectors")
	env.cfg.Connectors.Bundle = filepath.Join(t.TempDir(), "missing.tar")
	importBundledConnectors(context.Background(), env)
	assert.Empty(t, buf.String())

	bad := filepath.Join(t.TempDir(), "connectors.tar")
	require.NoError(t, os.WriteFile(bad, []byte("not a tar"), 0o644))
	env.cfg.Connectors.Bundle = bad
	importBundledConnectors(context.Background(), env)
	assert.Contains(t, buf.String(), "内置连接器包导入失败")
}

package main

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `zeokeel connector import|list`（第 23.5.1.1 节，ADR-382）与 runtime doctor 的"连接器"检查。

func writeConnectorPkg(t *testing.T, p string, name, version string, extra map[string]string) {
	t.Helper()
	files := map[string]string{
		name + "/connector.yaml":                            "name: " + name + "\ntitle: 演示连接器\nversion: " + version + "\nlicense: MIT\nidentity:\n  modes: [personal]\nbin: demo-cli\n",
		name + "/bin/linux-" + runtime.GOARCH + "/demo-cli": "#!/bin/sh\necho ok\n",
	}
	for k, v := range extra {
		if v == "" {
			delete(files, k)
		} else {
			files[k] = v
		}
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for n, body := range files {
		mode := int64(0o644)
		if strings.Contains(n, "/bin/") {
			mode = 0o755
		}
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(body))}))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, os.WriteFile(p, buf.Bytes(), 0o644))
}

func writeConnectorCfg(t *testing.T, dir, connDir string) string {
	t.Helper()
	p := filepath.Join(dir, "zeokeel.yaml")
	require.NoError(t, os.WriteFile(p, []byte(`server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
connectors:
  dir: `+connDir+`
`), 0o600))
	return p
}

func TestConnectorImportAndListCLI(t *testing.T) {
	base := t.TempDir()
	connDir := filepath.Join(base, "lib", "connectors")
	cfg := writeConnectorCfg(t, base, connDir)

	out, err := runCmd(t, cliDeps(), "connector", "list", "--config", cfg)
	require.NoError(t, err)
	assert.Contains(t, out, "还没有导入连接器")
	assert.Contains(t, out, "zeokeel connector import")

	tar1 := filepath.Join(base, "zeokeel-connectors-20261216.tar")
	writeConnectorPkg(t, tar1, "demo", "1.0.0", nil)
	out, err = runCmd(t, cliDeps(), "connector", "import", tar1, "--config", cfg)
	require.NoError(t, err, out)
	assert.Contains(t, out, "已导入")
	assert.Contains(t, out, "演示连接器（demo）1.0.0")
	assert.Contains(t, out, "连接器目录", "提示到管理后台开放")
	_, err = os.Stat(filepath.Join(connDir, "demo", "1.0.0", "connector.yaml"))
	require.NoError(t, err)

	out, err = runCmd(t, cliDeps(), "connector", "import", tar1, "--config", cfg)
	require.NoError(t, err, out)
	assert.Contains(t, out, "已导入过")

	tar2 := filepath.Join(base, "zeokeel-connectors-20261217.tar")
	writeConnectorPkg(t, tar2, "demo", "1.1.0", nil)
	_, err = runCmd(t, cliDeps(), "connector", "import", tar2, "--config", cfg)
	require.NoError(t, err)
	out, err = runCmd(t, cliDeps(), "connector", "list", "--config", cfg)
	require.NoError(t, err)
	assert.Contains(t, out, "[当前] 1.1.0")
	assert.Contains(t, out, "1.0.0")
	assert.Contains(t, out, "MIT")

	bad := filepath.Join(base, "bad.tar")
	writeConnectorPkg(t, bad, "demo", "2.0.0", map[string]string{"demo/connector.yaml": "name: demo\n"})
	out, err = runCmd(t, cliDeps(), "connector", "import", bad, "--config", cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "未改动现有连接器")

	_, err = runCmd(t, cliDeps(), "connector", "import", filepath.Join(base, "missing.tar"), "--config", cfg)
	require.Error(t, err)
}

func TestCheckConnectorsDoctor(t *testing.T) {
	base := t.TempDir()
	checks := checkConnectors(filepath.Join(base, "none"))
	require.Len(t, checks, 1)
	assert.Equal(t, "info", checks[0].State)
	assert.Contains(t, checks[0].Detail, "还没有导入")

	connDir := filepath.Join(base, "connectors")
	cfg := writeConnectorCfg(t, base, connDir)
	tar1 := filepath.Join(base, "c.tar")
	writeConnectorPkg(t, tar1, "demo", "1.0.0", nil)
	_, err := runCmd(t, cliDeps(), "connector", "import", tar1, "--config", cfg)
	require.NoError(t, err)
	checks = checkConnectors(connDir)
	require.Len(t, checks, 1)
	assert.Equal(t, "ok", checks[0].State, checks[0].Detail)
	assert.Contains(t, checks[0].Detail, "demo 1.0.0")

	// 当前版本指向不存在的目录：告警
	require.NoError(t, os.WriteFile(filepath.Join(connDir, "demo", "current"), []byte("9.9.9\n"), 0o644))
	checks = checkConnectors(connDir)
	assert.Equal(t, "warn", checks[0].State)
	assert.Contains(t, checks[0].Detail, "demo")
}

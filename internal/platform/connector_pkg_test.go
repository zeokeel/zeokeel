package platform

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 连接器包（第 23.5.1.1 节，ADR-382）：connector.yaml 解析校验、离线导入与清点。

const demoConnectorYAML = `name: demo
title: 演示连接器
version: 1.0.0
license: MIT
vendor: 演示厂商
description: 测试用的假连接器
identity:
  modes: [org, personal]
  default: org
enterprise_app: feishu
env: [DEMO_APP_ID, DEMO_TOKEN]
domains: [open.example.com]
bin: demo-cli
abilities:
  - {name: 查看日程, kind: read}
  - {name: 改我的待办, kind: self_write}
  - {name: 发消息, kind: outbound}
`

func TestParseConnectorManifestOK(t *testing.T) {
	m, err := ParseConnectorManifest([]byte(demoConnectorYAML))
	require.NoError(t, err)
	assert.Equal(t, "demo", m.Name)
	assert.Equal(t, "演示连接器", m.Title)
	assert.Equal(t, []string{"org", "personal"}, m.Identity.Modes)
	assert.Equal(t, "org", m.Identity.Default)
	assert.Equal(t, "feishu", m.EnterpriseApp)
	assert.Equal(t, "guide.md", m.Guide, "缺省文件名")
	assert.Equal(t, "commands.yaml", m.Commands)
	assert.Equal(t, "icon.svg", m.Icon)
	assert.Len(t, m.Abilities, 3)
	assert.True(t, m.SupportsPersonal())
	assert.True(t, m.SupportsOrg())
}

func TestParseConnectorManifestDefaultMode(t *testing.T) {
	y := strings.Replace(demoConnectorYAML, "  modes: [org, personal]\n  default: org\n", "  modes: [personal]\n", 1)
	m, err := ParseConnectorManifest([]byte(y))
	require.NoError(t, err)
	assert.Equal(t, "personal", m.Identity.Default)
	assert.False(t, m.SupportsOrg())
}

func TestParseConnectorManifestErrors(t *testing.T) {
	cases := []struct{ name, from, to, want string }{
		{"未知字段", "bin: demo-cli\n", "bin: demo-cli\nbinn: x\n", "binn"},
		{"名称非法", "name: demo\n", "name: Demo_1\n", "name"},
		{"缺标题", "title: 演示连接器\n", "", "title"},
		{"缺版本", "version: 1.0.0\n", "", "version"},
		{"版本非法", "version: 1.0.0\n", "version: \"../x\"\n", "version"},
		{"缺许可证", "license: MIT\n", "", "license"},
		{"身份方式为空", "  modes: [org, personal]\n", "  modes: []\n", "identity.modes"},
		{"身份方式非法", "  modes: [org, personal]\n", "  modes: [org, robot]\n", "identity.modes"},
		{"默认方式不在列表", "  default: org\n", "  default: personal\n  x: 1\n", "x"},
		{"默认方式不在列表 2", "  modes: [org, personal]\n  default: org\n", "  modes: [org]\n  default: personal\n", "identity.default"},
		{"企业应用非法", "enterprise_app: feishu\n", "enterprise_app: slack\n", "enterprise_app"},
		{"环境变量名非法", "env: [DEMO_APP_ID, DEMO_TOKEN]\n", "env: [demo-token]\n", "env"},
		{"域名非法", "domains: [open.example.com]\n", "domains: [\"https://open.example.com/x\"]\n", "domains"},
		{"缺程序名", "bin: demo-cli\n", "", "bin"},
		{"程序名含路径", "bin: demo-cli\n", "bin: ../demo\n", "bin"},
		{"能力类型非法", "kind: outbound}\n", "kind: send}\n", "abilities"},
		{"描述过长", "description: 测试用的假连接器\n", "description: " + strings.Repeat("长", 201) + "\n", "description"},
	}
	for _, c := range cases {
		y := strings.Replace(demoConnectorYAML, c.from, c.to, 1)
		require.NotEqual(t, demoConnectorYAML, y, c.name)
		_, err := ParseConnectorManifest([]byte(y))
		if assert.Error(t, err, c.name) {
			assert.Contains(t, err.Error(), c.want, c.name)
		}
	}
}

func hostArch() string { return "linux-" + runtime.GOARCH }

// demoConnectorFiles 返回测试用假连接器包的文件（名称 → 内容）。
func demoConnectorFiles(name, version string) map[string]string {
	y := strings.Replace(strings.Replace(demoConnectorYAML, "name: demo\n", "name: "+name+"\n", 1), "version: 1.0.0\n", "version: "+version+"\n", 1)
	return map[string]string{
		name + "/connector.yaml":                  y,
		name + "/bin/" + hostArch() + "/demo-cli": "#!/bin/sh\necho '{\"ok\":true}'\n",
		name + "/guide.md":                        "# 演示连接器使用说明\n",
		name + "/commands.yaml":                   "- match: [\"calendar\", \"list\"]\n  kind: read\n- match: [\"im\", \"send\"]\n  kind: outbound\n",
		name + "/icon.svg":                        `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16"/></svg>`,
		name + "/LICENSE":                         "MIT\n",
	}
}

func writeConnectorTar(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, body := range files {
		mode := int64(0o644)
		if strings.Contains(name, "/bin/") {
			mode = 0o755
		}
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg, ModTime: time.Unix(1700000000, 0)}))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	p := filepath.Join(t.TempDir(), "zeokeel-connectors-20261216.tar")
	require.NoError(t, os.WriteFile(p, buf.Bytes(), 0o644))
	return p
}

func TestImportConnectorsAndList(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "connectors")
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	tarPath := writeConnectorTar(t, demoConnectorFiles("demo", "1.0.0"))
	res, err := ImportConnectors(context.Background(), ConnectorImportOptions{Dir: dir, TarPath: tarPath, Now: func() time.Time { return now }})
	require.NoError(t, err)
	require.Len(t, res.Items, 1)
	assert.Equal(t, "demo", res.Items[0].Name)
	assert.Equal(t, "1.0.0", res.Items[0].Version)
	assert.False(t, res.Items[0].AlreadyImported)
	assert.Len(t, res.SHA256, 64)

	fi, err := os.Stat(filepath.Join(dir, "demo", "1.0.0", "bin", hostArch(), "demo-cli"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), fi.Mode().Perm())
	cur, err := os.ReadFile(filepath.Join(dir, "demo", "current"))
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", strings.TrimSpace(string(cur)))

	// 再导入同一版本：不重复解压
	res, err = ImportConnectors(context.Background(), ConnectorImportOptions{Dir: dir, TarPath: tarPath, Now: func() time.Time { return now }})
	require.NoError(t, err)
	assert.True(t, res.Items[0].AlreadyImported)

	// 导入新版本：切换当前版本，旧版本保留
	later := now.Add(time.Hour)
	res, err = ImportConnectors(context.Background(), ConnectorImportOptions{Dir: dir, TarPath: writeConnectorTar(t, demoConnectorFiles("demo", "1.1.0")), Now: func() time.Time { return later }})
	require.NoError(t, err)
	assert.False(t, res.Items[0].AlreadyImported)

	pkgs, err := ListConnectors(dir)
	require.NoError(t, err)
	require.Len(t, pkgs, 2)
	assert.Equal(t, "1.1.0", pkgs[0].Manifest.Version, "当前版本排在前面")
	assert.True(t, pkgs[0].Current)
	assert.False(t, pkgs[1].Current)
	assert.Equal(t, later, pkgs[0].ImportedAt)
	assert.Equal(t, "zeokeel-connectors-20261216.tar", pkgs[0].Source)
	assert.Empty(t, pkgs[0].Problems)
	assert.Contains(t, pkgs[0].IconData, "data:image/svg+xml;base64,")
	assert.Len(t, pkgs[0].Commands, 2)

	cur2, err := CurrentConnectors(dir)
	require.NoError(t, err)
	require.Contains(t, cur2, "demo")
	assert.Equal(t, "1.1.0", cur2["demo"].Manifest.Version)
	assert.Equal(t, filepath.Join(dir, "demo", "1.1.0"), cur2["demo"].Dir)
}

func TestImportConnectorsRejectsWholePackage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "connectors")
	files := demoConnectorFiles("demo", "1.0.0")
	for k, v := range demoConnectorFiles("bad", "1.0.0") {
		files[k] = v
	}
	files["bad/connector.yaml"] = strings.Replace(files["bad/connector.yaml"], "license: MIT\n", "", 1)
	_, err := ImportConnectors(context.Background(), ConnectorImportOptions{Dir: dir, TarPath: writeConnectorTar(t, files)})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrConnectorPackageInvalid)
	assert.Contains(t, err.Error(), "bad")
	pkgs, lerr := ListConnectors(dir)
	require.NoError(t, lerr)
	assert.Empty(t, pkgs, "整包拒绝：合法的 demo 也不应导入")
	left, _ := os.ReadDir(dir)
	for _, e := range left {
		assert.False(t, strings.HasPrefix(e.Name(), ".import-"), "临时目录应清理：%s", e.Name())
	}
}

func TestImportConnectorsValidation(t *testing.T) {
	cases := []struct {
		name  string
		files func() map[string]string
		want  string
	}{
		{"目录名与名称不一致", func() map[string]string {
			out := map[string]string{}
			for k, v := range demoConnectorFiles("demo", "1.0.0") {
				out["other/"+strings.TrimPrefix(k, "demo/")] = v
			}
			return out
		}, "目录名"},
		{"缺 connector.yaml", func() map[string]string {
			f := demoConnectorFiles("demo", "1.0.0")
			delete(f, "demo/connector.yaml")
			return f
		}, "connector.yaml"},
		{"没有任何架构的程序", func() map[string]string {
			f := demoConnectorFiles("demo", "1.0.0")
			delete(f, "demo/bin/"+hostArch()+"/demo-cli")
			return f
		}, "bin/linux-"},
		{"分类表格式错误", func() map[string]string {
			f := demoConnectorFiles("demo", "1.0.0")
			f["demo/commands.yaml"] = "- match: [\"im\"]\n  kind: maybe\n"
			return f
		}, "commands.yaml"},
		{"图标过大", func() map[string]string {
			f := demoConnectorFiles("demo", "1.0.0")
			f["demo/icon.svg"] = strings.Repeat("x", 33<<10)
			return f
		}, "icon.svg"},
		{"包里没有连接器", func() map[string]string { return map[string]string{} }, "没有连接器"},
		{"根目录下的散文件", func() map[string]string {
			f := demoConnectorFiles("demo", "1.0.0")
			f["stray.txt"] = "x"
			return f
		}, "stray.txt"},
	}
	for _, c := range cases {
		dir := filepath.Join(t.TempDir(), "connectors")
		_, err := ImportConnectors(context.Background(), ConnectorImportOptions{Dir: dir, TarPath: writeConnectorTar(t, c.files())})
		if assert.Error(t, err, c.name) {
			assert.Contains(t, err.Error(), c.want, c.name)
		}
	}
}

func TestListConnectorsMissingDirAndProblems(t *testing.T) {
	pkgs, err := ListConnectors(filepath.Join(t.TempDir(), "nope"))
	require.NoError(t, err)
	assert.Empty(t, pkgs)

	// 只有其他架构的程序：可以导入，但标出问题
	dir := filepath.Join(t.TempDir(), "connectors")
	other := "linux-arm64"
	if runtime.GOARCH == "arm64" {
		other = "linux-amd64"
	}
	f := demoConnectorFiles("demo", "1.0.0")
	f["demo/bin/"+other+"/demo-cli"] = f["demo/bin/"+hostArch()+"/demo-cli"]
	delete(f, "demo/bin/"+hostArch()+"/demo-cli")
	_, err = ImportConnectors(context.Background(), ConnectorImportOptions{Dir: dir, TarPath: writeConnectorTar(t, f)})
	require.NoError(t, err)
	pkgs, err = ListConnectors(dir)
	require.NoError(t, err)
	require.Len(t, pkgs, 1)
	require.Len(t, pkgs[0].Problems, 1)
	assert.Contains(t, pkgs[0].Problems[0], hostArch())
}

func TestConnectorBinPath(t *testing.T) {
	m, err := ParseConnectorManifest([]byte(demoConnectorYAML))
	require.NoError(t, err)
	assert.Equal(t, "/opt/zeokeel/connectors/demo/bin/"+hostArch()+"/demo-cli", ConnectorSandboxBin(m))
	assert.Equal(t, "/opt/zeokeel/connectors/demo", ConnectorSandboxDir("demo"))
}

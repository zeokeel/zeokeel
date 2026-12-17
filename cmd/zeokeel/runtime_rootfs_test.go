package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/config"
)

// writeRootfsTar 生成一个小型 rootfs 发布物；files 为 rootfs 内相对路径 → 内容。
func writeRootfsTar(t *testing.T, p string, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	// 稳定顺序
	for i := range names {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, n := range names {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(files[n]))}))
		_, err := tw.Write([]byte(files[n]))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, os.WriteFile(p, buf.Bytes(), 0o644))
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:])
}

func fullRootfsFiles(version string) map[string]string {
	return map[string]string{
		"usr/bin/bash":               "bash",
		"usr/bin/python3":            "py",
		"usr/local/bin/node":         "node",
		"usr/local/bin/zeokeel-call": "call",
		"etc/zeokeel-rootfs-release": "ZEOKEEL_ROOTFS_VERSION=" + version + "\nDEBIAN_VERSION=13.2\nNODE_VERSION=26.15.0\nPYTHON_VERSION=3.13.5\n",
	}
}

func writeRuntimeCfg(t *testing.T, dir, rootfsDir, baseImage string) string {
	t.Helper()
	p := filepath.Join(dir, "rt-"+baseImage+".yaml")
	extra := ""
	if baseImage != "" {
		extra = "  base_image: \"" + baseImage + "\"\n"
	}
	require.NoError(t, os.WriteFile(p, []byte(`server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
runtime:
  rootfs_dir: `+rootfsDir+`
  users_dir: `+filepath.Join(dir, "users")+`
`+extra), 0o600))
	return p
}

// TestRuntimeRootfsImportAndList 端到端运行 `zeokeel runtime rootfs import|list`（不依赖数据库）。
func TestRuntimeRootfsImportAndList(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("导入 rootfs 需要 root（镜像归 root 所有）")
	}
	base := t.TempDir()
	rootfsDir := filepath.Join(base, "lib", "rootfs")
	cfg := writeRuntimeCfg(t, base, rootfsDir, "")

	// 尚未导入：list 给出导入指引。
	out, err := runCmd(t, cliDeps(), "runtime", "rootfs", "list", "--config", cfg)
	require.NoError(t, err)
	assert.Contains(t, out, "还没有导入沙箱基础镜像")
	assert.Contains(t, out, "zeokeel runtime rootfs import")

	tar1 := filepath.Join(base, "zeokeel-rootfs-20261214.tar")
	sha1 := writeRootfsTar(t, tar1, fullRootfsFiles("20261214"))
	out, err = runCmd(t, cliDeps(), "runtime", "rootfs", "import", tar1, "--config", cfg)
	require.NoError(t, err, out)
	assert.Contains(t, out, "已导入沙箱基础镜像")
	assert.Contains(t, out, sha1)
	assert.Contains(t, out, "版本 20261214")
	assert.Contains(t, out, "Node 26.15.0")
	assert.Contains(t, out, "已生效", "base_image 未配置且只有一个镜像时自动生效")
	assert.NotContains(t, out, "缺少")
	fi, err := os.Stat(filepath.Join(rootfsDir, sha1, "usr/local/bin/node"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), fi.Mode().Perm())
	// 自动识别与 serve 一致。
	assert.Equal(t, sha1, autoDetectRuntimeBaseImage(rootfsDir))

	// 重复导入：提示已导入，不报错。
	out, err = runCmd(t, cliDeps(), "runtime", "rootfs", "import", tar1, "--config", cfg)
	require.NoError(t, err, out)
	assert.Contains(t, out, "已导入过")

	// 第二个镜像（缺 node）：不再自动识别，输出需要写入的配置片段，并提示缺少的工具。
	files := fullRootfsFiles("20261215")
	delete(files, "usr/local/bin/node")
	tar2 := filepath.Join(base, "zeokeel-rootfs-20261215.tar")
	sha2 := writeRootfsTar(t, tar2, files)
	out, err = runCmd(t, cliDeps(), "runtime", "rootfs", "import", tar2, "--config", cfg)
	require.NoError(t, err, out)
	assert.Contains(t, out, "未生效")
	assert.Contains(t, out, "base_image: "+sha2)
	assert.Contains(t, out, "缺少 node")

	out, err = runCmd(t, cliDeps(), "runtime", "rootfs", "list", "--config", cfg)
	require.NoError(t, err)
	assert.Contains(t, out, sha1)
	assert.Contains(t, out, sha2)
	assert.Contains(t, out, "未选定", "多个镜像且未配置 base_image 时说明尚未选定")
	assert.Contains(t, out, "runtime.base_image")

	// 配置选定 sha1：list 标出当前使用；import 对其它镜像说明如何切换。
	cfgSel := writeRuntimeCfg(t, base, rootfsDir, sha1)
	out, err = runCmd(t, cliDeps(), "runtime", "rootfs", "list", "--config", cfgSel)
	require.NoError(t, err)
	assert.Contains(t, out, "[当前使用] "+sha1)
	assert.Contains(t, out, "[未使用]   "+sha2)

	// 文件不存在：业务化报错。
	_, err = runCmd(t, cliDeps(), "runtime", "rootfs", "import", filepath.Join(base, "nope.tar"), "--config", cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rootfs")

	// 参数校验
	_, err = runCmd(t, cliDeps(), "runtime", "rootfs", "import", "--config", cfg)
	require.Error(t, err)
}

func TestRootfsActivationText(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cases := []struct {
		cfgBase string
		n       int
		digest  string
		want    []string
	}{
		{"", 1, a, []string{"已生效", "自动"}},
		{a, 2, a, []string{"已生效", "runtime.base_image"}},
		{a, 2, b, []string{"未生效", "base_image: " + b, "aaaaaaaaaaaa"}},
		{"", 2, b, []string{"未生效", "2 个", "base_image: " + b, "ZEOKEEL_RUNTIME__BASE_IMAGE"}},
	}
	for _, c := range cases {
		got := rootfsActivationText(c.cfgBase, c.n, c.digest)
		for _, w := range c.want {
			assert.Contains(t, got, w, "cfg=%q n=%d digest=%q", c.cfgBase, c.n, c.digest)
		}
	}
}

// TestProbeRuntimeBaseImageContent doctor 的 base-image 检查读取镜像内容：显示版本，缺少必需工具时告警。
func TestProbeRuntimeBaseImageContent(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("导入 rootfs 需要 root")
	}
	base := t.TempDir()
	rootfsDir := filepath.Join(base, "rootfs")
	files := fullRootfsFiles("20261215")
	delete(files, "usr/local/bin/zeokeel-call")
	tarPath := filepath.Join(base, "r.tar")
	sha := writeRootfsTar(t, tarPath, files)
	_, err := runCmd(t, cliDeps(), "runtime", "rootfs", "import", tarPath, "--config", writeRuntimeCfg(t, base, rootfsDir, ""))
	require.NoError(t, err)

	cfg := &config.Config{}
	cfg.Runtime = config.DefaultRuntimeConfig()
	cfg.Runtime.RootfsDir = rootfsDir
	cfg.Runtime.UsersDir = filepath.Join(base, "users")
	checks := probeRuntimeEnvironment(context.Background(), cfg)
	var baseImg, tools *runtimeDoctorCheck
	for i := range checks {
		switch checks[i].Name {
		case "base-image":
			baseImg = &checks[i]
		case "base-image-tools":
			tools = &checks[i]
		}
	}
	require.NotNil(t, baseImg)
	assert.Equal(t, "ok", baseImg.State)
	assert.Contains(t, baseImg.Detail, "基础镜像 "+sha)
	assert.Contains(t, baseImg.Detail, "版本 20261215")
	require.NotNil(t, tools)
	assert.Equal(t, "warn", tools.State)
	assert.Contains(t, tools.Detail, "zeokeel-call")
}
